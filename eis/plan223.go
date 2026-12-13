package eis

import (
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"strings"
	"zakupki-parser/database"
)

// Decode only the required fields. Large plans include signatures and repeated customer records.
type position223 struct {
	GUID   string `xml:"guid"`
	Number string `xml:"ordinalNumber"`
	Title  string `xml:"contractSubject"`
	Price  string `xml:"maximumContractPrice"`
	Year   string `xml:"purchasePeriodYear"`
	Month  string `xml:"purchasePeriodMonth"`
	Status string `xml:"status"`
	Hidden bool   `xml:"hidePurchasePlanItem"`
}
type plan223 struct {
	GUID          string        `xml:"guid"`
	Number        string        `xml:"registrationNumber"`
	Version       int           `xml:"version"`
	Published     string        `xml:"publicationDateTime"`
	Customer      string        `xml:"customer>mainInfo>fullName"`
	INN           string        `xml:"customer>mainInfo>inn"`
	Email         string        `xml:"customer>mainInfo>email"`
	Main          []position223 `xml:"purchasePlanItems>purchasePlanItem"`
	SME           []position223 `xml:"purchasePlanItemsSMB>purchasePlanItem"`
	Innovation    []position223 `xml:"innovationPlanItems>innovationPlanItem"`
	InnovationSME []position223 `xml:"innovationPlanItemsSMB>innovationPlanItem"`
}

func decodePlans223(data []byte, kind string, emit func(database.EISPlan) error) error {
	return decodeZIP(data, 512<<20, func(dec *xml.Decoder) error {
		var doc struct {
			XMLName xml.Name
			Plans   []plan223 `xml:"body>item>purchasePlanData"`
		}
		if err := dec.Decode(&doc); err != nil {
			return err
		}
		// Read through EOF to verify the ZIP checksum before committing the batch.
		if err := dec.Decode(new(struct{})); err != io.EOF {
			return errors.New("повреждённый XML плана 223-ФЗ")
		}
		if "223:"+doc.XMLName.Local != kind || len(doc.Plans) == 0 {
			return errors.New("неизвестный формат плана 223-ФЗ")
		}
		for _, p := range doc.Plans {
			if p.Number == "" || p.GUID == "" || p.Version < 1 {
				return errors.New("отсутствует номер или версия плана 223-ФЗ")
			}
			plan := database.EISPlan{Number: p.Number, Version: p.Version, INN: p.INN}
			seen := map[string]bool{}
			for _, group := range [][]position223{p.Main, p.SME, p.Innovation, p.InnovationSME} {
				for _, pos := range group {
					if pos.Hidden || pos.Status == "A" || seen[pos.GUID] {
						continue
					}
					if pos.GUID == "" || strings.TrimSpace(pos.Title) == "" {
						return errors.New("нет идентификатора или предмета позиции плана 223-ФЗ")
					}
					seen[pos.GUID] = true
					period := pos.Year
					if pos.Month != "" {
						period = pos.Month + "." + period
					}
					plan.Positions = append(plan.Positions, database.PlanPosition{
						Law: "223", PlanKey: p.Number, Key: pos.GUID, Number: pos.Number, Title: pos.Title, Amount: pos.Price, Period: period,
						Customer: p.Customer, INN: p.INN, Email: p.Email, Updated: p.Published,
						URL: "https://zakupki.gov.ru/epz/orderplan/purchase-plan/card/common-info.html?guid=" + url.QueryEscape(p.GUID)})
				}
			}
			if err := emit(plan); err != nil {
				return err
			}
		}
		return nil
	})
}
