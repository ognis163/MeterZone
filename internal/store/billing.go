package store

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"indextro/internal/billing"
	"indextro/internal/model"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

var billingSchema = []string{
	`CREATE TABLE IF NOT EXISTS billing_mail_status(object_id INTEGER NOT NULL REFERENCES objects(id) ON DELETE CASCADE,month TEXT NOT NULL,sent_at TEXT NOT NULL,PRIMARY KEY(object_id,month))`,
	`CREATE TABLE IF NOT EXISTS billing_configs(object_id INTEGER PRIMARY KEY REFERENCES objects(id) ON DELETE CASCADE, config TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS billing_signature(id INTEGER PRIMARY KEY CHECK(id=1), image BLOB NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS billing_packages(object_id INTEGER NOT NULL REFERENCES objects(id) ON DELETE CASCADE,month TEXT NOT NULL,number INTEGER NOT NULL,snapshot TEXT NOT NULL,signature BLOB NOT NULL,archive BLOB NOT NULL, PRIMARY KEY(object_id,month), UNIQUE(object_id,number))`,
	`CREATE TABLE IF NOT EXISTS billing_payments(object_id INTEGER NOT NULL,month TEXT NOT NULL,paid INTEGER NOT NULL CHECK(paid IN (0,1)),PRIMARY KEY(object_id,month),FOREIGN KEY(object_id,month) REFERENCES billing_packages(object_id,month) ON DELETE CASCADE)`,
}

type billingQuery interface{ QueryRow(string, ...any) *sql.Row }

// BillingStatus describes the saved monthly package and its latest successful send.
type BillingStatus struct {
	Saved bool
	BillingJournalRow
	Attachments int
}

type BillingJournalRow struct {
	ObjectID                                  int64
	Month, Label, Number, Date, Total, SentAt string
	Lines                                     []billing.Line
	Paid                                      bool
	amounts                                   map[string]LineAmounts
	receivedCents, billedCents                int64
	Revision                                  string
}

type LineAmounts struct{ Charged, Received int64 }

func (r BillingJournalRow) AmountsFor(line billing.Line) LineAmounts { return r.amounts[line.ID] }

func (r BillingJournalRow) PartiallyPaid() bool {
	return r.receivedCents > 0 && r.receivedCents < r.billedCents
}

func (r BillingJournalRow) PaymentDetail() string {
	if r.receivedCents == 0 || r.receivedCents == r.billedCents {
		return ""
	}
	paid := "Поступило " + billing.Money(r.receivedCents) + " ₽. "
	if r.receivedCents > r.billedCents {
		return paid + "Переплата " + billing.Money(r.receivedCents-r.billedCents) + " ₽."
	}
	return paid + "К доплате " + billing.Money(r.billedCents-r.receivedCents) + " ₽."
}

func (row *BillingJournalRow) loadAmounts(lines []billing.Line, paidLines string) error {
	var amounts map[string]string
	if err := json.Unmarshal([]byte(paidLines), &amounts); err != nil {
		return err
	}
	row.amounts = make(map[string]LineAmounts, len(lines))
	for _, line := range lines {
		charged, err := billing.AmountCents(line.Amount)
		if err != nil {
			return err
		}
		var received int64
		if amount, ok := amounts[line.ID]; ok {
			received, err = billing.AmountCents(amount)
			if err != nil {
				return err
			}
		}
		row.amounts[line.ID] = LineAmounts{Charged: charged, Received: received}
		row.billedCents += charged
		row.receivedCents += received
	}
	row.Paid = row.Paid && row.receivedCents >= row.billedCents
	return nil
}

func (r BillingJournalRow) ScopedLines(scope string) []billing.Line {
	if scope == "all" {
		return r.Lines
	}
	var lines []billing.Line
	for _, line := range r.Lines {
		energy := line.ID == "power" || line.ID == "power_bill" || line.ID == "power_advance"
		water := line.ID == "cold" || line.ID == "hot" || line.ID == "impact" || line.ID == "sewer"
		if scope == "energy" && energy || scope == "water" && water {
			lines = append(lines, line)
		}
	}
	return lines
}

// BillingJournal reads document snapshots without loading the PDF archives.
func (s *Store) BillingJournal(id int64, from, to model.Period) ([]BillingJournalRow, error) {
	rows, err := s.db.Query(`SELECT p.month,p.snapshot,COALESCE(m.sent_at,''),COALESCE(b.paid,0),COALESCE(b.paid_lines,'{}')
		FROM billing_packages p LEFT JOIN billing_mail_status m USING(object_id,month)
		LEFT JOIN billing_payments b USING(object_id,month)
		WHERE p.object_id=? AND p.month>=? AND p.month<=? ORDER BY p.month DESC`, id, from.String(), to.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []BillingJournalRow
	for rows.Next() {
		var row BillingJournalRow
		var raw, paidLines string
		if err := rows.Scan(&row.Month, &raw, &row.SentAt, &row.Paid, &paidLines); err != nil {
			return nil, err
		}
		var doc billing.Document
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			return nil, err
		}
		p, err := model.ParsePeriod(row.Month)
		if err != nil {
			return nil, err
		}
		row.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
		if err := row.loadAmounts(doc.Lines, paidLines); err != nil {
			return nil, err
		}
		row.Label = p.Label()
		row.Number = doc.Number
		row.Date = doc.Date
		row.Total = doc.Total
		row.ObjectID = id
		row.Lines = doc.Lines
		result = append(result, row)
	}
	return result, rows.Err()
}

func (s *Store) BillingStatus(id int64, month string) BillingStatus {
	var status BillingStatus
	period, err := model.ParsePeriod(month)
	if err != nil {
		return status
	}
	rows, err := s.BillingJournal(id, period, period)
	if err != nil || len(rows) == 0 {
		return status
	}
	status.Saved = true
	status.BillingJournalRow = rows[0]
	_ = s.db.QueryRow(`SELECT attachment_count FROM billing_packages WHERE object_id=? AND month=?`, id, month).Scan(&status.Attachments)
	return status
}

const paymentAmountsSQL = `(SELECT json_group_object(json_extract(item.value,'$.ID'),json_extract(item.value,'$.Amount'))
	FROM json_each(p.snapshot,'$.Lines') item WHERE json_extract(item.value,'$.ID') IS NOT NULL)`

func (s *Store) SetBillingPaid(id int64, month string, paid bool) error {
	return s.SetReviewedBillingPaid(id, month, paid, "")
}

func (s *Store) SetReviewedBillingPaid(id int64, month string, paid bool, revision string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw, paidLines string
	var current BillingJournalRow
	if err := tx.QueryRow(`SELECT p.snapshot,COALESCE(b.paid,0),COALESCE(b.paid_lines,'{}')
		FROM billing_packages p LEFT JOIN billing_payments b USING(object_id,month)
		WHERE p.object_id=? AND p.month=?`, id, month).Scan(&raw, &current.Paid, &paidLines); err != nil {
		return err
	}
	if revision != "" && revision != fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) {
		return errors.New("Счёт изменился. Обновите страницу и проверьте сумму")
	}
	if paid && current.Paid {
		var d billing.Document
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			return err
		}
		if err := current.loadAmounts(d.Lines, paidLines); err != nil {
			return err
		}
		// Retrying a full-payment mark must not erase a credit from a downward revision.
		if current.Paid {
			return nil
		}
	}
	_, err = tx.Exec(`INSERT INTO billing_payments(object_id,month,paid,paid_lines)
		SELECT object_id,month,?1,CASE WHEN ?1 THEN `+paymentAmountsSQL+` ELSE NULL END
		FROM billing_packages p WHERE object_id=?2 AND month=?3
		ON CONFLICT(object_id,month) DO UPDATE SET paid=excluded.paid,paid_lines=excluded.paid_lines`, paid, id, month)
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) MarkBillingSent(id int64, month string) error {
	_, err := s.db.Exec(`INSERT INTO billing_mail_status VALUES(?,?,?) ON CONFLICT(object_id,month) DO UPDATE SET sent_at=excluded.sent_at`, id, month, time.Now().In(s.loc).Format("02.01.2006 15:04"))
	return err
}

type BillingSettings struct {
	Config    billing.Config
	Signature []byte
	Next      int
	Issued    bool
}

func loadBilling(q billingQuery, id int64) (BillingSettings, error) {
	b := BillingSettings{Config: billing.Default()}
	var raw string
	var last int
	err := q.QueryRow(`SELECT COALESCE((SELECT config FROM billing_configs WHERE object_id=objects.id),''),COALESCE((SELECT image FROM billing_signature WHERE id=1),X''),COALESCE((SELECT MAX(number) FROM billing_packages WHERE object_id=objects.id),0) FROM objects WHERE id=?`, id).Scan(&raw, &b.Signature, &last)
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &b.Config)
	}
	b.Next = b.Config.Start
	if last > 0 {
		b.Next = last + 1
		b.Issued = true
	}
	return b, err
}
func (s *Store) BillingSettings(id int64) (BillingSettings, error) { return loadBilling(s.db, id) }
func (s *Store) BillingEnabled(id int64) bool {
	var enabled bool
	_ = s.db.QueryRow(`SELECT json_extract(config,'$.Enabled') FROM billing_configs WHERE object_id=?`, id).Scan(&enabled)
	return enabled
}
func (s *Store) SaveBillingSettings(id int64, c billing.Config, image []byte) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	old, err := loadBilling(tx, id)
	if err != nil {
		return err
	}
	if old.Issued {
		c.Start = old.Config.Start
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO billing_configs VALUES(?,?) ON CONFLICT(object_id) DO UPDATE SET config=excluded.config`, id, string(raw)); err != nil {
		return err
	}
	if image != nil {
		if _, err = tx.Exec(`INSERT OR REPLACE INTO billing_signature VALUES(1,?)`, image); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type BillingPackage struct {
	Document           billing.Document
	Signature, Archive []byte
}

func (s *Store) BillingPackage(id int64, m string) (BillingPackage, error) {
	var p BillingPackage
	var raw string
	err := s.db.QueryRow(`SELECT snapshot,signature,archive FROM billing_packages WHERE object_id=? AND month=?`, id, m).Scan(&raw, &p.Signature, &p.Archive)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &p.Document)
	}
	return p, err
}

type BillingFile struct {
	Name string
	Data []byte
}

func PackFiles(files []BillingFile) ([]byte, error) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range files {
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Store})
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(f.Data); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func SafeLabel(v string) string {
	v = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" -_.", r) {
			return r
		}
		return '-'
	}, v)
	chars := []rune(v)
	if len(chars) > 56 {
		chars = chars[:56]
	}
	return strings.Trim(string(chars), " .")
}
func (s *Store) BillingFolder(id int64, d billing.Document) string {
	p, err := model.ParsePeriod(d.Month)
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(s.path), "Счета-Акты", fmt.Sprintf("%d — %s", id, SafeLabel(d.Object)), fmt.Sprint(p.Year), fmt.Sprintf("%02d", p.Month))
}

// The database transaction reserves the number and stores every byte together.
// Publication can be retried from that same committed package after a crash.
func (s *Store) IssueBilling(id int64, month string, build func(BillingSettings) (BillingPackage, error)) error {
	s.billingMu.Lock()
	defer s.billingMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM billing_packages WHERE object_id=? AND month=?)`, id, month).Scan(&exists); err != nil {
		return err
	}
	if exists {
		if err = tx.Rollback(); err != nil {
			return err
		}
		return s.publishBilling(id, month)
	}
	b, err := loadBilling(tx, id)
	if err != nil {
		return err
	}
	if !b.Config.Enabled {
		return errors.New("формирование выключено для объекта")
	}
	p, err := build(b)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(p.Document)
	if err != nil {
		return err
	}
	n, err := attachmentCount(p.Archive)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO billing_packages(object_id,month,number,snapshot,signature,archive,attachment_count) VALUES(?,?,?,?,COALESCE(?,X''),?,?)`, id, month, b.Next, string(raw), b.Signature, p.Archive, n)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.publishBilling(id, month)
}
func (s *Store) publishBilling(id int64, month string) error {
	p, err := s.BillingPackage(id, month)
	if err != nil {
		return err
	}
	return s.materializeBilling(id, month, p)
}
func (s *Store) PublishedBillingPackage(id int64, month string) (BillingPackage, error) {
	s.billingMu.Lock()
	defer s.billingMu.Unlock()
	p, err := s.BillingPackage(id, month)
	if err == nil {
		err = s.materializeBilling(id, month, p)
	}
	return p, err
}
func (s *Store) materializeBilling(id int64, month string, p BillingPackage) error {
	folder := s.BillingFolder(id, p.Document)
	if folder == "" || p.Document.Month != month {
		return errors.New("неверный месяц архива")
	}
	z, err := zip.NewReader(bytes.NewReader(p.Archive), int64(len(p.Archive)))
	if err != nil {
		return err
	}
	existing, err := os.ReadDir(folder)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	exists := err == nil
	complete := exists && len(existing) == len(z.File)
	var contents []BillingFile
	for _, f := range z.File {
		if !filepath.IsLocal(f.Name) || strings.ContainsAny(f.Name, "/\\:") || f.Method != zip.Store || f.UncompressedSize64 > 40<<20 {
			return errors.New("неверный файл комплекта")
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return err
		}
		contents = append(contents, BillingFile{f.Name, data})
		if complete {
			old, err := os.ReadFile(filepath.Join(folder, f.Name))
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			complete = err == nil && bytes.Equal(data, old)
		}
	}
	if complete {
		return nil
	}
	parent := filepath.Dir(folder)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(parent, ".комплект-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for _, f := range contents {
		if err = os.WriteFile(filepath.Join(staging, f.Name), f.Data, 0600); err != nil {
			return err
		}
	}
	// Keep the replaced copy intact, including any user-added files.
	var previous string
	if exists {
		recovery, err := os.MkdirTemp(parent, ".до-восстановления-")
		if err != nil {
			return err
		}
		previous = filepath.Join(recovery, filepath.Base(folder))
		if err = os.Rename(folder, previous); err != nil {
			return err
		}
	}
	if err = os.Rename(staging, folder); err != nil {
		if previous != "" {
			if undo := os.Rename(previous, folder); undo != nil {
				return fmt.Errorf("архив: %v; прежняя копия: %s (%w)", err, previous, undo)
			}
		}
		return err
	}
	return nil
}
func (s *Store) SyncBillingArchive() error {
	s.billingMu.Lock()
	defer s.billingMu.Unlock()
	return s.syncBillingArchive()
}
func (s *Store) syncBillingArchive() error {
	rows, err := s.db.Query(`SELECT object_id,month FROM billing_packages`)
	if err != nil {
		return err
	}
	type key struct {
		id int64
		m  string
	}
	var keys []key
	for rows.Next() {
		var k key
		if err = rows.Scan(&k.id, &k.m); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, k)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err = s.publishBilling(k.id, k.m); err != nil {
			return err
		}
	}
	return nil
}

// ReviseBilling atomically replaces a reviewed snapshot and clears its delivery mark.
func (s *Store) ReviseBilling(id int64, month, revision string, build func(BillingPackage) (BillingPackage, error)) error {
	s.billingMu.Lock()
	defer s.billingMu.Unlock()
	old, err := s.BillingPackage(id, month)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(old.Document)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != revision {
		return errors.New("Комплект уже изменился. Обновите страницу")
	}
	p, err := build(old)
	if err != nil {
		return err
	}
	raw, err = json.Marshal(p.Document)
	if err != nil {
		return err
	}
	count, err := attachmentCount(p.Archive)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec("UPDATE billing_packages SET snapshot=?,archive=?,attachment_count=? WHERE object_id=? AND month=?", string(raw), p.Archive, count, id, month)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM billing_mail_status WHERE object_id=? AND month=?", id, month); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.publishBilling(id, month)
}
