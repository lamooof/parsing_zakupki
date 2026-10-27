package parser

import (
	"context"
	"zakupki-parser/database"
	"zakupki-parser/source"
)

func (s *Scraper) saveSourceDetails(ctx context.Context, number, pageHTML string) error {
	if s.store == nil {
		return nil
	}
	v := source.ParseHTML(pageHTML)
	return s.store.ObserveSource(ctx, database.Tender{PurchaseNumber: number, Customer: v.Customer, Status: v.Status, EndDate: v.Deadline, PublishDate: v.Published, UpdateDate: v.Updated, Timezone: v.Timezone, ObjectDescription: v.Description})
}
