package parser

import (
	"context"
	"github.com/PuerkitoBio/goquery"
	"strings"
	"zakupki-parser/database"
	"zakupki-parser/source"
)

func (s *Scraper) saveSourceDetails(ctx context.Context, number, pageHTML string) error {
	if s.store == nil {
		return nil
	}
	v := source.ParseHTML(pageHTML)
	var ikz string
	if doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML)); err == nil {
		ikz = planIKZ.FindString(planField(doc.Selection, "идентификационный код закупки", "икз"))
	}
	return s.store.ObserveSource(ctx, database.Tender{PurchaseNumber: number, IKZ: ikz, Customer: v.Customer, Status: v.Status, EndDate: v.Deadline, PublishDate: v.Published, UpdateDate: v.Updated, Timezone: v.Timezone, ObjectDescription: v.Description})
}
