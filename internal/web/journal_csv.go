package web

import (
	"encoding/csv"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"indextro/internal/billing"
	"indextro/internal/model"
)

// Each month can have readings, an invoice, or both. Keep invoice totals
// separate from line amounts so spreadsheet sums don't count charges twice.
type journalCSVRecord struct {
	kind, resource, place, serial, previous, reading, usage, unit string
	number, date, total, status, sentAt, charge, received         string
}

func (s *Server) handleJournalCSV(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r, "id")
	if !ok {
		http.NotFound(w, r)
		return
	}
	obj, err := s.Store.Object(id)
	if err != nil {
		s.fail(w, 404, "Объект не найден", "Не удалось выбрать объект для выгрузки.")
		return
	}
	readings, err := s.Store.ReadingsForObjectExport(id)
	if err != nil {
		s.fail(w, 500, "Ошибка", "Не удалось выгрузить показания.")
		return
	}
	bills, err := s.Store.BillingJournal(id, model.Period{Year: 2000, Month: 1}, model.Period{Year: 2100, Month: 12})
	if err != nil {
		s.fail(w, 500, "Ошибка", "Не удалось выгрузить счета и акты.")
		return
	}
	byMonth := make(map[string][]journalCSVRecord)
	for _, e := range readings {
		resource := model.Resource(e.Resource)
		row := journalCSVRecord{kind: "Показания", resource: journalResourceName(resource),
			place: model.Meter{Label: e.Meter}.Title(), serial: e.Serial,
			reading: model.FormatValue(e.Value), unit: resource.Unit()}
		if e.IsSub {
			row.kind = "Показания дубля"
		}
		if e.Previous != nil {
			row.previous = model.FormatValue(*e.Previous)
			if e.Value >= *e.Previous {
				row.usage = model.FormatValue(model.Round3(e.Value - *e.Previous))
			}
		}
		byMonth[e.Period] = append(byMonth[e.Period], row)
	}
	for _, bill := range bills {
		rows := append(byMonth[bill.Month], journalCSVRecord{kind: "Счёт и акт", number: bill.Number,
			date: bill.Date, total: strings.TrimSuffix(bill.Total, " ₽"), status: bill.StatusLabel(), sentAt: bill.SentAt})
		for _, line := range bill.Lines {
			name := line.Name
			if line.Period != "" {
				name += " за " + line.Period
			}
			amount := bill.AmountsFor(line)
			rows = append(rows, journalCSVRecord{kind: "Начисление", resource: name, number: bill.Number,
				usage: line.Quantity, unit: line.Unit, charge: billing.Money(amount.Charged), received: billing.Money(amount.Received)})
		}
		byMonth[bill.Month] = rows
	}
	months := make([]string, 0, len(byMonth))
	for month := range byMonth {
		months = append(months, month)
	}
	sort.Strings(months)
	name := sanitizeFileName("Журнал — " + objectPlace(obj) + ".csv")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"meterzone-journal.csv\"; filename*=UTF-8''"+url.PathEscape(name))
	w.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	cw.Write([]string{"Объект", "Период", "Запись", "Ресурс / услуга", "Место установки", "Заводской номер", "Предыдущее", "Переданное", "Расход / количество", "Ед.", "Номер счёта", "Дата счёта", "Итого по счёту, ₽", "Статус счёта", "Дата отправки", "Начислено по услуге, ₽", "Оплачено по услуге, ₽"})
	for _, month := range months {
		for _, row := range byMonth[month] {
			cw.Write([]string{obj.Title(), month, row.kind, row.resource, row.place, row.serial, row.previous, row.reading, row.usage, row.unit,
				row.number, row.date, row.total, row.status, row.sentAt, row.charge, row.received})
		}
	}
	cw.Flush()
}
