package billing

import (
	"indextro/internal/model"
	"strings"
	"testing"
)

func TestSupplierRows(t *testing.T) {
	power := "Итого начислено   623   7 568,54   1 665,08   9 233,62\nПлатёж    -5 558,50\nИтого к оплате   3 675,12"
	heat := "Норматив/  Объем  Начислено  Перерасчет\nОтопление, Гкал    9 827,84   9 827,84   0,018   0,846   2 904,21   2 456,96   0,00   0,00   0,00   2 456,96"
	for _, tc := range []struct {
		id, text string
		v        Value
	}{
		{"power", power, Value{"623", "9233.62"}}, {"heat", heat, Value{"0.846", "2456.96"}},
		{"power", "Итого к оплате   3 675,12", Value{}}, {"power", power + "\n" + power, Value{}},
		{"power_bill", power, Value{Amount: "3675.12"}},
		{"power_advance", "Итого к оплате:   5 558,50", Value{Amount: "5558.50"}},
		{"power_advance", "Наименование   Без НДС, руб.   НДС (22%), руб.   Всего с НДС, руб.\nИтого к оплате   1 626,46   357,82   1 984,28\nИтого к оплате: Одна тысяча девятьсот восемьдесят четыре рубля 28 копеек", Value{Amount: "1984.28"}},
		{"power_advance", "Наименование   Без НДС, руб.   НДС (22%), руб.   Всего с НДС, руб.\nИтого к оплате   2 164,02   476,08   2 640,10", Value{Amount: "2640.10"}},
		{"cold", "Услуга   Количество   Начислено   Остаток\nХолодная вода   2,5   156,21   89,00", Value{"2.5", "156.21"}},
	} {
		if v := recognizeText(tc.id, tc.text); v != tc.v {
			t.Fatalf("%s: %+v, want %+v", tc.id, v, tc.v)
		}
	}
}

func TestPowerInvoiceAndAdvance(t *testing.T) {
	config := Config{Services: []string{"power"}, PowerWithAdvance: true}
	january := model.Period{Year: 2027, Month: 1}
	values := map[string]Value{"power_bill": {Amount: "3675.12"}, "power_advance": {Amount: "5558.50"}}
	d, err := NewDocument(config, "", january, "2027-01-31", 1, values, true)
	if err != nil || d.Total != "9 233,62 ₽" || len(d.Lines) != 2 {
		t.Fatalf("document %+v, error %v", d, err)
	}
	if d.Lines[0].Period != "декабрь 2026" || d.Lines[1].Period != "январь 2027" {
		t.Fatalf("unexpected periods %+v", d.Lines)
	}
	delete(values, "power_advance")
	if d, err := NewDocument(config, "", january, "2027-01-31", 1, values, true); err != nil || len(d.Lines) != 1 || d.Total != "3 675,12 ₽" {
		t.Fatal(d, err)
	}
}
func TestAugustDocument(t *testing.T) {
	p, _ := model.NewPeriod(2026, 8)
	vals := map[string]Value{"power": {"623", "9233,62"}, "heat": {"0.846", "2456.96"}}
	d, err := NewDocument(Default(), "Гагарина 42", p, "2026-08-31", 124, vals, true)
	if err != nil || d.Total != "11 690,58 ₽" || d.Lines[0].Price != "14,82" || d.Number != "00124" || !strings.Contains(d.Words, "пятьдесят восемь копеек") {
		t.Fatalf("%+v %v", d, err)
	}
	delete(vals, "heat")
	for _, final := range []bool{false, true} {
		d, err := NewDocument(Default(), "", p, "2026-08-31", 124, vals, final)
		if err != nil || len(d.Lines) != 1 || d.Lines[0].ID != "power" || d.Total != "9 233,62 ₽" {
			t.Fatal(d, err)
		}
	}
	for _, invalid := range []Value{{}, {Amount: "20"}, {Quantity: "2"}, {Quantity: "0", Amount: "20"}} {
		if _, err := NewDocument(Default(), "", p, "2026-08-31", 124, map[string]Value{"heat": invalid}, true); err == nil {
			t.Fatalf("issued invalid row %+v", invalid)
		}
	}
	d, err = NewDocument(Default(), "", p, "2026-08-31", 124, map[string]Value{"heat": {"0", "0"}}, true)
	if err != nil || len(d.Lines) != 1 || d.Total != "0,00 ₽" {
		t.Fatal(d, err)
	}
}
