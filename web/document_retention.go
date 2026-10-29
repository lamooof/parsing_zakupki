package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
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

// Caller holds the purge lock; each tender also shares a lock with downloads.
func (s *Server) purgeOldDocuments(ctx context.Context, days int) (purgeResult, error) {
	result := purgeResult{OlderThanDays: days}
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	items, err := s.store.TendersWithDocuments(ctx)
	if err != nil {
		return result, err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		err = s.store.WithDocumentLock(ctx, item.PurchaseNumber, func(ctx context.Context) error {
			tender, err := s.store.ByID(ctx, item.ID)
			if err != nil {
				return err
			}
			// Persist the deletion intent before removing files, so a failed final
			// update cannot cause background downloads to resurrect them.
			eligible := make([]int, 0)
			for i, doc := range tender.Documents {
				at, parseErr := time.Parse(time.RFC3339, doc.DownloadedAt)
				if (doc.Status == "downloaded" || doc.Status == "delete_failed") && parseErr == nil && at.Before(cutoff) {
					eligible = append(eligible, i)
					tender.Documents[i].Status = "delete_failed"
				}
			}
			if len(eligible) == 0 {
				return nil
			}
			if err = s.store.UpdateDocuments(ctx, tender.PurchaseNumber, tender.Documents); err != nil {
				return err
			}
			deleted, failed := 0, 0
			for _, i := range eligible {
				doc := &tender.Documents[i]
				var problems []string
				if doc.Path != "" {
					if err = os.Remove(doc.Path); err != nil && !os.IsNotExist(err) {
						problems = append(problems, "local: "+err.Error())
					} else {
						doc.Path = ""
					}
				}
				if doc.ObjectKey != "" {
					if !s.s3.Enabled() {
						problems = append(problems, "S3 недоступен")
					} else if err = s.s3.Remove(ctx, doc.ObjectKey); err != nil {
						problems = append(problems, "S3: "+err.Error())
					} else {
						doc.ObjectKey = ""
					}
				}
				doc.Error = strings.Join(problems, "; ")
				if len(problems) > 0 {
					doc.Status = "delete_failed"
					failed++
				} else {
					doc.Status = "deleted"
					deleted++
				}
			}
			if err = s.store.UpdateDocuments(ctx, tender.PurchaseNumber, tender.Documents); err != nil {
				return err
			}
			result.Deleted += deleted
			result.Failed += failed
			return nil
		})
		if err != nil {
			result.Failed++
			s.log.Error("очистка документов закупки", "tender_id", item.ID, "error", err)
		}
	}
	return result, ctx.Err()
}

func (s *Server) scheduleDocumentRetention() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		err := s.store.WithDocumentLock(s.root, "document-purge", func(ctx context.Context) error {
			v, err := s.store.DocumentRetention(ctx)
			if err != nil || !v.Enabled || v.NextRunAt == nil || v.NextRunAt.After(time.Now()) {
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
