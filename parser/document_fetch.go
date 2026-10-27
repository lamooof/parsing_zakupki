package parser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"zakupki-parser/database"
)

// FetchDocuments refreshes one saved tender independently of search pagination.
func (s *Scraper) FetchDocuments(ctx context.Context, t database.Tender) ([]database.Document, error) {
	u, err := url.Parse(t.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() != "zakupki.gov.ru" {
		return t.Documents, errors.New("некорректная ссылка на карточку ЕИС")
	}
	var proxies []string
	if s.cfg.Parser.ProxyEnabled {
		proxies = (proxyPool{cfg: s.cfg.Parser, log: s.log}).working(ctx)
	}
	revolver := newBrowserRevolver(ctx, s, proxies)
	defer revolver.close()
	result := t.Documents
	var lastErr error
	for attempt := 0; attempt < min(3, len(revolver.routes)); attempt++ {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if err = revolver.start(); err == nil {
			var fetched documentResult
			fetched, err = s.downloadTenderDocuments(revolver.ctx, t, result)
			result = fetched.Documents
			if err == nil {
				return result, nil
			}
			// Keep successful files and retry missing ones through a different route.
		}
		lastErr = err
		s.log.Warn("не удалось получить все документы", "purchase_number", t.PurchaseNumber, "route", revolver.label(), "error", err)
		revolver.advance()
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return result, fmt.Errorf("документы ЕИС: %w", lastErr)
}
