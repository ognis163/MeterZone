package billing

import (
	"fmt"
	"strings"
	"testing"
)

func TestWaterByObjectAddress(t *testing.T) {
	const heading = "Ведомость водопотребления\n 1   2   3   4   5   6   7   8   9   10  11  12  13  14  15  16  17  18  19  20  21  22  23  24      25      26\n"
	row := func(street, house, service, qty, amount string) string {
		return fmt.Sprintf("  6300684763\n%-100s%-8s%s\n          %s, д.\n          %s\n",
			"          г. Самара, ул     "+service+"     СРЕДНЕЕ   115   115   1,605", qty, amount, street, house)
	}
	first := row("Победы", "142 /15, 74", "ХВС ЮЛ", "2,393", "123.61")
	cold := row("Гагарина", "42, 18", "ХВС ЮЛ", "0,583", "30.11")
	sewer := row("Гагарина", "42, 18", "ВО ХВС", "0,583", "17.13")
	summary := "Сводные данные\nВодоотведение   2,976   87,43\n"
	statement := heading + first + sewer + cold + summary
	impact := "Расчет платы за негативное воздействие\nОбъем сточных вод   Сумма (без НДС)   Сумма (в т.ч. НДС)\n" +
		"  1   Кировский, ул. Победы, д. 142, пом. 74   0.5   2,39   24.08   28,81   6,34   35,15\n" +
		"  2   Октябрьский, ул. Гагарина, д. 42, пом. 18   0.5   0,58   24.08   7,02   1,54   8,56\n"
	text := strings.Join([]string{impact, statement, impact, statement}, "\f")
	for _, address := range []string{"г. Самара, ул. Гагарина, д. 42, пом. 18", "Октябрьский, ул. Гагарина, д. 42, пом. 18", "Самара, Гагарина 42", "ул.Гагарина, д.42", "Гагарина 42, 18"} {
		v, ok := recognizeWater(text, address)
		if !ok || v["cold"] != (Value{"0.583", "30.11"}) || v["sewer"] != (Value{"0.583", "17.13"}) || v["impact"] != (Value{"0.58", "8.56"}) {
			t.Errorf("%s: %+v", address, v)
		}
	}
	for _, address := range []string{"", "улица Гагарина", "Гагарина 4", "Гагарина 42а", "Гагарина 42, пом. 1", "Москва, Гагарина 42", "Жуковский, ул. Гагарина, 42", "123456, Москва, ул. Гагарина, 42"} {
		if v, ok := recognizeWater(text, address); !ok || len(v) > 0 {
			t.Errorf("%s: unexpected %+v", address, v)
		}
	}
	ambiguous := heading + cold + row("Гагарина", "42, 19", "ХВС ЮЛ", "1", "10")
	if v, _ := recognizeWater(ambiguous, "Гагарина 42"); len(v) != 0 {
		t.Errorf("two premises in same house: %+v", v)
	}
	if v, _ := recognizeWater(ambiguous, "Гагарина 42, пом. 19"); v["cold"] != (Value{"1", "10"}) {
		t.Errorf("specific premises: %+v", v)
	}
	for _, data := range []string{heading + cold + cold, heading + row("Гагарина", "42, 18", "ХВС ЮЛ", "", "30.11"), heading + row("Гагарина", "42, 18", "ХВС ЮЛ", "0,583", "")} {
		if v, _ := recognizeWater(data, "Гагарина 42"); len(v) != 0 {
			t.Errorf("duplicate row or missing cell: %+v", v)
		}
	}
}
