package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"indextro/internal/model"
)

func TestCollisionPreservesBothMoneyRows(t *testing.T) {
	st := newStore(t)
	obj := model.Object{Name: "Контроль"}
	if err := st.SaveObject(&obj); err != nil {
		t.Fatal(err)
	}
	_, err := st.db.Exec(`INSERT INTO money(object_id,period,account,charged,updated_at) VALUES (?1,'2026-04','water',12,''),(?1,'2026-04','water_cold',34,'');`, obj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec("PRAGMA user_version=8"); err != nil {
		t.Fatal(err)
	}
	path := st.Path()
	st.Close()
	for i := 0; i < 2; i++ {
		if other, err := Open(path, time.UTC); err == nil {
			other.Close()
			t.Fatal("открытие с конфликтом")
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count, total int
	if err := db.QueryRow("SELECT COUNT(*),SUM(charged) FROM money").Scan(&count, &total); err != nil || count != 2 || total != 46 {
		t.Fatal(count, total, err)
	}
	copies, err := filepath.Glob(filepath.Join(filepath.Dir(path), "before-upgrade", "*.db"))
	if err != nil || len(copies) != 2 {
		t.Fatal(copies, err)
	}
}

func TestReviewedDeleteAndHistory(t *testing.T) {
	st := newStore(t)
	obj := model.Object{Name: "Объект"}
	if err := st.SaveObject(&obj); err != nil {
		t.Fatal(err)
	}
	before, err := st.ObjectImpact(obj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO billing_configs VALUES(?,'{}')`, obj.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteObjectReviewed(obj.ID, before.Token()); !errors.Is(err, ErrImpactChanged) {
		t.Fatal(err)
	}
	old := model.Meter{ObjectID: obj.ID, Resource: model.Energy}
	if err := st.SaveMeter(&old); err != nil {
		t.Fatal(err)
	}
	child := model.Meter{ObjectID: obj.ID, Resource: model.Energy, ParentID: old.ID}
	if err := st.SaveMeter(&child); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveReading(child.ID, "2026-01", 10, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteMeter(old.ID); err != nil {
		t.Fatal(err)
	}
	m, err := st.Meter(child.ID)
	if err != nil || m.ParentID != old.ID {
		t.Fatal(m.ParentID, err)
	}
	if _, err := st.db.Exec("UPDATE meters SET parent_id=0 WHERE id=?", child.ID); err == nil {
		t.Fatal("разорвана историческая связь")
	}
	if _, err := st.db.Exec("UPDATE readings SET period='2026-13'"); err == nil {
		t.Fatal("сохранён неверный месяц")
	}
	if _, err := st.db.Exec("UPDATE readings SET value=-1"); err == nil {
		t.Fatal("сохранено отрицательное значение")
	}
}

func TestSMTPSecretAndConcurrentBackups(t *testing.T) {
	st := newStore(t)
	const marker = "QA-only-password-marker"
	if err := st.SetSetting("smtp", `{"password":"`+marker+`"}`); err != nil {
		t.Fatal(err)
	}
	path := st.Path()
	st.Close()
	up, err := Open(path, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	if strings.Contains(up.Setting("smtp", ""), marker) {
		t.Fatal("пароль остался в настройках")
	}
	dir := t.TempDir()
	ch := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			b, err := up.Backup(dir)
			if err == nil {
				err = ValidateDBFile(b.Path)
			}
			ch <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-ch; err != nil {
			t.Fatal(err)
		}
	}
	files, err := up.ListBackups(dir)
	if err != nil || len(files) != 2 {
		t.Fatal(len(files), err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f.Path)
		if err != nil || strings.Contains(string(raw), marker) {
			t.Fatal("небезопасная копия", err)
		}
	}
}
