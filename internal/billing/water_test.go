package billing

import (
	"fmt"
	"strings"
	"testing"
)

func TestWaterByObjectAddress(t *testing.T) {
	const heading = "Ведомость водопотребления\n 1   2   3   4   5   6   7   8   9   10  11  12  13  14  15  16  17  18  19  20  21  22  23  24      25      26\n"
	row := func(street, house, service, qty, amount string) string {
		return fmt.Sprintf("  9000000001\n%-100s%-8s%s\n          %s, д.\n          %s\n",
			"          г. Городок, ул     "+service+"     СРЕДНЕЕ   115   115   1,605", qty, amount, street, house)
	}
	first := row("Учебная", "152 /15, 74", "ХВС ЮЛ", "2,193", "103.92")
	cold := row("Примерная", "52, 28", "ХВС ЮЛ", "0,731", "37.71")
	sewer := row("Примерная", "52, 28", "ВО ХВС", "0,731", "20.13")
	summary := "Сводные данные\nВодоотведение   2,976   87,43\n"
	statement := heading + first + sewer + cold + summary
	impact := "Расчет платы за негативное воздействие\nОбъем сточных вод   Сумма (без НДС)   Сумма (в т.ч. НДС)\n" +
		"  1   Кировский, ул. Учебная, д. 152, пом. 74   0.5   2,39   24.08   28,81   6,34   35,15\n" +
		"  2   Октябрьский, ул. Примерная, д. 52, пом. 28   0.5   0,73   24.08   7,02   1,54   10,72\n"
	text := strings.Join([]string{impact, statement, impact, statement}, "\f")
	for _, address := range []string{"г. Городок, ул. Примерная, д. 52, пом. 28", "Октябрьский, ул. Примерная, д. 52, пом. 28", "Городок, Примерная 52", "ул.Примерная, д.52", "Примерная 52, 28"} {
		v, ok := recognizeWater(text, address)
		if !ok || v["cold"] != (Value{"0.731", "37.71"}) || v["sewer"] != (Value{"0.731", "20.13"}) || v["impact"] != (Value{"0.73", "10.72"}) {
			t.Errorf("%s: %+v", address, v)
		}
	}
	for _, address := range []string{"", "улица Примерная", "Примерная 4", "Примерная 52а", "Примерная 52, пом. 1", "Москва, Примерная 52", "Жуковский, ул. Примерная, 52", "123456, Москва, ул. Примерная, 52"} {
		if v, ok := recognizeWater(text, address); !ok || len(v) > 0 {
			t.Errorf("%s: unexpected %+v", address, v)
		}
	}
	ambiguous := heading + cold + row("Примерная", "52, 19", "ХВС ЮЛ", "1", "10")
	if v, _ := recognizeWater(ambiguous, "Примерная 52"); len(v) != 0 {
		t.Errorf("two premises in same house: %+v", v)
	}
	if v, _ := recognizeWater(ambiguous, "Примерная 52, пом. 19"); v["cold"] != (Value{"1", "10"}) {
		t.Errorf("specific premises: %+v", v)
	}
	for _, data := range []string{heading + cold + cold, heading + row("Примерная", "52, 28", "ХВС ЮЛ", "", "37.71"), heading + row("Примерная", "52, 28", "ХВС ЮЛ", "0,731", "")} {
		if v, _ := recognizeWater(data, "Примерная 52"); len(v) != 0 {
			t.Errorf("duplicate row or missing cell: %+v", v)
		}
	}
}
