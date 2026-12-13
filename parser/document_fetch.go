package parser

import (
	"context"
	"errors"
	"net/url"

	"zakupki-parser/database"
	"zakupki-parser/eis"
)

// FetchDocuments refreshes one saved tender independently of search pagination.
func (s *Scraper) FetchDocuments(ctx context.Context, t database.Tender) ([]database.Document, error) {
	u, err := url.Parse(t.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() != "zakupki.gov.ru" {
		return t.Documents, errors.New("некорректная ссылка на карточку ЕИС")
	}
	if err := s.cfg.EIS.TokenError(); err != nil {
		return t.Documents, err
	}
	s.http = eis.HTTPClient(s.cfg.EIS)
	defer s.http.CloseIdleConnections()
	result, err := s.downloadTenderDocuments(ctx, t, t.Documents)
	return result.Documents, err
}
