package parser

import (
	"context"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"zakupki-parser/database"
	"zakupki-parser/source"
)

func (s *Scraper) parseFull(ctx context.Context, t *database.Tender) error {
	markup, _, err := s.pageHTML(ctx, t.URL)
	if err != nil {
		return err
	}
	doc, err := tenderPage(markup, t.PurchaseNumber)
	if err != nil {
		return err
	}
	t.IKZ = firstNonempty(planIKZ.FindString(planField(doc.Selection, "идентификационный код закупки", "икз")), t.IKZ)
	text := func(selectors ...string) string { return firstText(doc.Selection, strings.Join(selectors, ",")) }
	t.ProcedureType = text(".procedure-info-block .procedure-type", ".procedure-info-block .epz-procedure-type")
	t.Law = text(".procedure-info-block .law-name", ".procedure-info-block .fz-name")
	t.CustomerINN = text(".customer-info .inn")
	t.CustomerKPP = text(".customer-info .kpp")
	t.Region = text(".customer-info .region")
	t.Timezone = text(".customer-info .timezone")
	t.NMCKString = text(".price-block .nmck-value", ".price-block .price-value", ".nmck-block .nmck-value", ".nmck-block .price-value")
	if t.NMCKString != "" {
		if n, e := database.NormalizePrice(t.NMCKString); e == nil {
			t.NMCK = n
		}
	}
	t.EndDate = text(".dates-block .end-date", ".dates-block .application-end-date", ".info-block .end-date", ".info-block .application-end-date")
	t.UpdateDate = text(".dates-block .update-date", ".dates-block .publish-date", ".info-block .update-date", ".info-block .publish-date")
	t.ObjectDescription = text(".object-description .description-text", ".object-description .lot-title", ".procurement-object .description-text", ".procurement-object .lot-title")
	t.ContactInfo = text(".contact-info .contact-text", ".customer-contact .contact-text")
	var etps []string
	doc.Find(".etp-list .etp-item .etp-name, .electronic-platforms .etp-item .etp-name").Each(func(_ int, item *goquery.Selection) {
		if value := strings.TrimSpace(item.Text()); value != "" {
			etps = append(etps, value)
		}
	})
	v := source.ParseHTML(markup)
	t.Status = firstNonempty(v.Status, t.Status)
	t.Customer = firstNonempty(v.Customer, t.Customer)
	t.PublishDate = firstNonempty(v.Published, t.PublishDate)
	t.EndDate = firstNonempty(v.Deadline, t.EndDate)
	t.UpdateDate = firstNonempty(v.Updated, t.UpdateDate)
	t.Timezone = firstNonempty(v.Timezone, t.Timezone)
	t.ObjectDescription = firstNonempty(v.Description, t.ObjectDescription)
	t.ETPList = etps
	return nil
}
