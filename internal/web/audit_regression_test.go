package web

import (
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"indextro/internal/model"
)

func TestStrictMonthsAndRevisions(t *testing.T) {
	_, st, h := newTestServer(t)
	month := model.PeriodOf(time.Now()).String()
	meters, err := st.Meters(1, false)
	if err != nil {
		t.Fatal(err)
	}
	m := meters[0]
	readings, err := st.ReadingsForMonth(1, month)
	if err != nil {
		t.Fatal(err)
	}
	original := readings[m.ID]
	form := url.Values{"meter": {itoa(m.ID)}, "value": {formatTest(original.Value + 1)}, "revision": {original.Revision}}
	for _, path := range []string{"/save", "/readings", "/clear"} {
		for _, query := range []string{"", "?m=", "?m=2026-13", "?m=2026-%2B1"} {
			if rr := request(t, h, "POST", "/o/1"+path+query, form, ""); rr.Code != 400 {
				t.Fatalf("%s%s: %d", path, query, rr.Code)
			}
		}
	}
	url := "/o/1/save?m=" + month
	if rr := request(t, h, "POST", url, form, ""); rr.Code != 200 {
		t.Fatal(rr.Code, rr.Body.String())
	}
	form.Set("value", formatTest(original.Value+2))
	if rr := request(t, h, "POST", url, form, ""); rr.Code != 409 {
		t.Fatal(rr.Code)
	}
	updated, err := st.ReadingsForMonth(1, month)
	if err != nil || updated[m.ID].Value != original.Value+1 {
		t.Fatal(err)
	}
}

func TestReadinessAndPasswordlessAccess(t *testing.T) {
	_, st, h := newTestServer(t)
	// Existing installations can still have this legacy setting.
	if err := st.SetSetting("access_enabled", "1"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/healthz", "/objects", "/settings", "/journal"} {
		rr := request(t, h, "GET", path, nil, "")
		if rr.Code != 200 || rr.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("%s: %d", path, rr.Code)
		}
	}
	if _, err := st.DB().Exec("ALTER TABLE readings RENAME TO unavailable_readings"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		code int
	}{{"/?object=1", 500}, {"/healthz", 503}, {"/livez", 204}} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.RemoteAddr = "127.0.0.1:1000"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != tc.code {
			t.Fatal(tc.path, rr.Code)
		}
	}
}
