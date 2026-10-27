package web

import (
	"net/http"
	"zakupki-parser/database"
)

func (s *Server) tenderDetails(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный ID"})
		return
	}
	t, err := s.store.ByID(r.Context(), id)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "Закупка не найдена"})
		return
	}
	items := []database.Tender{t}
	if err = s.store.AttachEligibility(r.Context(), items, 0); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err = s.store.AttachDocumentJobs(r.Context(), items); err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось прочитать состояние документов"})
		return
	}
	t = items[0]
	for i := range t.Documents {
		t.Documents[i].Path = ""
		t.Documents[i].ObjectKey = ""
	}
	writeJSON(w, 200, t)
}
func (s *Server) runDetails(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный ID"})
		return
	}
	run, err := s.store.RunByID(r.Context(), id)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "Задание не найдено"})
		return
	}
	writeJSON(w, 200, run)
}
