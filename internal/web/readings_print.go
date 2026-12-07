package web

import (
	"fmt"
	"net/http"

	"indextro/internal/model"
	"indextro/internal/report"
)

type printReading struct {
	Previous, Current, Usage string
}
type printReadingMonth struct {
	Label  string
	Values []printReading
}
type printReadingTable struct {
	Meters []model.Meter
	Rows   []printReadingMonth
	Totals []string
}
type readingsPrintData struct {
	Base
	Object              model.Object
	Title, Period, Back string
	Tables              []printReadingTable
}

func (s *Server) handleReadingsPrint(w http.ResponseWriter, r *http.Request) {
	obj, err := s.docObject(r)
	if err != nil {
		s.fail(w, 404, "Объект не найден", "Выберите объект.")
		return
	}
	today := model.PeriodNow(s.Loc)
	from := s.periodParam(r, "from", thisYear(today))
	to := s.periodParam(r, "to", endYear(today))
	if to.Before(from) || from.MonthDiff(to) > 120 {
		s.fail(w, 400, "Проверьте период", "Выберите период до 10 лет.")
		return
	}
	scope := scopeParam(r)
	if scope == "all" {
		scope = "water"
	}
	od, err := s.loadObjectData(obj.ID)
	if err != nil {
		s.fail(w, 500, "Ошибка", "Не удалось прочитать показания.")
		return
	}
	title := "Переданные показания воды"
	if scope == "energy" {
		title = "Переданные показания электроэнергии"
	}
	data := readingsPrintData{Base: s.base(title, "journal"), Object: obj, Title: title, Period: rangeText(from, to), Back: journalHref(obj.ID, from, to, scope, r.URL.Query().Get("dup") == "1")}
	var meters []model.Meter
	for _, m := range report.OrderedMeters(od.Meters) {
		if !report.Scoped(m.Resource, scope) || m.IsSub() && r.URL.Query().Get("dup") != "1" {
			continue
		}
		has := false
		for p := from; !p.After(to); p = p.Next() {
			if _, ok := od.Readings[m.ID][p.String()]; ok {
				has = true
				break
			}
		}
		if has {
			meters = append(meters, m)
		}
	}
	// Keep two meters together so the usual cold/hot pair shares each monthly row.
	for start := 0; start < len(meters); start += 2 {
		end := start + 2
		if end > len(meters) {
			end = len(meters)
		}
		table := printReadingTable{Meters: meters[start:end]}
		totals := make([]float64, len(table.Meters))
		for p := from; !p.After(to); p = p.Next() {
			row := printReadingMonth{Label: p.Label()}
			has := false
			for i, m := range table.Meters {
				v := printReading{Previous: "—", Current: "—", Usage: "—"}
				current, ok := od.Readings[m.ID][p.String()]
				if ok {
					has = true
					v.Current = model.FormatValue(current)
					prev, _, hasPrev := report.PrevReadingBase(m, od.Readings[m.ID], p)
					if hasPrev {
						v.Previous = model.FormatValue(prev)
					}
					if usage, ok := od.ConsumptionFor(m, p); ok {
						v.Usage = model.FormatValue(usage)
						totals[i] = model.Round3(totals[i] + usage)
					}
				}
				row.Values = append(row.Values, v)
			}
			if has {
				table.Rows = append(table.Rows, row)
			}
		}
		for _, v := range totals {
			table.Totals = append(table.Totals, model.FormatValue(v))
		}
		data.Tables = append(data.Tables, table)
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, 200, "readings_print", data)
}

func readingsPrintHref(id int64, from, to model.Period, scope string, dup bool) string {
	d := ""
	if dup {
		d = "&dup=1"
	}
	return fmt.Sprintf("/journal/print?object=%d&from=%s&to=%s&scope=%s%s", id, from, to, scope, d)
}
