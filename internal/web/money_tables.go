package web

import (
	"strconv"
	"time"

	"indextro/internal/model"
)

// scopeLabel — подпись набора счетов для таблицы начислений.
func scopeLabel(scope string) string {
	switch scope {
	case "water":
		return "Вода и водоотведение"
	case "energy":
		return "Электроэнергия"
	}
	return "все счета"
}

// buildMoneyRange подготавливает таблицу начислений за период: строка на
// каждый месяц, суммы — по счетам, выбранным фильтром.
func (s *Server) buildMoneyRange(obj model.Object, from, to model.Period,
	today model.Period, scope string) (moneyYearData, error) {

	invoices, err := s.Store.BillingJournal(obj.ID, from, to)
	if err != nil {
		return moneyYearData{}, err
	}
	type sums struct{ advance, invoice, advancePaid, invoicePaid int64 }
	stored := make(map[string]sums, len(invoices))
	for _, invoice := range invoices {
		var m sums
		for _, line := range invoice.ScopedLines(scope) {
			amount := invoice.AmountsFor(line)
			if line.ID == "power_advance" {
				m.advance += amount.Charged
				m.advancePaid += amount.Received
			} else {
				m.invoice += amount.Charged
				m.invoicePaid += amount.Received
			}
		}
		stored[invoice.Month] = m
	}

	data := moneyYearData{
		Object:      obj,
		Year:        to.Year,
		YearLabel:   strconv.Itoa(to.Year) + " год",
		AccountLbl:  scopeLabel(scope),
		From:        from,
		To:          to,
		FromLabel:   from.Label(),
		ToLabel:     to.Label(),
		RangeLabel:  rangeText(from, to),
		SingleMonth: from == to,
		MonthLabel:  from.MonthName(),
	}

	for p := from; !p.After(to); p = p.Next() {
		m := stored[p.String()]
		row := moneyTableRowView{
			Period: p.String(), PeriodRaw: p, Label: p.MonthName(), IsCurrent: p == today,
			Advance: billingCell(p, "advance_sum", m.advance, m.advancePaid),
			Invoice: billingCell(p, "invoice_sum", m.invoice, m.invoicePaid),
			Total:   float64(m.advance+m.invoice) / 100,
		}
		row.TotalText = moneyOrDash(row.Total)
		row.HasAny = row.Advance.HasSum || row.Invoice.HasSum || m.advancePaid+m.invoicePaid > 0
		data.Rows = append(data.Rows, row)
		data.HasAny = data.HasAny || row.HasAny
	}
	data.Totals = moneyTotalAggregate(moneyDocTotals(data.Rows))
	return data, nil
}

// moneyTotalAggregate собирает итог таблицы из выставленного и оплаченного.
func moneyTotalAggregate(advTotal, invTotal, advPaid, invPaid float64) moneyTableTotalView {
	advTotal = model.Round2(advTotal)
	invTotal = model.Round2(invTotal)
	advPaid = model.Round2(advPaid)
	invPaid = model.Round2(invPaid)
	paid := model.Round2(advPaid + invPaid)
	total := model.Round2(advTotal + invTotal)
	due := model.Round2(total - paid)

	adv := moneyCellFrom(model.Period{}, "advance_sum", advTotal, advTotal > 0 && advPaid >= advTotal)
	inv := moneyCellFrom(model.Period{}, "invoice_sum", invTotal, invTotal > 0 && invPaid >= invTotal)
	return moneyTableTotalView{
		Advance:   adv,
		Invoice:   inv,
		Total:     total,
		TotalText: moneyOrDash(total),
		Paid:      paid,
		PaidText:  model.FormatMoney(paid),
		Due:       due,
		DueText:   model.FormatMoney(due),
		HasAny:    adv.HasSum || inv.HasSum,
	}
}

// ---------------------------------------------------------------- таблица «Итоги»

// journalTableData — таблица «Итоги» в том же рисунке, что у начислений:
// месяц слева, значения по ресурсам, справа кнопка документа.
type journalTableData struct {
	Cols          []journalCol
	Rows          []journalTableRow
	Foot          []string
	ShowFoot      bool
	Months        int
	MonthsText    string
	StatementHref string
}

// journalCol — колонка «Итогов»: ресурс и что в ней — показание или расход.
type journalCol struct {
	Title  string
	IsLast bool // последняя колонка ресурса: после неё разделитель
}

// journalTableRow — строка «Итогов»: подпись и значения по колонкам.
type journalTableRow struct {
	Label   string
	Href    string
	Current bool
	Empty   bool
	Cells   []string
}

// buildJournalTable раскладывает журнал показаний по той же сетке, что
// таблица начислений: месяц, по ресурсу «показание» и «расход», итог.
func buildJournalTable(rows []journalRowView, resources []model.Resource,
	totals []journalCellView, monthsCount int, rangeLabel, statementHref string, dupOn bool) journalTableData {

	td := journalTableData{
		Months:        monthsCount,
		MonthsText:    model.PluralRu(monthsCount, "месяц", "месяца", "месяцев"),
		StatementHref: statementHref,
	}
	// Дубли показываем отдельной колонкой только там, где они есть.
	dupCol := make([]bool, len(resources))
	if dupOn {
		for i := range resources {
			for _, row := range rows {
				if i < len(row.Cells) && row.Cells[i].HasDup {
					dupCol[i] = true
					break
				}
			}
		}
	}
	for i, r := range resources {
		td.Cols = append(td.Cols, journalCol{Title: r.Short() + " · показание"})
		td.Cols = append(td.Cols, journalCol{Title: r.Short() + " · расход"})
		if dupCol[i] {
			td.Cols = append(td.Cols, journalCol{Title: r.Short() + " · дубль"})
		}
		td.Cols[len(td.Cols)-1].IsLast = true
	}
	for _, row := range rows {
		jt := journalTableRow{Label: row.Label, Href: row.Href, Current: row.IsCurrent, Empty: !row.HasAny}
		for i, c := range row.Cells {
			jt.Cells = append(jt.Cells, pickValue(c.Reading), pickValue(c.Consumption))
			if i < len(dupCol) && dupCol[i] {
				jt.Cells = append(jt.Cells, pickValue(c.DupReading))
			}
		}
		td.Rows = append(td.Rows, jt)
	}
	if len(totals) > 0 {
		td.ShowFoot = true
		td.Foot = append(td.Foot, "Итого")
		for i, c := range totals {
			td.Foot = append(td.Foot, "—")
			if c.Consumption != "" {
				td.Foot = append(td.Foot, c.Consumption+" "+c.Unit)
			} else {
				td.Foot = append(td.Foot, "—")
			}
			if i < len(dupCol) && dupCol[i] {
				td.Foot = append(td.Foot, "—")
			}
		}
	}
	_ = rangeLabel
	return td
}

func pickValue(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// journalTotal — плашка сводки над таблицей «Итоги».
type journalTotal struct {
	Label string
	Value string
	Unit  string
}

var _ = time.Now
