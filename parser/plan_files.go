package parser

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"zakupki-parser/database"
)

const planFileLimit = 24 << 20

var unsupportedPlanFile = errors.New("формат приложения плана не поддерживается")

func (p *planSearch) searchPlanFiles(ctx context.Context, inn string, q PlanQuery) error {
	since := q.Since
	if inn != "" {
		since = time.Time{}
	}
	return p.walkResults(ctx, "223", inn, false, q.Depth, since, func(entry *goquery.Selection, base string) error {
		links := planLinks(entry, base, func(u *url.URL) bool { return isPlanCard(u, "223") })
		if len(links) == 0 {
			return errors.New("в выдаче ЕИС отсутствует ссылка на план 223-ФЗ")
		}
		card, err := p.getPlan(ctx, planCard{
			key: planKey(links[0], "223"), law: "223", url: links[0].String(),
			updated: planChanged(entry), customer: planCustomer(entry, base),
		})
		if err != nil {
			return err
		}
		if inn != "" && card.customer.INN != inn {
			if card.customer.INN == "" {
				return fmt.Errorf("не определён ИНН заказчика плана %s", card.key)
			}
			return nil
		}
		files, err := p.planFiles(ctx, card)
		var problems []error
		if err != nil {
			problems = append(problems, err)
		}
		for _, file := range files {
			p.stats.DocumentsFound++
			revision := ""
			// A date alone cannot distinguish two updates on the same day.
			if card.version != "" {
				revision = "plan-v1|" + card.version + "|" + card.updated
			}
			var items []database.PlanPosition
			if revision != "" && p.store != nil {
				items, err = p.store.CachedPlanFile(ctx, file.URL, revision)
				if err != nil {
					problems = append(problems, err)
					continue
				}
			}
			if items == nil {
				var cached bool
				items, cached, err = p.readPlanFile(ctx, card, file, revision == "")
				if err != nil {
					p.stats.DocumentsFailed++
					if !errors.Is(err, unsupportedPlanFile) {
						problems = append(problems, fmt.Errorf("приложение %s плана %s: %w", file.Name, card.key, err))
					} else {
						p.log.Warn("приложение плана не разобрано", "plan", card.key, "file", file.Name, "error", err)
					}
					continue
				}
				if cached {
					p.stats.DocumentsSkipped++
				} else {
					p.stats.DocumentsDownloaded++
				}
				if revision != "" && p.store != nil {
					if err = p.store.CachePlanFile(ctx, file.URL, revision, items); err != nil {
						problems = append(problems, err)
					}
				}
			} else {
				p.stats.DocumentsSkipped++
			}
			for _, item := range items {
				mergePlanCustomer(&item, card.customer)
				item.Updated = card.updated
				if inn != "" {
					p.add(item, inn, q.Source)
					continue
				}
				for _, term := range q.Terms {
					if matchFilePhrase(item.Title, term) {
						p.add(item, term, q.Source)
					}
				}
			}
		}
		return errors.Join(problems...)
	})
}

func planDocumentTabs(doc *goquery.Document, location, key string) []*url.URL {
	return planLinks(doc.Selection, location, func(u *url.URL) bool {
		return u.String() != location && isPlanCard(u, "223") && planKey(u, "223") == key &&
			strings.Contains(strings.ToLower(u.Path), "document")
	})
}

func (p *planSearch) planFiles(ctx context.Context, card planCard) ([]documentLink, error) {
	files := append([]documentLink(nil), card.files...)
	var problems []error
	for _, tab := range card.tabs {
		d, actual, html, e := p.html(ctx, tab.String(), validPlanCard)
		if e != nil {
			problems = append(problems, e)
			continue
		}
		files = append(files, p.planFileLinks(d, actual, html)...)
	}
	seen := map[string]bool{}
	out := files[:0]
	for _, file := range files {
		if !seen[file.URL] {
			out = append(out, file)
			seen[file.URL] = true
		}
	}
	return out, errors.Join(problems...)
}

func (p *planSearch) planFileLinks(doc *goquery.Document, location, markup string) []documentLink {
	var files []documentLink
	for _, file := range extractFileLinks(markup, location, "План закупки") {
		if u, e := url.Parse(file.URL); e == nil && u.Scheme == "https" {
			files = append(files, file)
		}
	}
	// Some registry pages publish a spreadsheet directly rather than as a filestore link.
	for _, u := range planLinks(doc.Selection, location, func(u *url.URL) bool {
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".xls", ".xlsx", ".csv":
			return true
		}
		return false
	}) {
		files = append(files, documentLink{URL: u.String(), Name: path.Base(u.Path)})
	}
	return files
}

func (p *planSearch) readPlanFile(ctx context.Context, card planCard, file documentLink, byContent bool) ([]database.PlanPosition, bool, error) {
	var body []byte
	var name string
	err := p.withRoute(ctx, func(call context.Context) error {
		req, err := http.NewRequestWithContext(call, http.MethodGet, file.URL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", userAgent)
		client := *p.http
		client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			if len(via) >= 5 || next.URL.Host != via[0].URL.Host || next.URL.Scheme != via[0].URL.Scheme {
				return errors.New("неожиданное перенаправление приложения ЕИС")
			}
			return nil
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
			return fmt.Errorf("ЕИС не вернула файл (HTTP %d)", resp.StatusCode)
		}
		body, err = io.ReadAll(io.LimitReader(resp.Body, planFileLimit+1))
		name = responseFilename(resp, file.Name)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	if len(body) > planFileLimit {
		return nil, false, errors.New("приложение превышает допустимый размер")
	}
	var revision string
	if byContent && p.store != nil {
		hash := sha256.Sum256(body)
		revision = fmt.Sprintf("plan-v1|%x", hash[:])
		items, err := p.store.CachedPlanFile(ctx, file.URL, revision)
		if err != nil || items != nil {
			return items, items != nil, err
		}
	}
	rows, err := planWorkbook(name, body)
	if err != nil {
		return nil, false, err
	}
	out := []database.PlanPosition{}
	for _, sheet := range rows {
		out = append(out, positionsFromTable(sheet, card, file.URL)...)
	}
	if len(out) == 0 {
		return nil, false, errors.New("в таблице приложения не распознаны позиции закупок")
	}
	if revision != "" {
		if err := p.store.CachePlanFile(ctx, file.URL, revision, out); err != nil {
			return nil, false, err
		}
	}
	return out, false, nil
}
