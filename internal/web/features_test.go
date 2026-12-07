package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"indextro/internal/model"
)

func TestReadingSavePreservesLegacyCharges(t *testing.T) {
	_, st, h := newTestServer(t)
	period := "2026-08"
	if err := st.SaveMoney([]model.Money{{ObjectID: 1, Account: model.AccountEnergy, Charged: 1234}}, period); err != nil {
		t.Fatal(err)
	}
	rr := request(t, h, http.MethodPost, "/o/1/readings?m="+period, url.Values{"charged_energy": {"999"}}, "http://example.com")
	if rr.Code != http.StatusSeeOther {
		t.Fatal(rr.Code)
	}
	money, err := st.MoneyForMonth(1, period)
	if err != nil || money[model.AccountEnergy].Charged != 1234 {
		t.Fatalf("legacy amount changed: %v, %v", money, err)
	}
	rr = request(t, h, http.MethodPost, "/o/1/money?m="+period, url.Values{"field": {"charged"}, "account": {"energy"}, "value": {"999"}}, "http://example.com")
	if rr.Code < 400 {
		t.Fatal("retired endpoint accepted an amount")
	}
}

func TestSMTPConfigSave(t *testing.T) {
	srv, _, h := newTestServer(t)
	form := url.Values{
		"host":      {"smtp.example.ru"},
		"port":      {"465"},
		"user":      {"uchet@example.ru"},
		"password":  {"secret"},
		"from":      {"uchet@example.ru"},
		"from_name": {"Учёт"},
		"tls":       {"ssl"},
	}
	rr := request(t, h, http.MethodPost, "/settings/smtp", form, "http://example.com")
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("код %d: %s", rr.Code, rr.Body.String()[:min(500, rr.Body.Len())])
	}
	cfg := srv.loadSMTP()
	if cfg.Host != "smtp.example.ru" || cfg.Password != "secret" {
		t.Fatalf("настройки: %+v", cfg)
	}
	page := request(t, h, http.MethodGet, "/settings", nil, "")
	if strings.Contains(page.Body.String(), "secret") {
		t.Fatal("пароль попал в HTML")
	}
}

func TestSendWithoutSMTP(t *testing.T) {
	_, _, h := newTestServer(t)
	now := model.PeriodOf(time.Now())
	form := url.Values{
		"object": {"1"},
		"kind":   {"month"},
		"scope":  {"all"},
		"m":      {now.String()},
		"email":  {"test@example.ru"},
	}
	rr := request(t, h, http.MethodPost, "/reports/send", form, "http://example.com")
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("код %d", rr.Code)
	}
	if loc := rr.Header().Get("Location"); !strings.Contains(loc, "err=send") {
		t.Fatalf("Location = %q", loc)
	}
}

func TestSubMeterBadge(t *testing.T) {
	_, _, h := newTestServer(t)
	rr := request(t, h, http.MethodGet, "/?object=1", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("код %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "дублирующий") {
		t.Fatal("нет отметки дублирующего счётчика")
	}
	if strings.Contains(body, "data-money-row") {
		t.Fatal("обнаружены поля ручного ввода начислений")
	}
	if !strings.Contains(body, "data-save-status") {
		t.Fatal("нет индикатора автосохранения в шапке")
	}
	// Статус один: в карточках его больше нет.
	if strings.Contains(body, "data-autosave-status") || strings.Contains(body, "data-finance-status") {
		t.Fatal("статус автосохранения задвоен")
	}
}

func TestAutoSaveReading(t *testing.T) {
	_, st, h := newTestServer(t)
	now := model.PeriodOf(time.Now())
	meters, _ := st.Meters(1, false)
	m := meters[0]
	series, _ := st.ReadingsForObject(1)
	next := series[m.ID][now.String()] + 2

	current, _ := st.ReadingsForMonth(1, now.String())
	form := url.Values{"meter": {itoa(m.ID)}, "value": {formatTest(next)}, "revision": {current[m.ID].Revision}}
	rr := request(t, h, http.MethodPost, "/o/1/save?m="+now.String(), form, "http://example.com")
	if rr.Code != http.StatusOK {
		t.Fatalf("код %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("не JSON: %q", rr.Header().Get("Content-Type"))
	}
	got, _ := st.ReadingsForMonth(1, now.String())
	if got[m.ID].Value != next {
		t.Fatalf("значение %v, ожидалось %v", got[m.ID].Value, next)
	}

	bad := url.Values{"revision": {got[m.ID].Revision}, "meter": {itoa(m.ID)}, "value": {"0,1"}}
	rr = request(t, h, http.MethodPost, "/o/1/save?m="+now.String(), bad, "http://example.com")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("низкое значение: код %d", rr.Code)
	}
}

func TestSelectedObjectPersistsAcrossPages(t *testing.T) {
	_, _, h := newTestServer(t)

	rr := request(t, h, http.MethodGet, "/?object=2", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("главная: код %d", rr.Code)
	}
	found := false
	for _, c := range rr.Result().Cookies() {
		if c.Name == objectCookie && c.Value == "2" {
			found = true
		}
	}
	if !found {
		t.Fatal("выбранный объект не сохранён в cookie")
	}

	withCookie := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = "127.0.0.1:34567"
		req.AddCookie(&http.Cookie{Name: objectCookie, Value: "2"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// /reports — старая ссылка: она перенаправляет в журнал с тем же объектом.
	redirect := withCookie("/reports?object=2")
	if redirect.Code != http.StatusFound {
		t.Fatalf("отчёты: код %d", redirect.Code)
	}
	if loc := redirect.Header().Get("Location"); !strings.Contains(loc, "/journal") {
		t.Fatalf("старая ссылка ведёт не в журнал: %q", loc)
	}

	journal := withCookie("/journal")
	if journal.Code != http.StatusOK {
		t.Fatalf("журнал: код %d", journal.Code)
	}
	journalBody := journal.Body.String()
	if !strings.Contains(journalBody, "object=2") || !strings.Contains(journalBody, "is-active") {
		t.Fatal("в журнале выбран не тот объект")
	}
}
func TestThemeAsset(t *testing.T) {
	_, _, h := newTestServer(t)
	rr := request(t, h, http.MethodGet, "/assets/theme.js", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("код %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "localStorage") {
		t.Fatal("в theme.js нет сохранения темы")
	}
}
