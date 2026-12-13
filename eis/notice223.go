package eis

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"zakupki-parser/database"
	"zakupki-parser/source"
)

func decodeNotices223(root element, region string, emit func(database.EISNotice) error) error {
	items := root.children("body", "item")
	if len(items) == 0 {
		return errors.New("пустой XML извещения 223-ФЗ")
	}
	for _, item := range items {
		var data element
		for _, child := range item.Children {
			if child.XMLName.Local == root.XMLName.Local+"Data" {
				data = child
				break
			}
		}
		n, err := notice223(data, region)
		if err != nil {
			return err
		}
		if err = emit(n); err != nil {
			return err
		}
	}
	return nil
}

func notice223(d element, region string) (database.EISNotice, error) {
	number := d.text("registrationNumber")
	zone := d.text("customer/mainInfo/timeZone/name")
	published := source.ParseDeadline(d.text("publicationDateTime"), zone)
	if !noticeNumber.MatchString(number) || published.At == nil {
		return database.EISNotice{}, errors.New("в извещении 223-ФЗ отсутствует номер или дата публикации")
	}
	t := database.Tender{PurchaseNumber: number, Title: d.text("name"), Law: "223-ФЗ", Region: region,
		URL: noticeURL("", "223", number), ProcedureType: d.text("purchaseCodeName"),
		Customer: d.text("customer/mainInfo/fullName"), CustomerINN: d.text("customer/mainInfo/inn"), CustomerKPP: d.text("customer/mainInfo/kpp"),
		PublishDate: published.Date.Format(time.DateOnly), UpdateDate: published.At.Format(time.RFC3339Nano),
		EndDate: d.text("submissionCloseDateTime", "submissionCloseDate"), Timezone: zone, Status: "unknown"}
	if t.EndDate != "" {
		t.Status = "Подача заявок"
	}
	var subjects, positions []string
	var currency string
	priced := true
	for _, lot := range d.children("lots", "lot") {
		if lot.text("cancelled") == "true" {
			continue
		}
		if id := lot.text("lotPlanInfo/positionGuid"); id != "" {
			positions = append(positions, id)
		}
		if subject := lot.text("lotData/subject"); subject != "" && subject != t.Title {
			subjects = append(subjects, subject)
		}
		amount, err := database.NormalizePrice(lot.text("lotData/initialSum", "lotData/maxContractPrice"))
		code := lot.text("lotData/currency/code")
		if err != nil || currency != "" && currency != code {
			priced = false
		}
		currency = code
		t.Price += amount
	}
	if !priced {
		t.Price = 0
	}
	if t.Price > 0 {
		t.PriceString = strconv.FormatFloat(t.Price, 'f', 2, 64)
		t.NMCK = t.Price
	}
	t.ObjectDescription = strings.Join(subjects, "; ")
	if t.Title == "" {
		t.Title = t.ObjectDescription
	}
	seen := map[string]bool{}
	for _, file := range d.children("attachments", "document") {
		raw := file.text("url")
		if u, err := url.Parse(raw); err == nil && eisURL(u) && !seen[raw] {
			seen[raw] = true
			t.Documents = append(t.Documents, database.Document{Name: file.text("fileName"), URL: raw, Source: "ЕИС"})
		}
	}
	return database.EISNotice{Tender: t, Revision: *published.At, Positions223: positions}, database.Validate(t)
}
