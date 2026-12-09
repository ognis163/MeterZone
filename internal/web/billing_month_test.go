package web

import (
	"bytes"
	"database/sql"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"indextro/internal/billing"
)

func TestBackdatedBillingEditAndDelete(t *testing.T) {
	_, st, h := newTestServer(t)
	cfg := billing.Default()
	cfg.Enabled = true
	signature, err := os.ReadFile("assets/icon-180.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveBillingSettings(1, cfg, signature); err != nil {
		t.Fatal(err)
	}
	const path = "/o/1/billing/"
	get := func(target string) string {
		t.Helper()
		res := request(t, h, "GET", target, nil, "")
		if res.Code != 200 {
			t.Fatalf("GET %s: %d %s", target, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	field := func(page, name string) string {
		t.Helper()
		m := regexp.MustCompile(`name="` + name + `"[^>]*value="([^"]*)"`).FindStringSubmatch(page)
		if len(m) == 0 {
			t.Fatalf("missing field %s", name)
		}
		return m[1]
	}
	issue := func(month, number string) {
		t.Helper()
		page := get(path + month)
		if got := field(page, "number"); got != number {
			t.Fatalf("%s suggested %s, want %s", month, got, number)
		}
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for k, v := range map[string]string{"token": field(page, "token"), "number": number, "date": month + "-01", "qty_heat": "2", "amt_heat": "150"} {
			if err := form.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		part, err := form.CreateFormFile("receipt", "receipt.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte("%PDF-1.7\nreceipt")); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", path+month+"/issue", &body)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Content-Type", form.FormDataContentType())
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != 204 {
			t.Fatalf("issue %s: %d %s", month, res.Code, res.Body.String())
		}
	}
	const month = "2026-12"
	issue("2027-02", "00124")
	issue(month, "00122")
	page := get(path + month)
	if !strings.Contains(page, "/delete") || !strings.Contains(page, "150,00 ₽") || strings.Contains(page, "Электроэнергия за") {
		t.Fatal("incorrect saved month view")
	}
	editForm := url.Values{"revision": {field(page, "revision")}, "number": {"124"}, "date": {"29.12.2026"}, "qty_heat": {"2"}, "amt_heat": {"150"}}
	if res := request(t, h, "POST", path+month+"/edit", editForm, ""); res.Code != 400 || !strings.Contains(res.Body.String(), "занят") {
		t.Fatal("duplicate number accepted or unexplained", res.Code)
	}
	editForm.Set("number", "120")
	if res := request(t, h, "POST", path+month+"/edit", editForm, ""); res.Code != 303 {
		t.Fatal(res.Code, res.Body.String())
	}
	pack, err := st.BillingPackage(1, month)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pack.Document.Subject, "00120") || len(pack.Document.Lines) != 1 {
		t.Fatal(pack.Document)
	}
	z, err := zipReader(pack)
	if err != nil || len(z.File) != 3 {
		t.Fatal("expected invoice, act and receipt", err)
	}
	for i, title := range []string{"Счёт", "Акт"} {
		if z.File[i].Name != title+" №00120 от 29.12.2026.pdf" {
			t.Fatal(z.File[i].Name)
		}
	}
	if got := field(get(path+"2026-11"), "number"); got != "00119" {
		t.Fatal("revised number was not used for November", got)
	}
	if err := st.SetBillingPaid(1, month, true); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkBillingSent(1, month, pack); err != nil {
		t.Fatal(err)
	}
	if res := request(t, h, "POST", path+month+"/delete", editForm, ""); res.Code != 400 {
		t.Fatal("stale deletion accepted", res.Code)
	}
	revision := field(get(path+month), "revision")
	folder := st.BillingFolder(1, pack.Document)
	extra := filepath.Join(folder, "личная заметка.txt")
	if err := os.WriteFile(extra, []byte("заметка"), 0600); err != nil {
		t.Fatal(err)
	}
	if res := request(t, h, "POST", path+month+"/delete", url.Values{"revision": {revision}}, ""); res.Code != 303 {
		t.Fatal(res.Code, res.Body.String())
	}
	if _, err := st.BillingPackage(1, month); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("package survived deletion", err)
	}
	files, err := os.ReadDir(folder)
	if err != nil || len(files) != 1 || files[0].Name() != filepath.Base(extra) {
		t.Fatal("unexpected files after deletion", files, err)
	}
	if !st.BillingStatus(1, "2027-02").Saved {
		t.Fatal("other month deleted")
	}
	issue(month, "00122")
	if status := st.BillingStatus(1, month); !status.Saved || status.Paid || status.SentAt != "" {
		t.Fatal(status)
	}
}
