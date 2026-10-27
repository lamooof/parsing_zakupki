package source

import (
	"github.com/PuerkitoBio/goquery"
	"strings"
)

type Snapshot struct{ Status, Deadline, Published, Updated, Description, Timezone, Customer string }

func clean(text string) string { return strings.Join(strings.Fields(text), " ") }
func ParseHTML(markup string) Snapshot {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		return Snapshot{}
	}
	result := Snapshot{Status: clean(doc.Find(".cardMainInfo__state, .registry-entry__header-mid__title, .registry-entry__status").First().Text())}
	doc.Find(".data-block__title, .cardMainInfo__title, .blockInfo__title, .registry-entry__body-title").Each(func(_ int, labelNode *goquery.Selection) {
		label := strings.ToLower(strings.ReplaceAll(clean(labelNode.Text()), "ё", "е"))
		value := clean(labelNode.NextAllFiltered(".data-block__value, .cardMainInfo__content, .blockInfo__value, .registry-entry__body-value, .registry-entry__body-href").First().Text())
		switch {
		case strings.Contains(label, "окончани") && (strings.Contains(label, "подач") || strings.Contains(label, "прием")):
			result.Deadline = value
		case strings.Contains(label, "размещен") || strings.Contains(label, "публикац"):
			result.Published = value
		case strings.Contains(label, "обновлен") || strings.Contains(label, "изменен"):
			result.Updated = value
		case label == "заказчик" || label == "наименование заказчика":
			result.Customer = value
		case label == "объект закупки":
			result.Description = value
		case strings.Contains(label, "часов") && strings.Contains(label, "зон"):
			result.Timezone = value
		}
	})
	return result
}
