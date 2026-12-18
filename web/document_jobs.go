package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"zakupki-parser/database"
	"zakupki-parser/parser"
)

func (s *Server) prepareTenderDocuments(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный ID закупки"})
		return
	}
	if _, err = s.store.ByID(r.Context(), id); err != nil {
		writeJSON(w, 404, map[string]string{"error": "Закупка не найдена"})
		return
	}
	if err = s.store.QueueTenderDocuments(r.Context(), id); err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось поставить документы в очередь"})
		return
	}
	writeJSON(w, 202, map[string]any{"tender_id": id, "status": "queued"})
}
func (s *Server) runDocumentQueue() {
	if err := s.store.RecoverDocumentJobs(s.root); err != nil {
		s.log.Error("восстановление очереди документов", "error", err)
		return
	}
	// ClaimDocumentJob uses SKIP LOCKED. Slow files only occupy one worker.
	for range 4 {
		go s.documentWorker()
	}
	for s.root.Err() == nil {
		if err := s.store.QueueMonitoredDocuments(s.root); err != nil {
			s.log.Error("очередь документов", "error", err)
		}
		select {
		case <-s.root.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

func (s *Server) documentWorker() {
	for s.root.Err() == nil {
		if wait := parser.DocumentPause(); wait > 0 {
			select {
			case <-s.root.Done():
				return
			case <-time.After(wait):
				continue
			}
		}
		id, err := s.store.ClaimDocumentJob(s.root)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				s.log.Error("получение задания документов", "error", err)
			}
			select {
			case <-s.root.Done():
				return
			case <-time.After(10 * time.Second):
			}
			continue
		}
		s.fetchDocumentJob(id)
	}
}
func (s *Server) fetchDocumentJob(id int64) {
	t, err := s.store.ByID(s.root, id)
	if err != nil {
		s.log.Error("чтение задания документов", "error", err)
		_ = s.store.FinishDocumentJob(s.root, id, "failed", 0, 0, 1, "Не удалось прочитать закупку", false)
		return
	}
	if err = s.store.WithDocumentLock(s.root, t.PurchaseNumber, func(ctx context.Context) error {
		s.fetchLockedDocumentJob(ctx, id)
		return nil
	}); err != nil {
		s.log.Error("блокировка документов", "error", err)
		_ = s.store.FinishDocumentJob(s.root, id, "failed", 0, 0, 1, "Не удалось заблокировать документы", false)
	}
}

func (s *Server) fetchLockedDocumentJob(root context.Context, id int64) {
	if err := s.tokenError(); err != nil {
		_ = s.store.FinishDocumentJob(s.root, id, "failed", 0, 0, 1, err.Error(), false)
		return
	}
	t, err := s.store.ByID(root, id)
	if err != nil {
		_ = s.store.FinishDocumentJob(s.root, id, "failed", 0, 0, 1, "Не удалось прочитать закупку", false)
		return
	}
	ctx, cancel := context.WithTimeout(root, 8*time.Minute)
	defer cancel()
	cfg := s.cfg
	cfg.Parser.PageLoadTimeout = 40 * time.Second
	cfg.Parser.DownloadDocuments = true
	docs, fetchErr := parser.New(cfg, s.store, s.log).FetchDocuments(ctx, t)
	coverage := database.Coverage(docs)
	downloaded, failed := coverage.Available, coverage.Missing
	status, message := "completed", ""
	if fetchErr != nil {
		status = "failed"
		message = fetchErr.Error()
		if downloaded > 0 {
			status = "partial"
		}
	} else if failed > 0 {
		status, message = "failed", "Не все документы удалось получить"
		if downloaded > 0 {
			status = "partial"
		}
	} else if downloaded == 0 {
		status = "empty"
	}

	if err = s.store.FinishDocumentJob(s.root, id, status, coverage.Total, downloaded, failed, message, parser.RetryableDownload(fetchErr)); err != nil {
		s.log.Error("сохранение задания документов", "error", err)
	}
	s.log.Info("документы закупки обработаны", "tender_id", id, "status", status, "downloaded", downloaded, "failed", failed)
}

func (s *Server) prepareAllDocuments(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	if err := s.store.QueueAllDocuments(r.Context()); err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось поставить документы в очередь"})
		return
	}
	writeJSON(w, 202, map[string]string{"status": "queued"})
}
