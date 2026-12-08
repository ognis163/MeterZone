package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"

	"indextro/internal/store"
)

func (s *Server) confirmReset(w http.ResponseWriter, r *http.Request) bool {
	if r.PostFormValue("confirmation") == "RESET" {
		return true
	}
	s.fail(w, http.StatusBadRequest, "Требуется подтверждение", "Для удаления введите слово RESET заглавными буквами.")
	return false
}

func (s *Server) handleResetDatabase(w http.ResponseWriter, r *http.Request) {
	if !s.confirmReset(w, r) {
		return
	}
	if err := s.Store.ResetDatabase(); err != nil {
		log.Printf("Сброс базы: %v", err)
		s.fail(w, http.StatusInternalServerError, "Ошибка", "Не удалось очистить базу данных.")
		return
	}
	s.redirect(w, r, "/?ok=database-reset")
}

func (s *Server) handleResetObjectReadings(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r, "id")
	if !ok {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Некорректный адрес объекта.")
		return
	}
	if !s.confirmReset(w, r) {
		return
	}
	err := s.Store.DeleteObjectReadings(id)
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, http.StatusNotFound, "Объект не найден", "Возможно, он был удалён.")
		return
	}
	if err != nil {
		log.Printf("Удаление показаний объекта %d: %v", id, err)
		s.fail(w, http.StatusInternalServerError, "Ошибка", "Не удалось удалить показания объекта.")
		return
	}
	s.redirect(w, r, fmt.Sprintf("/objects/%d/edit?ok=readings-reset", id))
}
