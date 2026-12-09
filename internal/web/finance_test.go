package web

import (
	"database/sql"
	"indextro/internal/billing"
	"indextro/internal/store"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"indextro/internal/model"
)

func TestReportsPreviewUsesResourceNames(t *testing.T) {
	_, _, h := newTestServer(t)
	now := model.PeriodOf(time.Now())
	rr := request(t, h, http.MethodGet, "/reports/preview?object=1&kind=range&from="+now.String()+"&to="+now.String()+"&scope=all", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("код %d", rr.Code)
	}
	body := rr.Body.String()
	for _, want := range []string{"Ведомость показаний", "ХВС", "ГВС", "кВт·ч", "Приборы учёта"} {
		if !strings.Contains(body, want) {
			t.Fatalf("в ведомости нет %q", want)
		}
	}
	if strings.Contains(body, ">Кухня<") {
		t.Fatal("в предпросмотре остались названия точек установки")
	}
}

func TestParseMoneyRejectsNaN(t *testing.T) {
	for _, raw := range []string{"NaN", "nan", "+Inf", "-Inf", "Infinity"} {
		if _, err := parseMoney(raw); err == nil {
			t.Fatalf("%q принят как сумма", raw)
		}
	}
}

// TestRecordTotals проверяет арифметику строки таблицы начислений:
// оплачено — по отметкам позиций, к оплате — всё остальное.
func TestRecordTotals(t *testing.T) {
	rec := model.Record{AdvanceSum: 12000, InvoiceSum: 8500, InvoicePaid: true}
	if got := rec.Total(); got != 20500 {
		t.Fatalf("итого: %v, ожидалось 20500", got)
	}
	if got := rec.Paid(); got != 8500 {
		t.Fatalf("оплачено: %v, ожидалось 8500", got)
	}
	if got := rec.Due(); got != 12000 {
		t.Fatalf("к оплате: %v, ожидалось 12000", got)
	}
	if got := (model.Record{AdvanceSum: 1000, AdvancePaid: true}).Due(); got != 0 {
		t.Fatalf("оплаченный аванс: к оплате %v", got)
	}
}

func TestBillingChargesAndPayment(t *testing.T) {
	_, st, h := newTestServer(t)
	period := model.Period{Year: 2026, Month: 9}
	c := billing.Default()
	c.Services = []string{"power", "cold"}
	c.PowerWithAdvance = true
	c.Enabled = true
	if err := st.SaveBillingSettings(1, c, nil); err != nil {
		t.Fatal(err)
	}
	entry := "/?object=1&m=2026-09"
	journal := "/journal?object=1&from=2026-09&to=2026-09"
	payment := "/o/1/billing/2026-09/payment"
	setPaid := func(path, value string) int {
		return request(t, h, http.MethodPost, path, url.Values{"paid": {value}}, "http://example.com").Code
	}
	if setPaid(payment, "1") != http.StatusNotFound {
		t.Fatal("payment accepted before issue")
	}
	if page := request(t, h, "GET", entry, nil, "").Body.String(); !strings.Contains(page, "Начисления появятся") || strings.Contains(page, "data-invoice-payment") {
		t.Fatal("incorrect empty state")
	}
	err := st.IssueBilling(1, period.String(), func(b store.BillingSettings) (store.BillingPackage, error) {
		d, err := billing.NewDocument(b.Config, "Дом", period, "2026-09-30", b.Next, map[string]billing.Value{
			"power_bill": {Amount: "2000.10"}, "power_advance": {Amount: "1000.25"}, "cold": {Quantity: "2", Amount: "300.50"},
		}, true)
		if err != nil {
			return store.BillingPackage{}, err
		}
		zip, err := store.PackFiles([]store.BillingFile{{Name: "счёт.pdf", Data: []byte("invoice")}})
		return store.BillingPackage{Document: d, Archive: zip}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Enabled = false // Existing invoices still have a payable balance after setup changes.
	if err := st.SaveBillingSettings(1, c, nil); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"0", "1", "1", "0"} {
		if code := setPaid(payment, value); code != http.StatusNoContent {
			t.Fatal(code)
		}
		for _, path := range []string{entry, journal} {
			rr := request(t, h, "GET", path, nil, "")
			body := rr.Body.String()
			wantPaid := "false"
			if value == "1" {
				wantPaid = "true"
			}
			for _, want := range []string{"3 300,85 ₽", "Электроэнергия за август 2026", "Аванс за электроэнергию за сентябрь 2026", "300,50 ₽", `data-invoice-payment="` + payment + `" aria-pressed="` + wantPaid + `"`, "</html>"} {
				if rr.Code != 200 || !strings.Contains(body, want) {
					t.Fatalf("%s missing %q", path, want)
				}
			}
			wantStatus := "Не отправлен"
			if value == "1" {
				wantStatus = "Оплачен"
			}
			if !strings.Contains(body, `data-sent="false" title="`+wantStatus+`"`) {
				t.Fatalf("%s missing invoice status %q", path, wantStatus)
			}
			if strings.Contains(body, "data-money-grid") || strings.Contains(body, "data-money-row") {
				t.Fatal("manual charges editor still visible")
			}
		}
	}
	if setPaid(payment, "invalid") != 400 || setPaid("/o/2/billing/2026-09/payment", "1") != 404 {
		t.Fatal("invalid payment accepted")
	}
	pkg, err := st.BillingPackage(1, period.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkBillingSent(1, period.String(), pkg); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{entry, journal} {
		if page := request(t, h, "GET", path, nil, "").Body.String(); !strings.Contains(page, `data-paid="false" data-sent="true" title="Отправлен"`) {
			t.Fatalf("%s missing sent status", path)
		}
	}
	water := request(t, h, "GET", journal+"&scope=water", nil, "").Body.String()
	if !strings.Contains(water, "300,50 ₽") || strings.Contains(water, "2 000,10 ₽") {
		t.Fatal("water scope included wrong invoice lines")
	}
	if setPaid(payment, "1") != 204 {
		t.Fatal("payment failed")
	}
	csv := request(t, h, "GET", "/export.csv?object=1&kind=charges&from=2026-09&to=2026-09&scope=water", nil, "").Body.String()
	if !strings.Contains(csv, ";300,5;300,5;300,5;0") || strings.Contains(csv, "2 000,1") {
		t.Fatal(csv)
	}
	full := request(t, h, "GET", "/o/1/journal.csv", nil, "")
	for _, want := range []string{"2026-09;Счёт и акт;", ";3 300,85;Оплачен;", "2026-09;Начисление;", ";300,50;300,50", ";Показания;", ";Показания дубля;"} {
		if full.Code != 200 || !strings.Contains(full.Body.String(), want) {
			t.Fatalf("full journal missing %q", want)
		}
	}
	if strings.Contains(full.Body.String(), "Магазин") {
		t.Fatal("full journal included another object")
	}
	report := request(t, h, "GET", "/reports/preview?object=1&kind=charges&from=2026-09&to=2026-09&scope=energy", nil, "")
	if report.Code != 200 || !strings.Contains(report.Body.String(), "3 000,35") {
		t.Fatalf("wrong charges report: %d", report.Code)
	}
}

func TestRevisedPaidInvoiceAcrossRestoreAndReports(t *testing.T) {
	srv, st, h := newTestServer(t)
	period := model.Period{Year: 2026, Month: 11}
	const month = "2026-11"
	const path = "/o/1/billing/" + month
	cfg := billing.Config{Enabled: true, Start: 1, Services: []string{"cold"}, Subject: "Счёт на {сумма}", Body: "По счёту №{номер} начислено {сумма}."}
	if err := st.SaveBillingSettings(1, cfg, nil); err != nil {
		t.Fatal(err)
	}
	err := st.IssueBilling(1, month, func(b store.BillingSettings) (store.BillingPackage, error) {
		doc, err := billing.NewDocument(b.Config, "Дом", period, "2026-11-30", b.Next, map[string]billing.Value{"cold": {Quantity: "10", Amount: "100"}}, true)
		if err != nil {
			return store.BillingPackage{}, err
		}
		// The v10 snapshot stored rendered mail only.
		doc.MailTemplate = nil
		archive, err := store.PackFiles([]store.BillingFile{{Name: "invoice.pdf", Data: []byte("invoice")}, {Name: "act.pdf", Data: []byte("act")}})
		return store.BillingPackage{Document: doc, Archive: archive}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetBillingPaid(1, month, true); err != nil {
		t.Fatal(err)
	}
	// Build an authentic pre-change payment table. Test both direct upgrade and restore.
	legacy, err := st.Backup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", legacy.Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("ALTER TABLE billing_payments DROP COLUMN paid_lines; PRAGMA user_version=10"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RestoreFrom(legacy.Path, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	migrated, err := store.Open(legacy.Path, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	original := migrated.BillingStatus(1, month)
	if err := migrated.Close(); err != nil {
		t.Fatal(err)
	}
	if !original.Paid || original.AmountsFor(original.Lines[0]).Received != 10000 {
		t.Fatal(original)
	}
	get := func(url string) string {
		t.Helper()
		res := request(t, h, "GET", url, nil, "")
		if res.Code != 200 {
			t.Fatalf("%s: %d %s", url, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	revisionField := regexp.MustCompile(`name="revision" value="([a-f0-9]+)"`)
	edit := func(amount string) string {
		t.Helper()
		fields := revisionField.FindStringSubmatch(get(path + "/edit"))
		if len(fields) != 2 {
			t.Fatal("missing document revision")
		}
		res := request(t, h, "POST", path+"/edit", url.Values{"revision": {fields[1]}, "date": {"30.11.2026"}, "qty_cold": {"10"}, "amt_cold": {amount}}, "")
		if res.Code != http.StatusSeeOther {
			t.Fatalf("edit: %d %s", res.Code, res.Body.String())
		}
		return fields[1]
	}
	oldRevision := edit("120.00")
	for _, url := range []string{"/?object=1&m=" + month, "/journal?object=1&from=" + month + "&to=" + month} {
		if page := get(url); !strings.Contains(page, "Поступило 100,00 ₽. К доплате 20,00 ₽.") {
			t.Fatal("partial payment missing on " + url)
		}
	}
	if mail := get(path); !strings.Contains(mail, "Счёт на 120,00 ₽") || !strings.Contains(mail, "начислено 120,00 ₽.") {
		t.Fatal("stale mail")
	}
	for _, action := range []string{"/payment", "/mail"} {
		stale := request(t, h, "POST", path+action, url.Values{"revision": {oldRevision}, "paid": {"1"}}, "")
		if stale.Code != 400 || !strings.Contains(stale.Body.String(), "изменился") {
			t.Fatalf("stale %s: %d", action, stale.Code)
		}
	}
	check := func(charged, received, due float64) {
		t.Helper()
		obj, err := st.Object(1)
		if err != nil {
			t.Fatal(err)
		}
		data, err := srv.buildMoneyRange(obj, period, period, period, "water")
		if err != nil {
			t.Fatal(err)
		}
		if data.Totals.Total != charged || data.Totals.Paid != received || data.Totals.Due != due {
			t.Fatal(data.Totals)
		}
		doc := chargesDocument(data)
		rows := doc.Sections[len(doc.Sections)-1].Rows
		if rows[1].Cells[3].Text != model.FormatMoney(received) || rows[2].Cells[3].Text != model.FormatMoney(due) {
			t.Fatalf("incorrect PDF/HTML totals: %+v", rows)
		}
		csv := get("/export.csv?kind=charges&object=1&scope=water&from=" + month + "&to=" + month)
		if !strings.Contains(csv, ";"+model.FormatValue(charged)+";"+model.FormatValue(received)+";"+model.FormatValue(due)) {
			t.Fatal(csv)
		}
	}
	check(120, 100, 20)
	backup, err := st.Backup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Body = "Другой шаблон {сумма}"
	if err := st.SaveBillingSettings(1, cfg, nil); err != nil {
		t.Fatal(err)
	}
	edit("80")
	// A repeated notification that the invoice is paid must leave the credit intact.
	if err := st.SetBillingPaid(1, month, true); err != nil {
		t.Fatal(err)
	}
	check(80, 100, -20)
	if pdf := get("/pdf?kind=charges&object=1&scope=water&from=" + month + "&to=" + month); !strings.HasPrefix(pdf, "%PDF") {
		t.Fatal("invalid charges PDF")
	}
	if mail := get(path); !strings.Contains(mail, "начислено 80,00 ₽.") {
		t.Fatal("issued template was not preserved")
	}
	if page := get("/?object=1&m=" + month); !strings.Contains(page, "Переплата 20,00 ₽.") {
		t.Fatal("credit missing")
	}
	if _, err := st.RestoreFrom(backup.Path, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	check(120, 100, 20)
	if err := st.SetBillingPaid(1, month, true); err != nil {
		t.Fatal(err)
	}
	check(120, 120, 0)
}
