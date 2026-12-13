package parser

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"zakupki-parser/database"
)

type planCard struct {
	key, law, url, updated, version string
	files                           []documentLink
	tabs                            []*url.URL
	customer                        database.PlanPosition
}

var planINN = regexp.MustCompile(`\b[0-9]{10}([0-9]{2})?\b`)
var planIKZ = regexp.MustCompile(`\b[0-9]{36}\b`)
var planEmail = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)

func planField(root *goquery.Selection, labels ...string) string {
	var value string
	root.Find(".section__title,.section__title-separator,.registry-entry__body-title,.data-block__title,th,dt").EachWithBreak(func(_ int, label *goquery.Selection) bool {
		name := strings.ToLower(strings.TrimSpace(label.Text()))
		for _, wanted := range labels {
			if name == wanted || strings.HasPrefix(name, wanted+" ") || strings.HasPrefix(name, wanted+":") {
				value = strings.TrimSpace(label.Next().Text())
				if value != "" {
					return false
				}
			}
		}
		return true
	})
	return value
}

func planLinks(root *goquery.Selection, base string, accept func(*url.URL) bool) []*url.URL {
	origin, err := url.Parse(base)
	if err != nil {
		return nil
	}
	var links []*url.URL
	seen := map[string]bool{}
	root.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
		href, _ := a.Attr("href")
		u, err := origin.Parse(strings.TrimSpace(href))
		if err == nil && u.Host == origin.Host && u.Scheme == origin.Scheme && !seen[u.String()] && accept(u) {
			seen[u.String()] = true
			links = append(links, u)
		}
	})
	return links
}

func isPlanCard(u *url.URL, law string) bool {
	path := strings.ToLower(u.Path)
	if law == "44" {
		return strings.Contains(path, "/pg2020/planview/") && planKey(u, law) != ""
	}
	return strings.Contains(path, "/purchase-plan/card/") && planKey(u, law) != ""
}

func planKey(u *url.URL, law string) string {
	if law == "44" {
		return firstNonempty(u.Query().Get("planNumber"), u.Query().Get("plan-number"))
	}
	return firstNonempty(u.Query().Get("guid"), u.Query().Get("planGuid"))
}

func planPositionLink(u *url.URL, law string) bool {
	if law == "44" {
		return strings.Contains(u.Path, "/pg2020/position/") && u.Query().Get("position-number") != ""
	}
	return strings.Contains(u.Path, "/tru-plan/card/") && (u.Query().Get("guid") != "" || u.Query().Get("infoGuid") != "")
}

func planChanged(entry *goquery.Selection) string {
	return planField(entry, "обновлено", "дата изменения", "дата обновления", "изменено")
}

func parsePlanPosition(entry *goquery.Selection, base, law string) (database.PlanPosition, error) {
	var p database.PlanPosition
	links := planLinks(entry, base, func(u *url.URL) bool { return planPositionLink(u, law) })
	if len(links) == 0 {
		return p, fmt.Errorf("в выдаче ЕИС отсутствует ссылка на позицию %s-ФЗ", law)
	}
	u := links[0]
	p = database.PlanPosition{
		Law: law, URL: u.String(),
		Title:   firstNonempty(planField(entry, "объект закупки", "предмет договора", "наименование закупки"), firstText(entry, ".registry-entry__body-value")),
		Amount:  firstNonempty(planField(entry, "объём финансового обеспечения", "объем финансового обеспечения", "начальная цена"), firstText(entry, ".price-block__value")),
		Period:  planField(entry, "планируемый срок размещения", "планируемый год размещения", "планируемый месяц размещения", "год размещения", "месяц размещения", "планируемый срок осуществления закупки"),
		Updated: planChanged(entry),
	}
	p.NoticeURL = noticeLink(entry, base)
	if law == "44" {
		p.IKZ = planIKZ.FindString(entry.Text())
		p.Number = u.Query().Get("position-number")
		p.Key, p.PlanKey = p.Number, planKey(u, law)
	} else {
		p.Number = strings.TrimSpace(strings.TrimPrefix(planField(entry, "номер позиции", "номер закупки"), "№"))
		p.Key = firstNonempty(u.Query().Get("infoGuid"), u.Query().Get("guid"))
		p.PlanKey = firstNonempty(u.Query().Get("planGuid"), u.Query().Get("guid"), p.Key)
	}
	if p.Title == "" || p.Key == "" || p.PlanKey == "" {
		return p, fmt.Errorf("не удалось прочитать идентификатор или предмет позиции %s", u)
	}
	return p, nil
}

func planCustomer(root *goquery.Selection, base string) database.PlanPosition {
	customer := database.PlanPosition{
		Customer: firstNonempty(planField(root, "наименование заказчика", "полное наименование заказчика", "наименование организации", "заказчик"), firstText(root, ".customer-name")),
	}
	customerSection := root.Find(".customer-info, .customer-contact")
	if customerSection.Length() > 0 {
		customer.INN = planINN.FindString(firstNonempty(firstText(customerSection, ".inn"), planField(customerSection, "инн")))
		customer.Phone = planField(customerSection, "контактный телефон", "номер контактного телефона", "телефон")
		customer.Email = planEmail.FindString(planField(customerSection, "адрес электронной почты", "электронная почта", "e-mail"))
	}
	if customer.INN == "" {
		customer.INN = planINN.FindString(planField(root, "инн заказчика"))
	}
	links := planLinks(root, base, func(u *url.URL) bool {
		return strings.Contains(u.Path, "/organization/view") || strings.Contains(u.Path, "/organization/detail")
	})
	if customerSection.Length() > 0 {
		if scoped := planLinks(customerSection, base, func(u *url.URL) bool { return strings.Contains(u.Path, "/organization/") }); len(scoped) == 1 {
			links = scoped
		}
	}
	for _, link := range links {
		inn := firstNonempty(link.Query().Get("inn"), link.Query().Get("organizationInn"))
		if customer.INN != "" && inn != "" && inn != customer.INN {
			continue
		}
		if len(links) != 1 && (inn == "" || inn != customer.INN) {
			continue
		}
		customer.CustomerURL = link.String()
		customer.INN = firstNonempty(customer.INN, planINN.FindString(inn))
		root.Find("a[href]").EachWithBreak(func(_ int, a *goquery.Selection) bool {
			href, _ := a.Attr("href")
			if origin, err := url.Parse(base); err == nil {
				if u, err := origin.Parse(href); err == nil && u.String() == link.String() {
					customer.Customer = firstNonempty(customer.Customer, strings.TrimSpace(a.Text()))
					return false
				}
			}
			return true
		})
		break
	}
	if customer.INN == "" && customer.Customer != "" && len(links) <= 1 {
		customer.INN = planINN.FindString(planField(root, "инн"))
	}
	return customer
}

func mergePlanCustomer(p *database.PlanPosition, c database.PlanPosition) {
	if p.INN != "" && c.INN != "" && p.INN != c.INN {
		return
	}
	p.Customer = firstNonempty(p.Customer, c.Customer)
	p.INN = firstNonempty(p.INN, c.INN)
	p.CustomerURL = firstNonempty(p.CustomerURL, c.CustomerURL)
	p.Phone = firstNonempty(p.Phone, c.Phone)
	p.Email = firstNonempty(p.Email, c.Email)
}

func noticeLink(root *goquery.Selection, base string) string {
	links := planLinks(root, base, func(u *url.URL) bool {
		return strings.HasPrefix(u.Path, "/epz/order/notice/") && u.Query().Get("regNumber") != ""
	})
	if len(links) > 0 {
		return links[0].String()
	}
	return ""
}
