package parser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/PuerkitoBio/goquery"
	"zakupki-parser/database"
	"zakupki-parser/source"
)

type PlanQuery struct {
	Source string
	Terms  []string
	Depth  int
	Since  time.Time
}

type planSearch struct {
	*Scraper
	route     *httpRevolver
	base      string
	plans     map[string]planCard
	positions map[string]database.PlanPosition
	stats     Stats
}

func (s *Scraper) FindPlans(ctx context.Context, q PlanQuery) ([]database.PlanPosition, Stats, error) {
	base, err := url.Parse(s.cfg.Search.BaseURL)
	if err != nil || base.Host == "" {
		return nil, Stats{}, fmt.Errorf("некорректный адрес реестра ЕИС")
	}
	official := base.Hostname() == "zakupki.gov.ru" || strings.HasSuffix(base.Hostname(), ".zakupki.gov.ru")
	if official && !s.cfg.Parser.ProxyEnabled {
		return nil, Stats{Failed: 1}, errors.New("для мониторинга планов ЕИС включите ZAKUPKI_PROXY_ENABLED")
	}
	var proxies []string
	if s.cfg.Parser.ProxyEnabled {
		proxies = (proxyPool{cfg: s.cfg.Parser, log: s.log, plans: official}).working(ctx)
	}
	route := newHTTPRevolver(ctx, s, proxies, !official)
	if official {
		route.plans = true
		if len(route.routes) == 0 {
			return nil, Stats{Failed: 1}, errors.New("нет рабочих прокси для планов ЕИС")
		}
	}
	defer route.close()
	p := planSearch{s, route, base.Scheme + "://" + base.Host, map[string]planCard{}, map[string]database.PlanPosition{}, Stats{}}
	var problems []error
	for _, law := range []string{"44", "223"} {
		for _, term := range q.Terms {
			err = p.searchPositions(ctx, law, term, q)
			if err != nil {
				problems = append(problems, err)
			}
		}
	}
	if q.Source == database.PlanCustomers {
		for _, inn := range q.Terms {
			if err = p.searchPlanFiles(ctx, inn, q); err != nil {
				problems = append(problems, err)
			}
		}
	} else if err = p.searchPlanFiles(ctx, "", q); err != nil {
		problems = append(problems, err)
	}
	items := make([]database.PlanPosition, 0, len(p.positions))
	for _, item := range p.positions {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Law != b.Law {
			return a.Law < b.Law
		}
		if a.PlanKey != b.PlanKey {
			return a.PlanKey < b.PlanKey
		}
		return a.Key < b.Key
	})
	p.stats.Total = len(items)
	p.stats.Failed = len(problems)
	return items, p.stats, errors.Join(problems...)
}

func (p *planSearch) withRoute(ctx context.Context, fetch func(context.Context) error) error {
	var err error
	for attempt := 0; attempt < max(len(p.route.routes), p.cfg.Parser.MaxRetries); attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = nil
		if p.route.ctx == nil {
			err = p.route.start()
		}
		if err == nil {
			err = fetch(p.route.ctx)
		}
		if err == nil {
			return nil
		}
		p.route.advance()
		if attempt+1 < max(len(p.route.routes), p.cfg.Parser.MaxRetries) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(p.cfg.Parser.RetryDelay):
			}
		}
	}
	return err
}

func (p *planSearch) html(ctx context.Context, target string, valid func(*goquery.Document) bool) (*goquery.Document, string, string, error) {
	var doc *goquery.Document
	var location, markup string
	err := p.withRoute(ctx, func(call context.Context) error {
		var err error
		markup, location, err = p.pageHTML(call, target)
		if err != nil {
			return err
		}
		doc, err = goquery.NewDocumentFromReader(strings.NewReader(markup))
		if err == nil && !valid(doc) {
			err = fmt.Errorf("ЕИС не вернула ожидаемую страницу (%s)", strings.TrimSpace(doc.Find("title").Text()))
		}
		return err
	})
	return doc, location, markup, err
}

const planResult = ".search-registry-entry-block"

func (p *planSearch) walkResults(ctx context.Context, law, term string, positions bool, depth int, since time.Time, visit func(*goquery.Selection, string) error) error {
	var problems []error
	if !since.IsZero() {
		// Keep a full day of overlap because some EIS rows show only the date.
		since = since.In(time.FixedZone("MSK", 3*60*60)).AddDate(0, 0, -1)
		since = time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, time.UTC)
		depth = 100
	}
	for page := 1; page <= depth; page++ {
		values := url.Values{"searchType": {strconv.FormatBool(positions)}, "fz" + law: {"on"}, "searchString": {term}, "morphology": {"on"},
			"pageNumber": {strconv.Itoa(page)}, "recordsPerPage": {"_10"}, "sortBy": {"BY_MODIFY_DATE"}, "sortDirection": {"false"}}
		if positions {
			values.Set("structured", "true")
		}
		target := p.base + "/epz/orderplan/search/results.html?" + values.Encode()
		doc, location, _, err := p.html(ctx, target, func(d *goquery.Document) bool {
			return d.Find(planResult).Length() > 0 || confirmedEmptySearch(d)
		})
		if err != nil {
			problems = append(problems, fmt.Errorf("планы %s-ФЗ, запрос %q, страница %d: %w", law, term, page, err))
			break
		}
		p.stats.Success++
		entries := doc.Find(planResult)
		if entries.Length() == 0 {
			break
		}
		fresh := 0
		entries.Each(func(_ int, entry *goquery.Selection) {
			if !since.IsZero() {
				if updated := source.Date(planChanged(entry)); updated != nil && updated.Before(since) {
					return
				}
			}
			fresh++
			if err := visit(entry, location); err != nil {
				problems = append(problems, err)
			}
		})
		if fresh == 0 || entries.Length() < 10 {
			break
		}
		if !since.IsZero() && page == depth {
			problems = append(problems, errors.New("обход изменённых планов 223-ФЗ достиг 100 страниц до даты предыдущей проверки"))
		}
	}
	return errors.Join(problems...)
}

func (p *planSearch) searchPositions(ctx context.Context, law, term string, q PlanQuery) error {
	return p.walkResults(ctx, law, term, true, q.Depth, time.Time{}, func(entry *goquery.Selection, base string) error {
		item, err := parsePlanPosition(entry, base, law)
		if err != nil {
			return err
		}
		mergePlanCustomer(&item, planCustomer(entry, base))
		links := planLinks(entry, base, func(u *url.URL) bool { return isPlanCard(u, law) })
		var cardURL string
		if len(links) > 0 {
			cardURL = links[0].String()
			item.PlanKey = planKey(links[0], law)
		}
		doc, location, _, err := p.html(ctx, item.URL, validPlanCard)
		if err != nil {
			p.add(item, term, q.Source)
			return fmt.Errorf("позиция %s: %w", item.Key, err)
		}
		item.NoticeURL = firstNonempty(noticeLink(doc.Selection, location), item.NoticeURL)
		if law == "44" {
			item.IKZ = firstNonempty(planIKZ.FindString(planField(doc.Selection, "идентификационный код закупки", "икз")), item.IKZ)
		}
		item.Number = firstNonempty(item.Number, strings.TrimSpace(strings.TrimPrefix(planField(doc.Selection, "номер позиции", "номер закупки"), "№")))
		mergePlanCustomer(&item, planCustomer(doc.Selection, location))
		links = planLinks(doc.Selection, location, func(u *url.URL) bool { return isPlanCard(u, law) })
		if len(links) > 0 {
			item.PlanKey = planKey(links[0], law)
			cardURL = links[0].String()
		} else if law == "44" && cardURL == "" {
			cardURL = p.base + "/epz/orderplan/pg2020/planView/common-info.html?planNumber=" + url.QueryEscape(item.PlanKey)
		}
		if cardURL != "" {
			card, e := p.getPlan(ctx, planCard{key: item.PlanKey, law: law, url: cardURL})
			mergePlanCustomer(&item, card.customer)
			if e != nil {
				p.add(item, term, q.Source)
				return e
			}
		}
		if q.Source == database.PlanCustomers && item.INN == "" {
			return fmt.Errorf("не определён ИНН заказчика позиции %s", item.Key)
		}
		p.add(item, term, q.Source)
		return nil
	})
}

func validPlanCard(d *goquery.Document) bool {
	return d.Find(".cardMainInfo,.tabsNav__item,.section__info,.blockInfo").Length() > 0 &&
		!strings.Contains(strings.ToLower(d.Find("title").Text()), "проверяем")
}

func (p *planSearch) getPlan(ctx context.Context, card planCard) (planCard, error) {
	if cached, ok := p.plans[card.url]; ok {
		cached.updated = firstNonempty(card.updated, cached.updated)
		mergePlanCustomer(&cached.customer, card.customer)
		return cached, nil
	}
	doc, location, markup, err := p.html(ctx, card.url, validPlanCard)
	if err != nil {
		return card, fmt.Errorf("план %s: %w", card.key, err)
	}
	if card.law == "223" {
		card.files = p.planFileLinks(doc, location, markup)
		card.tabs = planDocumentTabs(doc, location, card.key)
	}
	card.updated = firstNonempty(card.updated, planField(doc.Selection, "дата изменения", "дата размещения текущей редакции"))
	card.version = planField(doc.Selection, "версия плана", "номер версии", "номер редакции")
	actual := planCustomer(doc.Selection, location)
	mergePlanCustomer(&actual, card.customer)
	card.customer = actual
	if actual.CustomerURL != "" && (actual.INN == "" || actual.Phone == "" || actual.Email == "") {
		if org, u, _, e := p.html(ctx, actual.CustomerURL, validPlanCard); e == nil {
			contact := planCustomer(org.Selection, u)
			contact.INN = firstNonempty(contact.INN, planINN.FindString(planField(org.Selection, "инн")))
			if contact.INN != "" && (actual.INN == "" || actual.INN == contact.INN) {
				contact.Phone = firstNonempty(contact.Phone, planField(org.Selection, "контактный телефон", "номер контактного телефона", "телефон"))
				contact.Email = firstNonempty(contact.Email, planEmail.FindString(planField(org.Selection, "адрес электронной почты", "электронная почта", "e-mail")))
				mergePlanCustomer(&card.customer, contact)
			}
		}
	}
	p.plans[card.url] = card
	return card, nil
}

func (p *planSearch) add(item database.PlanPosition, term, mode string) {
	if mode == database.PlanCustomers && item.INN != term {
		return
	}
	// A registry row and a spreadsheet row can only be joined by the
	// published position number within a known plan.
	key := item.Key
	if item.Law == "223" && item.Number != "" {
		key = item.Number
	}
	item.Key = key
	key = item.Law + ":" + item.PlanKey + ":" + key
	if current, ok := p.positions[key]; ok {
		mergePlanCustomer(&current, item)
		current.Matches = appendUniquePlanMatch(current.Matches, term)
		current.Amount = firstNonempty(current.Amount, item.Amount)
		current.Period = firstNonempty(current.Period, item.Period)
		current.NoticeURL = firstNonempty(current.NoticeURL, item.NoticeURL)
		p.positions[key] = current
		return
	}
	item.Matches = []string{term}
	p.positions[key] = item
}

func appendUniquePlanMatch(matches []string, term string) []string {
	for _, match := range matches {
		if match == term {
			return matches
		}
	}
	return append(matches, term)
}

func matchFilePhrase(text, phrase string) bool {
	words := func(s string) string {
		return " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ") + " "
	}
	return strings.Contains(words(text), words(phrase))
}
