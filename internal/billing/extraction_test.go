package billing

import "testing"

func TestExtractionRules(t *testing.T) {
	rule := ExtractionRule{Enabled: true, Name: "Новый поставщик", Match: "ХВС", QuantityColumn: "Объем", AmountColumn: "Сумма с НДС", Address: true}
	text := "Адрес  Услуга  Объем  Сумма с НДС\nг.Самара, ул.Победы, 142/15, 88  ХВС  2,3  120,50\nг.Самара, ул.Победы, 142/15, 89  ХВС  8  999\n"
	result, err := ApplyExtractionRule(text, "ул. Победы 142 кв 88", rule)
	if err != nil || result.Value != (Value{"2.3", "120.50"}) {
		t.Fatalf("extraction: %+v %v", result, err)
	}
	result, err = ApplyExtractionRule(text+"Победы 142/20, 88  ХВС  4  200\n", "Победы 142 кв 88", rule)
	if err != nil || len(result.Candidates) != 2 || result.Amount != "" {
		t.Fatalf("ambiguous address: %+v %v", result, err)
	}
	result, err = ApplyExtractionRule(text+"Победы 142, 88  ХВС  1  10\n", "Победы 142 кв 88", rule)
	if err != nil || result.Amount != "10" {
		t.Fatalf("exact priority: %+v %v", result, err)
	}
	rule.Address = false
	rule.Filter = "142/15, 89"
	rule.QuantityColumn = "3"
	rule.AmountColumn = "4"
	result, err = ApplyExtractionRule(text, "", rule)
	if err != nil || result.Value != (Value{"8", "999"}) {
		t.Fatalf("literal filter and numbered columns: %+v %v", result, err)
	}
	rule.Filter = ""
	rule.AmountColumn = "Отсутствует"
	result, err = ApplyExtractionRule(text, "", rule)
	if err != nil || len(result.Candidates) != 0 {
		t.Fatalf("missing heading: %+v %v", result, err)
	}
}

func TestWaterAddressVariants(t *testing.T) {
	for _, tc := range []struct {
		row, want string
		match     bool
	}{
		{"г.Самара, ул.Победы, 142/15, 88", "ул. Победы 142 кв 88", true},
		{"Победы 142/15, 89", "Победы 142 кв 88", false},
		{"Победы 142/16, 88", "Победы 142/15 кв 88", false},
		{"Победы 142а, 88", "Победы 142 кв 88", false},
	} {
		if got := AddressMatches(tc.row, tc.want, true); got != tc.match {
			t.Errorf("%s / %s: %v", tc.row, tc.want, got)
		}
	}
}
