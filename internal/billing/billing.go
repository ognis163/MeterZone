// Package billing prepares the tenant's monthly invoice and service acceptance act.
package billing

import (
	"fmt"
	"indextro/internal/model"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Service struct{ ID, Name, Unit, Upload string }

var Services = []Service{
	{"power", "Электроэнергия", "кВт·ч", "Загрузить счёт СамГЭС"},
	{"heat", "Отопление", "Гкал", "Загрузить счёт отопления"},
	{"hot", "Горячая вода", "м³", "Загрузить счёт горячей воды"},
	{"cold", "Холодная вода", "м³", "Загрузить счёт холодной воды"},
	{"impact", "Негативное воздействие", "м³", "Загрузить счёт за негативное воздействие"},
	{"sewer", "Водоотведение", "м³", "Загрузить счёт водоотведения"},
}

type Config struct {
	RecognitionRules                                      map[string]ExtractionRule
	Enabled                                               bool
	PowerWithAdvance                                      bool
	Seller, Bank, Buyer, Basis, Act, Email, Subject, Body string
	Services                                              []string
	Start                                                 int
}

func Default() Config {
	return Config{Start: 124, Services: []string{"power", "heat"},
		Act:     "Вышеперечисленные услуги выполнены полностью и в срок. Заказчик претензий по объему, качеству и срокам оказания услуг не имеет.",
		Subject: "Эл. Энергия {объект}, {месяц} {год} Счет №{номер}",
		Body:    "Добрый день!\n\nНаправляю счёт, акт и подтверждающие документы за {месяц} {год} по объекту {объект}. Сумма к оплате — {сумма}."}
}
func (c Config) Selected(id string) bool {
	for _, s := range c.Services {
		if s == id {
			return true
		}
	}
	return false
}
func (c Config) Rows() []Service {
	var out []Service
	for _, s := range Services {
		if c.Selected(s.ID) {
			out = append(out, s)
		}
	}
	return out
}

type Line struct {
	Service
	Quantity, Amount, Price string
	Period                  string `json:",omitempty"`
}

// AmountCents reads the formatted amount used in issued snapshots, including older ones.
func AmountCents(amount string) (int64, error) {
	n, ok := parse(strings.ReplaceAll(amount, " ", ""), 2)
	if !ok {
		return 0, fmt.Errorf("неверная сумма в строке счёта")
	}
	return int64(math.Round(n * 100)), nil
}

// CalculationRow identifies the source month for each component of the bill.
type CalculationRow struct {
	Service
	Period     string
	AmountOnly bool
}

func (c Config) CalculationRows(p model.Period) []CalculationRow {
	var rows []CalculationRow
	for _, svc := range c.Rows() {
		if svc.ID == "power" && c.PowerWithAdvance {
			rows = append(rows,
				CalculationRow{Service{"power_bill", "Электроэнергия", "усл.", "Загрузить счёт за электроэнергию"}, p.Prev().Accusative(), true},
				CalculationRow{Service{"power_advance", "Аванс за электроэнергию", "усл.", "Загрузить счёт на аванс"}, p.Accusative(), true})
		} else {
			rows = append(rows, CalculationRow{Service: svc})
		}
	}
	return rows
}

type MailTemplate struct{ Subject, Body string }

type Document struct {
	MailTemplate                                                         *MailTemplate `json:",omitempty"`
	Object, Month, Period, Date, Number, Seller, Bank, Buyer, Basis, Act string
	Lines                                                                []Line
	Total, Words                                                         string
	Email, Subject, Body                                                 string
}
type Value struct{ Quantity, Amount string }

const MaxNumber = 999999999

func ParseNumber(raw string) (int, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 32)
	if err != nil || n == 0 || n > MaxNumber {
		return 0, fmt.Errorf("укажите номер счёта и акта от 1 до %d", MaxNumber)
	}
	return int(n), nil
}

func Money(c int64) string { return fmt.Sprintf("%s,%02d", model.FormatValue(float64(c/100)), c%100) }

var decimal = regexp.MustCompile(`^[0-9]{1,9}([.,][0-9]{1,6})?$`)

func parse(s string, precision int) (float64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	if !decimal.MatchString(s) {
		return 0, false
	}
	if i := strings.IndexByte(s, '.'); i >= 0 && len(s)-i-1 > precision {
		return 0, false
	}
	n, err := strconv.ParseFloat(s, 64)
	return n, err == nil
}
func NewDocument(c Config, object string, p model.Period, date string, n int, values map[string]Value, final bool) (Document, error) {
	dt, err := time.Parse("2006-01-02", date)
	if err != nil {
		return Document{}, fmt.Errorf("укажите дату документов")
	}
	d := Document{Object: object, Month: p.String(), Period: p.Accusative(), Date: model.FormatDateRu(dt), Number: fmt.Sprintf("%05d", n), Seller: c.Seller, Bank: c.Bank, Buyer: c.Buyer, Basis: c.Basis, Act: c.Act, Email: c.Email}
	if n == 0 {
		d.Number = ""
	}
	total := int64(0)
	for _, s := range c.CalculationRows(p) {
		v := values[s.ID]
		if strings.TrimSpace(v.Amount) == "" && (s.AmountOnly || strings.TrimSpace(v.Quantity) == "") {
			continue
		}
		if s.AmountOnly {
			v.Quantity = "1"
		}
		q, qok := parse(v.Quantity, 6)
		a, aok := parse(v.Amount, 2)
		if !qok || !aok || q == 0 && a > 0 {
			if final {
				return d, fmt.Errorf("%s: проверьте количество и начисление", s.Name)
			}
			continue
		}
		cents := int64(math.Round(a * 100))
		total += cents
		l := Line{Service: s.Service, Period: s.Period, Quantity: strings.ReplaceAll(strconv.FormatFloat(q, 'f', -1, 64), ".", ","), Amount: Money(cents), Price: "—"}
		if q > 0 {
			l.Price = Money(int64(math.Round(float64(cents) / q)))
		}
		d.Lines = append(d.Lines, l)
	}
	d.Total = "—"
	if len(d.Lines) > 0 {
		d.Total = Money(total) + " ₽"
		d.Words = words(total)
	} else if final {
		return d, fmt.Errorf("заполните хотя бы одну услугу за выбранный месяц")
	}
	d.PrepareMail(c, p)
	return d, nil
}

// PrepareMail freezes the template on first use (including pre-template snapshots).
func (d *Document) PrepareMail(c Config, p model.Period) {
	if d.MailTemplate == nil {
		d.MailTemplate = &MailTemplate{Subject: c.Subject, Body: c.Body}
	}
	expand := strings.NewReplacer("{объект}", d.Object, "{месяц}", strings.ToLower(p.MonthName()), "{год}", strconv.Itoa(p.Year), "{номер}", d.Number, "{сумма}", d.Total)
	d.Subject = expand.Replace(d.MailTemplate.Subject)
	d.Body = expand.Replace(d.MailTemplate.Body)
}
func words(c int64) string {
	units := strings.Fields("ноль один два три четыре пять шесть семь восемь девять")
	teens := strings.Fields("десять одиннадцать двенадцать тринадцать четырнадцать пятнадцать шестнадцать семнадцать восемнадцать девятнадцать")
	tens := strings.Split("  двадцать тридцать сорок пятьдесят шестьдесят семьдесят восемьдесят девяносто", " ")
	hundreds := strings.Split(" сто двести триста четыреста пятьсот шестьсот семьсот восемьсот девятьсот", " ")
	var parts []string
	group := func(n int, female bool) {
		if n >= 100 {
			parts = append(parts, hundreds[n/100])
		}
		t := n % 100
		if t >= 10 && t < 20 {
			parts = append(parts, teens[t-10])
			return
		}
		if t >= 20 {
			parts = append(parts, tens[t/10])
		}
		u := n % 10
		if u != 0 {
			w := units[u]
			if female && u == 1 {
				w = "одна"
			}
			if female && u == 2 {
				w = "две"
			}
			parts = append(parts, w)
		}
	}
	r := c / 100
	for _, m := range []struct {
		div            int64
		one, few, many string
	}{{1000000000, "миллиард", "миллиарда", "миллиардов"}, {1000000, "миллион", "миллиона", "миллионов"}, {1000, "тысяча", "тысячи", "тысяч"}} {
		n := int(r / m.div % 1000)
		if n > 0 {
			group(n, m.div == 1000)
			parts = append(parts, model.PluralRu(n, m.one, m.few, m.many))
		}
	}
	if r == 0 {
		parts = append(parts, "ноль")
	} else {
		group(int(r%1000), false)
	}
	parts = append(parts, model.PluralRu(int(r%100), "рубль", "рубля", "рублей"))
	k := int(c % 100)
	if k == 0 {
		parts = append(parts, "ноль")
	} else {
		group(k, true)
	}
	parts = append(parts, model.PluralRu(k, "копейка", "копейки", "копеек"))
	return strings.Join(parts, " ")
}

// Revise recalculates an issued snapshot while retaining its number and services.
func Revise(d Document, values map[string]Value, fallback Config) (Document, error) {
	total := int64(0)
	for i, l := range d.Lines {
		v := values[l.ID]
		v.Amount = strings.ReplaceAll(v.Amount, " ", "")
		v.Quantity = strings.ReplaceAll(v.Quantity, " ", "")
		q, qok := parse(v.Quantity, 6)
		a, aok := parse(v.Amount, 2)
		if !qok || !aok || (q == 0 && a > 0) {
			return d, fmt.Errorf("%s: проверьте количество и сумму", l.Name)
		}
		cents := int64(math.Round(a * 100))
		total += cents
		d.Lines[i].Quantity = strings.ReplaceAll(strconv.FormatFloat(q, 'f', -1, 64), ".", ",")
		d.Lines[i].Amount = Money(cents)
		d.Lines[i].Price = Money(0)
		if q > 0 {
			d.Lines[i].Price = Money(int64(math.Round(float64(cents) / q)))
		}
	}
	d.Total = Money(total) + " ₽"
	d.Words = words(total)
	p, err := model.ParsePeriod(d.Month)
	if err != nil {
		return d, err
	}
	d.PrepareMail(fallback, p)
	return d, nil
}
