package parser

import (
	"context"
	"github.com/PuerkitoBio/goquery"
	"strings"
)

// Use labels from the actual EIS card, not the requested search-stage checkbox.
func (s *Scraper) saveSourceDetails(ctx context.Context, number, pageHTML string) error {
	if s.store == nil {
		return nil
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return err
	}
	status := strings.TrimSpace(doc.Find(".cardMainInfo__state").First().Text())
	deadline, description := "", ""
	doc.Find(".cardMainInfo__section").Each(func(_ int, section *goquery.Selection) {
		label := strings.ToLower(strings.Join(strings.Fields(section.Find(".cardMainInfo__title").Text()), " "))
		value := strings.Join(strings.Fields(section.Find(".cardMainInfo__content").Text()), " ")
		if strings.Contains(label, "окончание подачи заявок") {
			deadline = value
		}
		if label == "объект закупки" {
			description = value
		}
	})
	return s.store.UpdateSourceDetails(ctx, number, status, deadline, description)
}
