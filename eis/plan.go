package eis

import (
	"errors"
	"net/url"
	"strconv"
	"zakupki-parser/config"
	"zakupki-parser/database"
)

func (e element) children(container, name string) []element {
	var result []element
	for _, group := range e.Children {
		if group.XMLName.Local != container {
			continue
		}
		for _, child := range group.Children {
			if child.XMLName.Local == name {
				result = append(result, child)
			}
		}
	}
	return result
}

func DecodePlans(data []byte, kind string, emit func(database.EISPlan) error) error {
	if kind != config.PlanType {
		return decodePlans223(data, kind, emit)
	}
	return decodeArchive(data, config.PlanType, func(n element) error {
		version, err := strconv.Atoi(n.text("versionNumber"))
		plan := database.EISPlan{Number: n.text("planNumber"), Version: version, INN: n.text("commonInfo/customerInfo/INN")}
		if err != nil || plan.Number == "" {
			return errors.New("не указаны номер или версия плана ЕИС")
		}
		base := database.PlanPosition{Law: "44", PlanKey: plan.Number, INN: plan.INN, Customer: n.text("commonInfo/customerInfo/fullName"), Phone: n.text("commonInfo/customerInfo/phone"), Email: n.text("commonInfo/customerInfo/email")}
		for _, pos := range n.children("positions", "position") {
			if canceled := pos.text("commonInfo/positionCanceled"); canceled == "true" || canceled == "1" {
				continue
			}
			item := base
			item.Key = pos.text("commonInfo/positionNumber")
			item.Number = item.Key
			item.IKZ = pos.text("commonInfo/IKZ")
			item.Title = pos.text("commonInfo/purchaseObjectInfo")
			item.Amount = pos.text("financeInfo/total")
			item.Period = pos.text("commonInfo/publishYear")
			item.Updated = pos.text("commonInfo/lastUpdateDate", "commonInfo/publishDate")
			if item.Key == "" || item.Title == "" {
				return errors.New("отсутствует номер или предмет позиции плана ЕИС")
			}
			item.URL = "https://zakupki.gov.ru/epz/orderplan/pg2020/position/general-info.html?plan-number=" + url.QueryEscape(plan.Number) + "&position-number=" + url.QueryEscape(item.Key)
			plan.Positions = append(plan.Positions, item)
		}
		return emit(plan)
	})
}
