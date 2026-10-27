package web

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"zakupki-parser/parser"
)

func (s *Server) downloadDocument(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	index, indexErr := strconv.Atoi(r.PathValue("index"))
	if err != nil || indexErr != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный документ"})
		return
	}
	tender, err := s.store.ByID(r.Context(), id)
	if err != nil || index < 0 || index >= len(tender.Documents) {
		writeJSON(w, 404, map[string]string{"error": "Документ не найден"})
		return
	}
	doc := tender.Documents[index]
	var reader io.ReadCloser
	if doc.Path != "" {
		reader, err = os.Open(doc.Path)
	}
	if (err != nil || reader == nil) && doc.ObjectKey != "" && s.s3 != nil && s.s3.Enabled() {
		reader, err = s.s3.Open(r.Context(), doc.ObjectKey)
	}
	if err != nil || reader == nil {
		writeJSON(w, 404, map[string]string{"error": "Файл недоступен"})
		return
	}
	defer reader.Close()
	contentType := doc.ContentType
	if contentType == "" || contentType == "application/download" || contentType == "application/octet-stream" {
		contentType = parser.DocumentContentType(doc.Name)
		if contentType == "" {
			contentType = "application/octet-stream"
		}
	}
	if doc.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(doc.Size, 10))
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": doc.Name}))
	if _, err = io.Copy(w, reader); err != nil {
		s.log.Warn("скачивание документа прервано", "tender_id", id, "index", index, "error", err)
	}
}

func (s *Server) syncDocuments() {
	if s.s3 == nil || !s.s3.Enabled() {
		return
	}
	ctx := s.root
	var err error
	for attempt := 0; attempt < 10; attempt++ {
		if err = s.s3.Ensure(ctx); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
	if err != nil {
		s.log.Error("S3 недоступен", "error", err)
		return
	}
	items, err := s.store.TendersWithDocuments(ctx)
	if err != nil {
		s.log.Error("не удалось получить документы для S3", "error", err)
		return
	}
	for _, tender := range items {
		changed := false
		for i := range tender.Documents {
			doc := &tender.Documents[i]
			if doc.Status != "downloaded" || doc.ObjectKey != "" || doc.Path == "" {
				continue
			}
			if _, err = os.Stat(doc.Path); err != nil {
				continue
			}
			key := filepath.ToSlash(filepath.Join(tender.PurchaseNumber, filepath.Base(doc.Path)))
			if err = s.s3.Upload(ctx, doc.Path, key, doc.ContentType); err != nil {
				s.log.Warn("ошибка синхронизации S3", "path", doc.Path, "error", err)
				continue
			}
			doc.ObjectKey = key
			changed = true
		}
		if changed {
			_ = s.store.UpdateDocuments(ctx, tender.PurchaseNumber, tender.Documents)
		}
	}
}

func (s *Server) purgeDocuments(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	var req struct {
		OlderThanDays int `json:"older_than_days"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.OlderThanDays < 1 {
		req.OlderThanDays = 90
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -req.OlderThanDays)
	items, err := s.store.TendersWithDocuments(r.Context())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	deleted, failed := 0, 0
	for _, tender := range items {
		changed := false
		for i := range tender.Documents {
			doc := &tender.Documents[i]
			at, parseErr := time.Parse(time.RFC3339, doc.DownloadedAt)
			if doc.Status != "downloaded" || parseErr != nil || !at.Before(cutoff) {
				continue
			}
			var errors []string
			if doc.Path != "" {
				if err = os.Remove(doc.Path); err != nil && !os.IsNotExist(err) {
					errors = append(errors, "local: "+err.Error())
				}
			}
			if doc.ObjectKey != "" && s.s3 != nil {
				if err = s.s3.Remove(r.Context(), doc.ObjectKey); err != nil {
					errors = append(errors, "S3: "+err.Error())
				}
			}
			if len(errors) > 0 {
				doc.Error = strings.Join(errors, "; ")
				failed++
				changed = true
				continue
			}
			doc.Status = "deleted"
			doc.Path = ""
			doc.ObjectKey = ""
			doc.Error = ""
			deleted++
			changed = true
		}
		if changed {
			if err = s.store.UpdateDocuments(r.Context(), tender.PurchaseNumber, tender.Documents); err != nil {
				failed++
			}
		}
	}
	writeJSON(w, 200, map[string]any{"deleted": deleted, "failed": failed, "older_than_days": req.OlderThanDays, "message": fmt.Sprintf("Удалено документов: %d", deleted)})
}
