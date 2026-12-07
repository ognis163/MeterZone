package web

import (
	"encoding/json"
	"errors"
	"indextro/internal/store"
	"net/http"
	"strconv"
	"strings"

	"indextro/internal/model"
	"indextro/internal/report"
)

// writeJSON отвечает JSON-статусом для автосохранения.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// entryContext разбирает id объекта и месяц, общие для автосохранения.
func (s *Server) entryContext(w http.ResponseWriter, r *http.Request) (model.Object, model.Period, bool) {
	id, ok := parseID(r, "id")
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "некорректный объект"})
		return model.Object{}, model.Period{}, false
	}
	obj, err := s.Store.Object(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "объект не найден"})
		return model.Object{}, model.Period{}, false
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "не удалось прочитать данные"})
		return model.Object{}, model.Period{}, false
	}
	period, err := model.ParsePeriod(r.URL.Query().Get("m"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Укажите корректный месяц."})
		return model.Object{}, model.Period{}, false
	}
	return obj, period, true
}

// handleAutoSave сохраняет одно поле показания сразу после изменения.
// POST /o/{id}/save  form: meter, value (пусто = удалить показание)
func (s *Server) handleAutoSave(w http.ResponseWriter, r *http.Request) {
	obj, period, ok := s.entryContext(w, r)
	if !ok {
		return
	}
	meterID := parseFormInt(r.PostFormValue("meter"))
	if meterID == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "прибор не указан"})
		return
	}
	meters, err := s.Store.Meters(obj.ID, false)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "не удалось прочитать приборы"})
		return
	}
	var meter *model.Meter
	for i := range meters {
		if meters[i].ID == meterID {
			meter = &meters[i]
			break
		}
	}
	if meter == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "прибор не найден"})
		return
	}

	raw := strings.TrimSpace(r.PostFormValue("value"))
	expected := r.PostFormValue("revision")
	input := store.ReadingInput{MeterID: meter.ID, Delete: raw == "", Expected: &expected}
	if raw != "" {
		v, err := model.ParseValue(raw)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		input.Value = v
	}
	revision, err := s.Store.ApplyReadings([]store.ReadingInput{input}, period.String())
	if err != nil {
		status := 500
		if errors.Is(err, store.ErrStaleReading) {
			status = 409
		}
		if errors.Is(err, store.ErrReadingRange) {
			status = 400
		}
		msg := "Не удалось сохранить показания."
		if status != 500 {
			msg = err.Error()
		}
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	response := map[string]any{"ok": true, "diff": nil, "revision": revision}
	if input.Delete {
		response["revision"] = ""
	} else {
		readings, err := s.Store.ReadingsForObject(obj.ID)
		if err == nil {
			od := report.ObjectData{Readings: readings}
			if d, ok := od.OwnDiff(*meter, period); ok {
				response["diff"] = d
			}
		}
	}
	writeJSON(w, 200, response)
}

// helper-функции для обработчиков
func parseFormInt(v string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return 0
	}
	return n
}
