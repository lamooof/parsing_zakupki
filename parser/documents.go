package parser

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"zakupki-parser/database"
)

type documentLink struct {
	Name   string
	URL    string
	Source string
}

type documentResult struct {
	Documents  []database.Document
	Found      int
	Downloaded int
	Skipped    int
	Failed     int
}

func canonicalDocumentURL(value string) string {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || !strings.EqualFold(u.Hostname(), "zakupki.gov.ru") {
		return ""
	}
	path := strings.ToLower(u.EscapedPath())
	if !strings.Contains(path, "/filestore/public/") || !strings.Contains(path, "/download/") {
		return ""
	}
	u.Fragment = ""
	return u.String()
}

func documentURLKey(value string) string {
	if canonical := canonicalDocumentURL(value); canonical != "" {
		return canonical
	}
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return strings.TrimSpace(value)
	}
	u.Fragment = ""
	return u.String()
}

func belongsToTender(u *url.URL, purchaseNumber string) bool {
	if u == nil || !strings.EqualFold(u.Hostname(), "zakupki.gov.ru") {
		return false
	}
	wanted := normalizePurchaseNumber(purchaseNumber)
	for _, key := range []string{"regNumber", "purchaseNoticeNumber"} {
		if normalizePurchaseNumber(u.Query().Get(key)) == wanted {
			return true
		}
	}
	return false
}

func extractTenderTabs(pageHTML, pageURL, purchaseNumber string) []documentLink {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	base, parseErr := url.Parse(pageURL)
	if err != nil || parseErr != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []documentLink
	doc.Find(".tabsNav__item").Each(func(_ int, item *goquery.Selection) {
		a := item
		if !item.Is("a") {
			a = item.Find("a[href]").First()
		}
		href, ok := a.Attr("href")
		if !ok {
			return
		}
		u, err := url.Parse(strings.TrimSpace(href))
		if err != nil {
			return
		}
		u = base.ResolveReference(u)
		u.Fragment = ""
		if !belongsToTender(u, purchaseNumber) || seen[u.String()] {
			return
		}
		seen[u.String()] = true
		out = append(out, documentLink{Name: strings.TrimSpace(item.Text()), URL: u.String()})
	})
	return out
}

func extractFileLinks(pageHTML, pageURL, source string) []documentLink {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	base, parseErr := url.Parse(pageURL)
	if err != nil || parseErr != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []documentLink
	doc.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
		href, _ := a.Attr("href")
		u, err := url.Parse(strings.TrimSpace(href))
		if err != nil {
			return
		}
		u = base.ResolveReference(u)
		canonical := canonicalDocumentURL(u.String())
		if canonical == "" || seen[canonical] {
			return
		}
		seen[canonical] = true
		name, _ := a.Attr("data-tooltip")
		if strings.TrimSpace(name) == "" {
			name, _ = a.Attr("title")
		}
		if strings.TrimSpace(name) == "" {
			name = a.Text()
		}
		// Tooltips can contain small HTML fragments. Parsing them through
		// goquery gives a clean filename fallback without retaining markup.
		if tooltip, tooltipErr := goquery.NewDocumentFromReader(strings.NewReader(name)); tooltipErr == nil {
			name = tooltip.Text()
		}
		out = append(out, documentLink{Name: strings.TrimSpace(name), URL: canonical, Source: source})
	})
	return out
}

func (s *Scraper) discoverDocumentLinks(ctx context.Context, tender database.Tender) ([]documentLink, error) {
	html, location, err := s.pageHTML(ctx, tender.URL)
	if err != nil {
		return nil, fmt.Errorf("open tender page: %w", err)
	}
	if _, err := tenderPage(html, tender.PurchaseNumber); err != nil {
		return nil, err
	}
	if err := s.saveSourceDetails(ctx, tender.PurchaseNumber, html); err != nil {
		return nil, err
	}
	pages := []documentLink{{Name: "Карточка закупки", URL: location}}
	pages = append(pages, extractTenderTabs(html, location, tender.PurchaseNumber)...)
	pageSeen := map[string]bool{}
	fileSeen := map[string]bool{}
	var links []documentLink
	var pageErrors []error
	for _, page := range pages {
		if page.URL == "" || pageSeen[page.URL] {
			continue
		}
		pageSeen[page.URL] = true
		pageHTML, actualURL := html, location
		if page.URL != location {
			pageHTML, actualURL, err = s.pageHTML(ctx, page.URL)
			if err != nil {
				pageErrors = append(pageErrors, fmt.Errorf("%s: %w", page.Name, err))
				continue
			}
		}
		if _, err := tenderPage(pageHTML, tender.PurchaseNumber); err != nil {
			pageErrors = append(pageErrors, fmt.Errorf("%s: %w", page.Name, err))
			continue
		}
		for _, link := range extractFileLinks(pageHTML, actualURL, page.Name) {
			if !fileSeen[link.URL] {
				fileSeen[link.URL] = true
				links = append(links, link)
			}
		}
	}
	sort.SliceStable(links, func(i, j int) bool { return links[i].URL < links[j].URL })
	if len(links) == 0 {
		pageErrors = append(pageErrors, errors.New("ЕИС не предоставила ссылки на файлы; требуется повторная проверка"))
	}
	return links, errors.Join(pageErrors...)
}

func documentIdentity(rawURL string) string {
	u, _ := url.Parse(rawURL)
	if uid := sanitizeFilename(u.Query().Get("uid")); uid != "" {
		return uid
	}
	h := sha256.Sum256([]byte(rawURL))
	return hex.EncodeToString(h[:6])
}

func responseFilename(resp *http.Response, fallback string) string {
	if disposition := resp.Header.Get("Content-Disposition"); disposition != "" {
		if _, params, err := mime.ParseMediaType(disposition); err == nil {
			if name := sanitizeFilename(filepath.Base(params["filename"])); name != "" && name != "." {
				return name
			}
		}
	}
	name := sanitizeFilename(filepath.Base(strings.TrimSpace(fallback)))
	if name == "" || name == "." {
		name = "document"
	}
	if filepath.Ext(name) == "" {
		contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if extensions, _ := mime.ExtensionsByType(contentType); len(extensions) > 0 {
			name += extensions[0]
		} else {
			name += ".bin"
		}
	}
	return name
}

func (s *Scraper) existingDownload(doc database.Document) (int64, bool) {
	if doc.Status != "downloaded" {
		return 0, false
	}
	if doc.ObjectKey != "" && s.s3.Enabled() {
		return doc.Size, true
	}
	if doc.Path == "" {
		return 0, false
	}
	info, err := os.Stat(doc.Path)
	return func() (int64, bool) {
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
			return 0, false
		}
		return info.Size(), true
	}()
}

type progressReader struct {
	io.Reader
	idle *time.Timer
}

func (r progressReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	if n > 0 {
		r.idle.Reset(30 * time.Second)
	}
	return n, err
}

func (s *Scraper) downloadDocument(ctx context.Context, purchaseNumber string, link documentLink) (doc database.Document, err error) {
	doc = database.Document{Name: link.Name, URL: link.URL, Source: link.Source, Status: "failed"}
	downloadCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(downloadCtx, http.MethodGet, link.URL, nil)
	if err != nil {
		return doc, err
	}
	req.Header.Set("User-Agent", userAgent)
	if err = waitForFile(ctx); err != nil {
		return doc, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return doc, err
	}
	defer resp.Body.Close()
	recordFileResponse(resp)
	if resp.StatusCode == http.StatusTooManyRequests {
		return doc, errRateLimited
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return doc, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	contentType := resp.Header.Get("Content-Type")
	if mediaType, _, _ := mime.ParseMediaType(contentType); strings.EqualFold(mediaType, "text/html") {
		return doc, errors.New("сервер вернул HTML вместо файла")
	}
	name := responseFilename(resp, link.Name)
	folder := TenderFolder(s.cfg.Parser.DocumentsBaseDir, purchaseNumber)
	if err = os.MkdirAll(folder, 0o755); err != nil {
		return doc, err
	}
	base := documentIdentity(link.URL) + "_" + name
	if len(base) > 255 {
		// Keep the display name separate from the filesystem byte limit.
		ext := filepath.Ext(name)
		if len(ext) > 32 {
			ext = ""
		}
		base = fmt.Sprintf("%x%s", sha256.Sum256([]byte(link.URL)), ext)
	}
	path := filepath.Join(folder, base)
	temp, err := os.CreateTemp(folder, ".download-*.part")
	if err != nil {
		return doc, err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	hash := sha256.New()
	// Allow large attachments to stream while bounding a stalled response.
	idle := time.AfterFunc(30*time.Second, cancel)
	size, copyErr := io.Copy(io.MultiWriter(temp, hash), progressReader{resp.Body, idle})
	idle.Stop()
	closeErr := temp.Close()
	if copyErr != nil {
		return doc, copyErr
	}
	if closeErr != nil {
		return doc, closeErr
	}
	if size <= 0 {
		return doc, errors.New("получен пустой файл")
	}
	if err = os.Rename(tempPath, path); err != nil {
		return doc, err
	}
	doc.Name = name
	doc.Path = path
	doc.Size = size
	doc.ContentType = contentType
	if contentType == "application/download" || contentType == "application/octet-stream" || contentType == "" {
		if known := DocumentContentType(name); known != "" {
			doc.ContentType = known
		}
	}
	doc.SHA256 = hex.EncodeToString(hash.Sum(nil))
	doc.DownloadedAt = time.Now().UTC().Format(time.RFC3339)
	doc.Status = "downloaded"
	doc.Error = ""
	if offloadErr := OffloadDocument(ctx, s.s3, purchaseNumber, &doc); offloadErr != nil {
		s.log.Warn("документ сохранён локально, но не перенесён в S3", "path", path, "error", offloadErr)
	}
	return doc, nil
}

func (s *Scraper) downloadTenderDocuments(ctx context.Context, tender database.Tender, existing []database.Document) (documentResult, error) {
	var result documentResult
	run := func(ctx context.Context) error {
		saved := false
		if s.store != nil {
			current, err := s.store.ByPurchaseNumber(ctx, tender.PurchaseNumber)
			if err == nil {
				existing = current.Documents
				saved = true
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		var links []documentLink
		var discoveryErr error
		if s.cfg.EIS.Token != "" {
			docs := tender.Documents
			if s.store != nil {
				latest, err := s.store.EISDocuments(ctx, tender.PurchaseNumber)
				if err == nil {
					docs = latest
				} else if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			for _, doc := range docs {
				if raw := canonicalDocumentURL(doc.URL); strings.HasPrefix(raw, "https://") {
					links = append(links, documentLink{Name: doc.Name, URL: raw, Source: doc.Source})
				}
			}
		} else {
			links, discoveryErr = s.discoverDocumentLinks(ctx, tender)
		}
		var downloadErr error
		result, downloadErr = s.downloadDiscoveredDocuments(ctx, tender.PurchaseNumber, links, existing)
		if discoveryErr != nil && len(links) == 0 {
			result.Failed++
		}
		var saveErr error
		if saved {
			saveErr = s.store.UpdateDocuments(ctx, tender.PurchaseNumber, result.Documents)
		}
		return errors.Join(discoveryErr, downloadErr, saveErr)
	}
	var err error
	if s.store == nil {
		err = run(ctx)
	} else {
		err = s.store.WithDocumentLock(ctx, tender.PurchaseNumber, run)
	}
	return result, err
}

func (s *Scraper) maybeDownloadTenderDocuments(ctx context.Context, tender database.Tender, existing []database.Document) (documentResult, error) {
	if !s.cfg.Parser.DownloadDocuments {
		return documentResult{Documents: append([]database.Document(nil), existing...)}, nil
	}
	return s.downloadTenderDocuments(ctx, tender, existing)
}

func (s *Scraper) downloadDiscoveredDocuments(ctx context.Context, purchaseNumber string, links []documentLink, existing []database.Document) (documentResult, error) {
	result := documentResult{Documents: append([]database.Document(nil), existing...)}
	result.Found = len(links)
	index := make(map[string]int, len(result.Documents))
	for i := range result.Documents {
		if key := documentURLKey(result.Documents[i].URL); key != "" {
			index[key] = i
		}
	}
	var downloadErrors []error
	for _, link := range links {
		if ctx.Err() != nil {
			return result, errors.Join(ctx.Err(), errors.Join(downloadErrors...))
		}
		key := documentURLKey(link.URL)
		if i, ok := index[key]; ok {
			if result.Documents[i].Status == "deleted" || result.Documents[i].Status == "delete_failed" {
				result.Skipped++
				continue
			}
			if size, valid := s.existingDownload(result.Documents[i]); valid {
				result.Documents[i].Size = size
				if err := OffloadDocument(ctx, s.s3, purchaseNumber, &result.Documents[i]); err != nil {
					s.log.Warn("документ не перенесён в S3", "path", result.Documents[i].Path, "error", err)
				}
				if result.Documents[i].Source == "" {
					result.Documents[i].Source = link.Source
				}
				result.Skipped++
				continue
			}
		}
		doc, err := s.downloadDocument(ctx, purchaseNumber, link)
		if err != nil {
			doc.Error = err.Error()
			result.Failed++
			downloadErrors = append(downloadErrors, fmt.Errorf("%s: %w", link.URL, err))
		} else {
			result.Downloaded++
		}
		if i, ok := index[key]; ok {
			if err == nil {
				removeStoredCopies(ctx, s.s3, result.Documents[i], doc)
			}
			result.Documents[i] = doc
		} else {
			index[key] = len(result.Documents)
			result.Documents = append(result.Documents, doc)
		}
		if errors.Is(err, errRateLimited) {
			break
		}
		// Publish finished files under the existing per-tender lock. A timeout
		// on a later link must not lose the keys already uploaded to S3.
		if err == nil && s.store != nil && s.cfg.EIS.Token != "" {
			if saveErr := s.store.UpdateDocuments(ctx, purchaseNumber, result.Documents); saveErr != nil {
				return result, errors.Join(saveErr, errors.Join(downloadErrors...))
			}
		}
	}
	return result, errors.Join(downloadErrors...)
}

func DocumentContentType(name string) string {
	return map[string]string{".pdf": "application/pdf", ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", ".doc": "application/msword", ".xls": "application/vnd.ms-excel", ".zip": "application/zip", ".rar": "application/vnd.rar", ".txt": "text/plain; charset=utf-8", ".xml": "application/xml", ".rtf": "application/rtf"}[strings.ToLower(filepath.Ext(name))]
}
