package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"indextro/internal/model"
)

func TestReplacementMigrationAndRestore(t *testing.T) {
	st := newStore(t)
	obj := model.Object{Name: "Корпус"}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(st.SaveObject(&obj))
	old := model.Meter{ObjectID: obj.ID, Resource: model.WaterCold, Serial: "A", Archived: true}
	check(st.SaveMeter(&old))
	check(st.SaveReading(old.ID, "2026-04", 95, ""))
	// Воспроизводим схему v8 с реальным показанием в одноразовой БД.
	_, err := st.db.Exec("DROP INDEX idx_meters_replaces; ALTER TABLE meters DROP COLUMN replaces_id; PRAGMA user_version=8")
	check(err)
	dir := filepath.Join(t.TempDir(), "backup")
	prior, err := st.Backup(dir)
	check(err)
	check(st.Close())
	st, err = Open(st.Path(), time.UTC)
	check(err)
	defer st.Close()
	var version int
	check(st.db.QueryRow("PRAGMA user_version").Scan(&version))
	if version != schemaVersion {
		t.Fatal(version)
	}
	next := model.Meter{ObjectID: obj.ID, Resource: old.Resource, Serial: "B", StartValue: 2, ReplacesID: old.ID}
	check(st.SaveMeter(&next))
	check(st.SaveReading(next.ID, "2026-04", 7, ""))
	backup, err := st.Backup(filepath.Join(t.TempDir(), "new"))
	check(err)
	for _, tc := range []struct {
		path  string
		count int
	}{{prior.Path, 1}, {backup.Path, 2}} {
		stats, err := st.RestoreFrom(tc.path, dir)
		check(err)
		if stats.Meters != tc.count || stats.Readings != tc.count {
			t.Fatal(stats)
		}
		ms, err := st.Meters(obj.ID, true)
		check(err)
		if ms[0].ReplacesID != 0 || len(ms) != tc.count {
			t.Fatal(ms)
		}
		if tc.count == 2 && (ms[1].ReplacesID != old.ID || ms[0].ReplacedByID != next.ID) {
			t.Fatal(ms)
		}
		readings, err := st.ReadingsForObject(obj.ID)
		check(err)
		if readings[old.ID]["2026-04"] != 95 || tc.count == 2 && readings[next.ID]["2026-04"] != 7 {
			t.Fatal(readings)
		}
	}
}

func TestReplacementChainConstraints(t *testing.T) {
	st := newStore(t)
	a, b := model.Object{Name: "A"}, model.Object{Name: "B"}
	for _, o := range []*model.Object{&a, &b} {
		if err := st.SaveObject(o); err != nil {
			t.Fatal(err)
		}
	}
	old := model.Meter{ObjectID: a.ID, Resource: model.Energy}
	if err := st.SaveMeter(&old); err != nil {
		t.Fatal(err)
	}
	next := model.Meter{ObjectID: a.ID, Resource: model.Energy, ReplacesID: old.ID}
	reject := func(m model.Meter, want error) {
		t.Helper()
		if err := st.SaveMeter(&m); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	reject(next, ErrMeterReplacement)
	old.Archived = true
	if err := st.SaveMeter(&old); err != nil {
		t.Fatal(err)
	}
	wrong := next
	wrong.ObjectID = b.ID
	reject(wrong, ErrMeterReplacement)
	wrong = next
	wrong.Resource = model.WaterHot
	reject(wrong, ErrMeterReplacement)
	type result struct {
		m   model.Meter
		err error
	}
	done := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func(m model.Meter) { err := st.SaveMeter(&m); done <- result{m, err} }(next)
	}
	success := 0
	for i := 0; i < 2; i++ {
		r := <-done
		if r.err == nil {
			success++
			next = r.m
		} else if !errors.Is(r.err, ErrMeterReplacement) {
			t.Fatal(r.err)
		}
	}
	if success != 1 {
		t.Fatalf("%d successors", success)
	}
	old.Archived = false
	reject(old, ErrMeterHasSuccessor)
	old.Archived = true
	next.Archived = true
	if err := st.SaveMeter(&next); err != nil {
		t.Fatal(err)
	}
	third := model.Meter{ObjectID: a.ID, Resource: model.Energy, ReplacesID: next.ID, Archived: true}
	if err := st.SaveMeter(&third); err != nil {
		t.Fatal(err)
	}
	old.ReplacesID = third.ID
	reject(old, ErrMeterReplacement)
	third.ReplacesID = third.ID
	reject(third, ErrMeterReplacement)
}
