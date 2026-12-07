package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"indextro/internal/model"
	"testing"
	"time"
)

func TestBackupDueMonth(t *testing.T) {
	st := newStore(t)
	dir := t.TempDir()
	if !st.BackupDueMonth(dir) {
		t.Fatal("без копий месяц должен быть не закрыт")
	}
	b, err := st.Backup(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.BackupDueMonth(dir) {
		t.Fatal("после копии в этом месяце новая не нужна")
	}

	prev := time.Now().AddDate(0, -1, -1)
	if err := os.Chtimes(b.Path, prev, prev); err != nil {
		t.Fatal(err)
	}
	if !st.BackupDueMonth(dir) {
		t.Fatal("копия прошлого месяца не должна закрывать текущий")
	}
}

func TestRetentionProtectsUnmanagedFiles(t *testing.T) {
	st, other := newStore(t), newStore(t)
	dir := t.TempDir()
	foreign, err := other.Backup(dir)
	if err != nil {
		t.Fatal(err)
	}
	protected := []string{foreign.Path}
	for _, name := range []string{"accounts.db", "meterzone-20260101-010101.db", "meterzone-20260101-010101-123.db", "meterzone-20260101-010101-1-" + st.backupOwner + "-" + strings.Repeat("0", 64) + ".db"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("foreign"), 0600); err != nil {
			t.Fatal(err)
		}
		protected = append(protected, path)
	}
	for i, path := range protected {
		stamp := time.Unix(int64(i), 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	var own []string
	for i := 0; i < 3; i++ {
		b, err := st.Backup(dir)
		if err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(int64(100+i), 0)
		if err := os.Chtimes(b.Path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		own = append(own, b.Path)
	}
	removed, err := st.PruneBackups(dir, 2)
	if err != nil || len(removed) != 1 || removed[0] != filepath.Base(own[0]) {
		t.Fatalf("removed %v: %v", removed, err)
	}
	for _, path := range append(protected, own[1:]...) {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRestoreRejectsFutureVersionBeforeReplacingData(t *testing.T) {
	st := newStore(t)
	obj := model.Object{Name: "Before restore"}
	if err := st.SaveObject(&obj); err != nil {
		t.Fatal(err)
	}
	src := newStore(t)
	b, err := src.Backup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", b.Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version=%d", schemaVersion+1)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := st.RestoreFrom(b.Path, dir); err == nil || !strings.Contains(err.Error(), "новее") {
		t.Fatalf("unexpected result: %v", err)
	}
	actual, err := st.Object(obj.ID)
	if err != nil || actual.Name != obj.Name {
		t.Fatalf("changed object: %v %v", actual, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("unexpected backups: %v %v", files, err)
	}
}
