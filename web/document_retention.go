package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"zakupki-parser/database"
)

type purgeResult struct {
	Message       string `json:"message,omitempty"`
	Deleted       int    `json:"deleted"`
	Failed        int    `json:"failed"`
	OlderThanDays int    `json:"older_than_days"`
}

func (s *Server) documentRetention(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	if r.Method == http.MethodPut {
		var v database.DocumentRetention
		if json.NewDecoder(r.Body).Decode(&v) != nil || v.OlderThanDays < 1 || v.OlderThanDays > 2147483647 {
			writeJSON(w, 400, map[string]string{"error": "Укажите положительное целое число дней (не больше 2147483647)"})
			return
		}
		if err := s.store.SaveDocumentRetention(r.Context(), v); err != nil {
			writeJSON(w, 500, map[string]string{"error": "Не удалось сохранить настройку"})
			return
		}
	}
	v, err := s.store.DocumentRetention(r.Context())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось прочитать настройку"})
		return
	}
	writeJSON(w, 200, v)
}

func (s *Server) purgeDocuments(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	var req struct {
		OlderThanDays int `json:"older_than_days"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.OlderThanDays < 1 || req.OlderThanDays > 2147483647 {
		writeJSON(w, 400, map[string]string{"error": "Укажите положительное целое число дней (не больше 2147483647)"})
		return
	}
	var result purgeResult
	err := s.store.WithDocumentLock(r.Context(), "document-purge", func(ctx context.Context) error {
		var err error
		result, err = s.purgeOldDocuments(ctx, req.OlderThanDays)
		return err
	})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось завершить очистку документов"})
		return
	}
	result.Message = fmt.Sprintf("Удалено документов: %d", result.Deleted)
	writeJSON(w, 200, result)
}

func (s *Server) scheduleDocumentRetention() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		err := s.store.WithDocumentLock(s.root, "document-purge", func(ctx context.Context) error {
			v, err := s.store.DocumentRetention(ctx)
			if err != nil {
				return err
			}
			if v.DeleteArchived {
				result, err := s.purgeDocumentFiles(ctx, 0, true)
				if result.Deleted > 0 || result.Failed > 0 || err != nil {
					s.log.Info("очистка документов архивных закупок", "deleted", result.Deleted, "failed", result.Failed, "error", err)
				}
				if err != nil {
					return err
				}
			}
			if !v.Enabled || v.NextRunAt == nil || v.NextRunAt.After(time.Now()) {
				return err
			}
			result, err := s.purgeOldDocuments(ctx, v.OlderThanDays)
			s.log.Info("автоматическая очистка документов", "deleted", result.Deleted, "failed", result.Failed, "older_than_days", v.OlderThanDays, "error", err)
			if err != nil {
				return err
			}
			return s.store.FinishDocumentRetention(ctx, v)
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			s.log.Error("автоудаление документов", "error", err)
		}
		select {
		case <-s.root.Done():
			return
		case <-ticker.C:
		}
	}
}
