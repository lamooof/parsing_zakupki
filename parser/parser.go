package parser

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/PuerkitoBio/goquery"
	"zakupki-parser/config"
	"zakupki-parser/database"
	"zakupki-parser/source"
	"zakupki-parser/storage"
)

type Stats struct {
	ProxyUnavailable    bool    `json:"proxy_unavailable,omitempty"`
	Success             int     `json:"success"`
	Failed              int     `json:"failed"`
	Total               int     `json:"total"`
	Duplicates          int     `json:"duplicates"`
	Inserted            int     `json:"inserted"`
	DocumentsFound      int     `json:"documents_found"`
	DocumentsDownloaded int     `json:"documents_downloaded"`
	DocumentsSkipped    int     `json:"documents_skipped"`
	DocumentsFailed     int     `json:"documents_failed"`
	StartTime           string  `json:"start_time"`
	EndTime             string  `json:"end_time"`
	DurationSec         float64 `json:"duration_sec"`
}
type Scraper struct {
	cfg     config.Config
	store   *database.Store
	log     *slog.Logger
	http    *http.Client
	observe func(database.Tender, int64)
	s3      *storage.S3
}

func New(cfg config.Config, store *database.Store, logger *slog.Logger) *Scraper {
	if logger == nil {
		logger = slog.Default()
	}
	client, _ := newHTTPClient("", 60*time.Second, cfg.Parser.IgnoreCertificateErrors)
	s3, err := storage.New(cfg.Storage)
	if err != nil {
		logger.Error("не удалось настроить S3", "error", err)
	}
	return &Scraper{cfg: cfg, store: store, log: logger, http: client, s3: s3}
}

// WithObserver reports every tender successfully resolved to a database row.
// It is used by saved monitors to track first discovery per profile.
func (s *Scraper) WithObserver(fn func(database.Tender, int64)) *Scraper {
	s.observe = fn
	return s
}

func BuildPageURL(page int, cfg config.Config) string {
	v := url.Values{}
	v.Set("searchString", cfg.Search.SearchString)
	v.Set("morphology", cfg.Search.Morphology)
	v.Set("search-filter", cfg.Search.SearchFilter)
	v.Set("sortBy", cfg.Search.SortBy)
	v.Set("sortDirection", cfg.Search.SortDirection)
	v.Set("recordsPerPage", cfg.Search.RecordsPerPage)
	v.Set("fz44", cfg.Search.FZ44)
	v.Set("fz223", cfg.Search.FZ223)
	for key, value := range map[string]string{"af": cfg.Search.AF, "ca": cfg.Search.CA, "pc": cfg.Search.PC, "pa": cfg.Search.PA} {
		if value != "" {
			v.Set(key, value)
		}
	}
	if cfg.Search.PublishDateFrom != "" {
		v.Set("publishDateFrom", cfg.Search.PublishDateFrom)
	}
	if cfg.Search.PublishDateTo != "" {
		v.Set("publishDateTo", cfg.Search.PublishDateTo)
	}
	v.Set("currencyIdGeneral", cfg.Search.CurrencyIDGeneral)
	v.Set("showLotsInfoHidden", cfg.Search.ShowLotsInfoHidden)
	v.Set("pageNumber", fmt.Sprint(page))
	return cfg.Search.BaseURL + "?" + v.Encode()
}

func firstText(s *goquery.Selection, selector string) string {
	for _, q := range strings.Split(selector, ",") {
		if v := strings.TrimSpace(s.Find(strings.TrimSpace(q)).First().Text()); v != "" {
			return v
		}
	}
	return ""
}
func normalizePurchaseNumber(value string) string {
	return strings.Join(strings.Fields(strings.TrimPrefix(strings.TrimSpace(value), "№")), "")
}

func extractURL(s *goquery.Selection, purchaseNumber string, cfg config.Selectors) string {
	base, err := url.Parse(cfg.URLPrefix)
	if err != nil || base.Hostname() == "" {
		return ""
	}
	wanted := normalizePurchaseNumber(purchaseNumber)
	if wanted == "" {
		return ""
	}

	type candidate struct {
		url   string
		score int
	}
	best := candidate{}
	seen := map[string]bool{}
	consider := func(a *goquery.Selection, primary bool) {
		href, ok := a.Attr(cfg.LinkAttribute)
		if !ok || seen[href] {
			return
		}
		seen[href] = true
		u, parseErr := url.Parse(strings.TrimSpace(href))
		if parseErr != nil {
			return
		}
		u = base.ResolveReference(u)
		if !strings.EqualFold(u.Hostname(), base.Hostname()) || normalizePurchaseNumber(u.Query().Get("regNumber")) != wanted {
			return
		}
		path := strings.ToLower(u.Path)
		for _, blocked := range []string{"listmodal", "signview", "/documents", "/contract"} {
			if strings.Contains(path, blocked) {
				return
			}
		}
		score := 1
		if primary {
			score += 100
		}
		switch {
		case strings.Contains(path, "/view/common-info.html"):
			score += 50
		case strings.Contains(path, "/printform/view.html"):
			score += 30
		case strings.Contains(path, "/view"):
			score += 10
		}
		if score > best.score {
			best = candidate{url: u.String(), score: score}
		}
	}

	s.Find(cfg.PurchaseNumber + " a").Each(func(_ int, a *goquery.Selection) { consider(a, true) })
	s.Find(cfg.Link).Each(func(_ int, a *goquery.Selection) { consider(a, false) })
	return best.url
}

func ParseCardHTML(cardHTML string, page int, selectors config.Selectors) (database.Tender, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(cardHTML))
	if err != nil {
		return database.Tender{}, err
	}
	root := doc.Selection
	priceString := firstText(root, selectors.Price)
	price := 0.0
	if priceString != "" {
		if p, e := database.NormalizePrice(priceString); e == nil {
			price = p
		}
	}
	purchaseNumber := firstText(root, selectors.PurchaseNumber)
	u := extractURL(root, purchaseNumber, selectors)
	procedureID := ""
	if parsed, e := url.Parse(u); e == nil {
		procedureID = parsed.Query().Get("regNumber")
	}
	t := database.Tender{PurchaseNumber: purchaseNumber, Title: firstText(root, selectors.Title), Customer: firstText(root, selectors.Customer), Price: price, PriceString: priceString, PublishDate: firstText(root, selectors.PublishDate), Status: firstText(root, selectors.Status), URL: u, ProcedureID: procedureID, NMCK: price, PageNumber: page, CreatedAt: time.Now().UTC().Format("2006-01-02T15:04:05")}
	t.IKZ = planIKZ.FindString(planField(root, "идентификационный код закупки", "икз"))
	snapshot := source.ParseHTML(cardHTML)
	t.PublishDate = snapshot.Published
	t.Status = snapshot.Status
	t.EndDate = snapshot.Deadline
	t.UpdateDate = snapshot.Updated
	t.Timezone = snapshot.Timezone
	t.ObjectDescription = snapshot.Description
	t.Customer = firstNonempty(snapshot.Customer, t.Customer)

	if t.Status == "" {
		t.Status = "unknown"
	}
	raw, _ := json.Marshal(map[string]any{"purchase_number": t.PurchaseNumber, "title": t.Title, "customer": t.Customer, "price": priceString, "publish_date": t.PublishDate, "status": t.Status, "url": t.URL})
	t.RawData = string(raw)
	return t, nil
}

func (s *Scraper) parsePage(ctx context.Context, page int) ([]database.Tender, error) {
	target := BuildPageURL(page, s.cfg)
	s.log.Info("страница поиска", "page", page, "url", target)
	markup, _, err := s.pageHTML(ctx, target)
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		return nil, err
	}
	var cards []string
	doc.Find(s.cfg.Selectors.RegistryEntry).Each(func(_ int, card *goquery.Selection) {
		html, _ := goquery.OuterHtml(card)
		cards = append(cards, html)
	})
	if len(cards) == 0 && !confirmedEmptySearch(doc) {
		return nil, fmt.Errorf("ЕИС не вернула карточки и не подтвердила отсутствие результатов")
	}
	out := make([]database.Tender, 0, len(cards))
	for _, h := range cards {
		t, e := ParseCardHTML(h, page, s.cfg.Selectors)
		if e != nil {
			s.log.Warn("не удалось разобрать карточку", "error", e)
			continue
		}
		if t.PurchaseNumber != "" {
			out = append(out, t)
		}
	}
	return out, nil
}

func firstNonempty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
func sanitizeFilename(v string) string {
	v = strings.Map(func(r rune) rune {
		if r < 32 {
			return -1
		}
		if strings.ContainsRune(`<>:"/\|？*`, r) {
			return '_'
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) || strings.ContainsRune("._-()[]", r) {
			return r
		}
		return '_'
	}, v)
	v = strings.TrimSpace(v)
	if len([]rune(v)) > 190 {
		v = string([]rune(v)[:190])
	}
	return v
}
func randomDelay(min, max time.Duration) time.Duration {
	if max <= min {
		return min
	}
	return min + time.Duration(rand.Int64N(int64(max-min)))
}

func (s *Scraper) Run(ctx context.Context) (stats Stats) {
	started := time.Now()
	stats.StartTime = started.Format("2006-01-02T15:04:05")
	defer func() {
		end := time.Now()
		stats.EndTime = end.Format("2006-01-02T15:04:05")
		stats.DurationSec = end.Sub(started).Seconds()
	}()
	if err := s.store.Init(ctx); err != nil {
		s.log.Error("не удалось инициализировать БД", "error", err)
		stats.Failed++
		return
	}
	var proxies []string
	if s.cfg.Parser.ProxyEnabled {
		proxies = (proxyPool{cfg: s.cfg.Parser, log: s.log}).working(ctx)
	}
	if s.cfg.Parser.ProxyEnabled && len(proxies) == 0 {
		s.log.Warn("нет рабочих прокси для поиска закупок в ЕИС")
		stats.ProxyUnavailable = true
		stats.Failed++
		return
	}
	revolver := newHTTPRevolver(ctx, s, proxies, !s.cfg.Parser.ProxyEnabled)
	defer revolver.close()
	attemptLimit := s.cfg.Parser.MaxRetries
	if len(revolver.routes) > attemptLimit {
		attemptLimit = len(revolver.routes)
	}
	for page := s.cfg.Parser.StartPage; page <= s.cfg.Parser.MaxPages; page++ {
		if ctx.Err() != nil {
			break
		}
		var tenders []database.Tender
		var err error
		for attempt := 1; attempt <= attemptLimit; attempt++ {
			if revolver.ctx == nil {
				err = revolver.start()
			}
			if err == nil {
				tenders, err = s.parsePage(revolver.ctx, page)
			}
			if err == nil {
				break
			}
			s.log.Warn("ошибка страницы", "page", page, "attempt", attempt, "route", revolver.label(), "error", err)
			if attempt < attemptLimit {
				select {
				case <-ctx.Done():
					return
				case <-time.After(s.cfg.Parser.RetryDelay):
				}
				revolver.advance()
			}
		}
		if err != nil {
			stats.Failed++
			continue
		}
		stats.Success++
		s.log.Info("страница получена", "page", page, "tenders", len(tenders))
		if len(tenders) == 0 {
			break
		}
		for i := range tenders {
			stats.Total++
			t := &tenders[i]
			t.PurchaseNumber = normalizePurchaseNumber(t.PurchaseNumber)
			exists, e := s.store.Exists(ctx, t.PurchaseNumber)
			if e != nil {
				s.log.Error("ошибка проверки дубликата", "error", e)
				stats.Failed++
				continue
			}
			var stored database.Tender
			if exists {
				stored, e = s.store.ByPurchaseNumber(ctx, t.PurchaseNumber)
				if e != nil {
					s.log.Error("ошибка чтения тендера", "purchase_number", t.PurchaseNumber, "error", e)
					stats.Failed++
					continue
				}
			}
			if s.cfg.Parser.ParseFullPages && t.URL != "" {
				if e := s.parseFull(revolver.ctx, t); e != nil {
					s.log.Warn("не удалось разобрать полную страницу", "purchase_number", t.PurchaseNumber, "error", e)
				}
				if d := randomDelay(s.cfg.Parser.FullPageDelayMin, s.cfg.Parser.FullPageDelayMax); d > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(d):
					}
				}
			}
			if t.URL != "" {
				docResult, docErr := s.maybeDownloadTenderDocuments(revolver.ctx, *t, stored.Documents)
				t.Documents = docResult.Documents
				stats.DocumentsFound += docResult.Found
				stats.DocumentsDownloaded += docResult.Downloaded
				stats.DocumentsSkipped += docResult.Skipped
				stats.DocumentsFailed += docResult.Failed
				if docErr != nil {
					s.log.Warn("не все документы обработаны", "purchase_number", t.PurchaseNumber, "error", docErr)
				}
			}
			if exists {
				if err := s.store.ObserveSource(ctx, *t); err != nil {
					s.log.Error("обновление данных ЕИС", "error", err)
					stats.Failed++
					continue
				}
				promoted, promoteErr := s.store.PromoteCanonicalURL(ctx, t.PurchaseNumber, t.URL)
				if promoteErr != nil {
					s.log.Error("ошибка обновления ссылки", "purchase_number", t.PurchaseNumber, "error", promoteErr)
					stats.Failed++
					continue
				}

				stats.Duplicates++
				if s.observe != nil {
					if stored, lookupErr := s.store.ByPurchaseNumber(ctx, t.PurchaseNumber); lookupErr == nil {
						stored.PageNumber = t.PageNumber
						s.observe(stored, stored.ID)
					}
				}
				if promoted {
					s.log.Info("ссылка обновлена до канонической", "purchase_number", t.PurchaseNumber, "url", t.URL)
				} else {
					s.log.Info("дубликат", "purchase_number", t.PurchaseNumber)
				}
				continue
			}
			id, insertErr := s.store.Insert(ctx, *t)
			if insertErr != nil {
				s.log.Error("ошибка сохранения", "purchase_number", t.PurchaseNumber, "error", insertErr)
				stats.Failed++
				continue
			}
			stats.Inserted++
			if s.observe != nil {
				s.observe(*t, id)
			}
			s.log.Info("тендер добавлен", "purchase_number", t.PurchaseNumber, "price", t.Price)
		}
		if page < s.cfg.Parser.MaxPages {
			select {
			case <-ctx.Done():
				return
			case <-time.After(randomDelay(s.cfg.Parser.DelayBetweenPagesMin, s.cfg.Parser.DelayBetweenPagesMax)):
			}
		}
	}
	return
}

func TenderFolder(base, purchaseNumber string) string {
	return filepath.Join(base, sanitizeFilename(normalizePurchaseNumber(purchaseNumber)))
}
