package parser

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

const pageLimit = 8 << 20
const userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/128 Safari/537.36"

func (s *Scraper) pageHTML(ctx context.Context, target string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.Parser.PageLoadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9")
	resp, err := s.http.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("ЕИС HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, pageLimit+1))
	if err != nil {
		return "", "", err
	}
	if len(body) > pageLimit {
		return "", "", fmt.Errorf("страница ЕИС превышает %d байт", pageLimit)
	}
	markup := string(body)
	if !strings.Contains(strings.ToLower(markup), "</html>") {
		return "", "", fmt.Errorf("ЕИС вернула неполную HTML-страницу")
	}
	return markup, resp.Request.URL.String(), nil
}

func confirmedEmptySearch(doc *goquery.Document) bool {
	text := strings.ToLower(doc.Find(".paginator .noRecords, .search-results .noRecords, .search-results .no-records").Text())
	for _, message := range []string{"поиск не дал результатов", "ничего не найдено", "записей не найдено", "не найдено результатов", "по вашему запросу не найдено"} {
		if strings.Contains(text, message) {
			return true
		}
	}
	// Beyond the last page EIS can return a count without a "no results" message.
	countText := strings.Split(doc.Find(".search-results__total").Text(), "запис")[0]
	total, countErr := strconv.Atoi(strings.Join(strings.Fields(countText), ""))
	pageValue, _ := doc.Find("input#pageNumber").Attr("value")
	sizeValue, _ := doc.Find("input[name=recordsPerPage]").Attr("value")
	page, pageErr := strconv.Atoi(pageValue)
	size, sizeErr := strconv.Atoi(strings.TrimPrefix(sizeValue, "_"))
	return countErr == nil && pageErr == nil && sizeErr == nil && total >= 0 && size > 0 &&
		page > 0 && (total == 0 || page-1 > (total-1)/size) &&
		doc.Find(".search-results__title, .search-registry-entrys-block").Length() >= 2
}

func tenderPage(markup, number string) (*goquery.Document, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		return nil, err
	}
	number = normalizePurchaseNumber(number)
	if number == "" || !strings.Contains(doc.Find(".cardMainInfo, .registry-entry__form").Text(), number) || doc.Find(".tabsNav__item").Length() == 0 {
		return nil, fmt.Errorf("ЕИС не вернула карточку закупки %s", number)
	}
	return doc, nil
}
