package store

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func attachmentCount(data []byte) (int, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return 0, err
	}
	return max(0, len(z.File)-2), nil
}

func (s *Store) upgradeAccounting(tx *sql.Tx) error {
	for _, col := range []struct{ table, name, definition string }{
		{"objects", "create_key", "TEXT"},
		{"billing_payments", "paid_lines", "TEXT"},
		{"billing_packages", "attachment_count", "INTEGER NOT NULL DEFAULT -1"},
	} {
		if !tableHasColumn(tx, col.table, col.name) {
			if _, err := tx.Exec("ALTER TABLE " + col.table + " ADD COLUMN " + col.name + " " + col.definition); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec("INSERT OR IGNORE INTO settings(key,value) VALUES('backup_owner',lower(hex(randomblob(16))))"); err != nil {
		return err
	}
	// A legacy full-payment mark refers to the invoice at migration time.
	if _, err := tx.Exec(`UPDATE billing_payments SET paid_lines=(SELECT ` + paymentAmountsSQL + ` FROM billing_packages p WHERE p.object_id=billing_payments.object_id AND p.month=billing_payments.month) WHERE paid=1 AND paid_lines IS NULL`); err != nil {
		return err
	}
	var hasRef bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_xinfo('meters') WHERE name='parent_ref')`).Scan(&hasRef); err != nil {
		return err
	}
	if !hasRef {
		if _, err := tx.Exec(`ALTER TABLE meters ADD COLUMN parent_ref INTEGER GENERATED ALWAYS AS (NULLIF(parent_id,0)) VIRTUAL REFERENCES meters(id) DEFERRABLE INITIALLY DEFERRED`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_object_creation ON objects(create_key)`); err != nil {
		return err
	}
	const invalidReading = `typeof(value) NOT IN ('real','integer') OR value NOT BETWEEN 0 AND 9999999 OR period NOT GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]' OR period NOT BETWEEN '2000-01' AND '2100-12' OR substr(period,6,2) NOT BETWEEN '01' AND '12'`
	const invalidParent = `parent_id<>0 AND NOT EXISTS(SELECT 1 FROM meters p WHERE p.id=m.parent_id AND p.id<>m.id AND p.parent_id=0 AND p.object_id=m.object_id AND p.resource=m.resource)`
	var invalid bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM readings WHERE " + invalidReading + ") OR EXISTS(SELECT 1 FROM meters m WHERE " + invalidParent + ")").Scan(&invalid); err != nil {
		return err
	}
	if invalid {
		return errors.New("обнаружены некорректные показания или связи приборов. Изменения отменены")
	}
	var hasCheck bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_xinfo('readings') WHERE name='valid_reading')`).Scan(&hasCheck); err != nil {
		return err
	}
	if !hasCheck {
		if _, err := tx.Exec("ALTER TABLE readings ADD COLUMN valid_reading INTEGER GENERATED ALWAYS AS (NOT (" + invalidReading + ")) VIRTUAL CHECK(valid_reading IS 1)"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`CREATE TRIGGER IF NOT EXISTS preserve_historical_parent BEFORE UPDATE OF parent_id ON meters
	 WHEN OLD.parent_id<>NEW.parent_id AND EXISTS(SELECT 1 FROM readings WHERE meter_id=OLD.id)
	 BEGIN SELECT RAISE(ABORT,'historical parent meter'); END`); err != nil {
		return err
	}
	for _, event := range []string{"INSERT", "UPDATE"} {
		if _, err := tx.Exec("CREATE TRIGGER IF NOT EXISTS check_meter_" + event + " AFTER " + event + ` ON meters WHEN
   (NEW.parent_id<>0 AND (NOT EXISTS(SELECT 1 FROM meters p WHERE p.id=NEW.parent_id AND p.id<>NEW.id AND p.object_id=NEW.object_id AND p.resource=NEW.resource AND p.parent_id=0)))
   OR EXISTS(SELECT 1 FROM meters child WHERE child.parent_id=NEW.id AND (NEW.parent_id<>0 OR child.resource<>NEW.resource OR child.object_id<>NEW.object_id))
   BEGIN SELECT RAISE(ABORT,'invalid parent meter'); END`); err != nil {
			return err
		}
	}
	for {
		var id int64
		var month string
		var data []byte
		err := tx.QueryRow(`SELECT object_id,month,archive FROM billing_packages WHERE attachment_count<0 LIMIT 1`).Scan(&id, &month, &data)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		n, err := attachmentCount(data)
		if err != nil {
			return fmt.Errorf("архив комплекта %d/%s: %w", id, month, err)
		}
		if _, err = tx.Exec(`UPDATE billing_packages SET attachment_count=? WHERE object_id=? AND month=?`, n, id, month); err != nil {
			return err
		}
	}
	var raw string
	err := tx.QueryRow(`SELECT value FROM settings WHERE key='smtp'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err = json.Unmarshal([]byte(raw), &cfg); err != nil {
		return err
	}
	password, _ := cfg["password"].(string)
	if password == "" {
		return nil
	}
	name, err := s.WriteSMTPSecret(password)
	if err != nil {
		return err
	}
	delete(cfg, "password")
	cfg["secret_file"] = name
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE settings SET value=? WHERE key='smtp'`, string(encoded))
	return err
}

func (s *Store) WriteSMTPSecret(password string) (string, error) {
	dir := filepath.Join(filepath.Dir(s.path), "secrets")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "smtp-*.secret")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(password)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return filepath.Base(f.Name()), nil
}

func (s *Store) SMTPSecret(name string) string {
	if filepath.Base(name) != name || !strings.HasPrefix(name, "smtp-") || !strings.HasSuffix(name, ".secret") {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(s.path), "secrets", name))
	if err != nil {
		return ""
	}
	return string(b)
}
