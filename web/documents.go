package web

import (
	"context"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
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
	if doc.ObjectKey != "" && s.s3.Enabled() {
		reader, err = s.s3.Open(r.Context(), doc.ObjectKey)
	}
	if reader == nil && doc.Path != "" {
		reader, err = os.Open(doc.Path)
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

// syncDocuments periodically moves local copies to S3, including files left
// on disk by S3 outages and legacy duplicates.
func (s *Server) syncDocuments() {
	if !s.s3.Enabled() {
		return
	}
	for {
		s.offloadLocalDocuments(s.root)
		select {
		case <-s.root.Done():
			return
		case <-time.After(10 * time.Minute):
		}
	}
}

func (s *Server) offloadLocalDocuments(ctx context.Context) {
	if err := s.s3.Ensure(ctx); err != nil {
		s.log.Warn("S3 недоступен", "error", err)
		return
	}
	items, err := s.store.TendersWithLocalDocuments(ctx)
	if err != nil {
		s.log.Error("не удалось получить документы для S3", "error", err)
		return
	}
	for _, item := range items {
		err := s.store.WithDocumentLock(ctx, item.PurchaseNumber, func(ctx context.Context) error {
			tender, err := s.store.ByID(ctx, item.ID)
			if err != nil {
				return err
			}
			changed := false
			for i := range tender.Documents {
				doc := &tender.Documents[i]
				if doc.Status != "downloaded" || doc.Path == "" {
					continue
				}
				before := *doc
				if err := parser.OffloadDocument(ctx, s.s3, tender.PurchaseNumber, doc); err != nil {
					s.log.Warn("ошибка синхронизации S3", "path", doc.Path, "error", err)
				}
				changed = changed || *doc != before
			}
			if changed {
				return s.store.UpdateDocuments(ctx, tender.PurchaseNumber, tender.Documents)
			}
			return nil
		})
		if err != nil {
			s.log.Warn("ошибка синхронизации S3", "tender_id", item.ID, "error", err)
		}
	}
}
