package store

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"indextro/internal/billing"
	"indextro/internal/model"
)

func TestBillingRetryAndRecovery(t *testing.T) {
	st := newStore(t)
	o := model.Object{Name: "Помещение / 1"}
	if err := st.SaveObject(&o); err != nil {
		t.Fatal(err)
	}
	c := billing.Default()
	c.Enabled = true
	if err := st.SaveBillingSettings(o.ID, c, []byte("signature")); err != nil {
		t.Fatal(err)
	}
	month := "2026-08"
	if err := st.IssueBilling(o.ID, month, func(BillingSettings) (BillingPackage, error) { return BillingPackage{}, errors.New("PDF") }); err == nil {
		t.Fatal("expected rollback")
	}
	var built atomic.Int32
	build := func(b BillingSettings) (BillingPackage, error) {
		built.Add(1)
		if b.Next != 124 {
			return BillingPackage{}, errors.New("lost number")
		}
		data, err := PackFiles([]BillingFile{{"Акт.pdf", []byte("archived")}})
		return BillingPackage{Document: billing.Document{Object: o.Name, Month: month, Number: "00124"}, Archive: data}, err
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := st.IssueBilling(o.ID, month, build); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if built.Load() != 1 {
		t.Fatalf("built %d times", built.Load())
	}
	pack, err := st.BillingPackage(o.ID, month)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkBillingSent(o.ID, month, pack); err != nil {
		t.Fatal(err)
	}
	if err := st.SetBillingPaid(o.ID, month, true); err != nil {
		t.Fatal(err)
	}
	b, err := st.Backup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := st.BillingFolder(o.ID, pack.Document)
	if err = os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if err = st.DeleteObject(o.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = st.RestoreFrom(b.Path, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	f, err := os.ReadFile(filepath.Join(folder, "Акт.pdf"))
	if err != nil || string(f) != "archived" {
		t.Fatal(string(f), err)
	}
	if status := st.BillingStatus(o.ID, month); !status.Saved || !status.Paid || status.SentAt == "" {
		t.Fatal(status)
	}
	settings, err := st.BillingSettings(o.ID, model.Period{Year: 2026, Month: 9})
	if err != nil || settings.Next != 125 || string(settings.Signature) != "signature" || !settings.Config.Enabled {
		t.Fatal(settings, err)
	}
}
