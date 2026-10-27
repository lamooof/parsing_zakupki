// Package relevance ranks broad search results using explicit, explainable rules.
// It does not claim to decide whether a tender is suitable without reading its terms.
package relevance

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Result struct {
	Score  int    `json:"score"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}
type rule struct {
	all    []*regexp.Regexp
	none   []*regexp.Regexp
	result Result
}

func re(pattern string) *regexp.Regexp { return regexp.MustCompile(pattern) }

var software = re(`программ|информационн.{0,35}систем|цифров.{0,25}платформ|подсистем|портал|веб|мобильн.{0,25}прилож|сайт`)
var development = re(`разработ|создани|создать|доработ|модернизац|модификац|развити|расширени|интеграц|адаптац`)
var strongDevelopment = re(`доработ|модернизац|модификац|программирован|разработк.{0,25}(модул|функц|прилож|систем)|создани.{0,30}(модул|функц|прилож|систем)`)
var licensing = re(`лицензи|неисключительн.{0,20}прав|продлени.{0,30}прав`)
var rules = []rule{
	{all: []*regexp.Regexp{re(`искусственн.{0,25}интеллект|нейросет|нейронн.{0,15}сет|машинн.{0,25}обуч|языков.{0,20}модел|(^|[^a-z])(llm|rag|gigachat|yandexgpt|deepseek)([^a-z]|$)`)}, result: Result{95, "ИИ / LLM", "В названии или описании прямо указаны ИИ, нейросети или языковые модели"}},
	{all: []*regexp.Regexp{re(`консультант.?плюс|справочно.?правов`)}, none: []*regexp.Regexp{strongDevelopment}, result: Result{10, "Низкая релевантность", "Похоже на обслуживание справочно-правовой системы; проверьте наличие заказной разработки в ТЗ"}},
	{all: []*regexp.Regexp{licensing, re(`инструмент.{0,70}разработ|средств.{0,70}разработ`)}, result: Result{25, "Лицензии / инструменты", "Вероятно, лицензирование инструментов разработки, а не разработка на заказ"}},
	{all: []*regexp.Regexp{software, development}, result: Result{85, "Разработка ПО", "Есть признаки создания, развития, доработки или интеграции программной системы"}},
	{all: []*regexp.Regexp{re(`ассистент|чат.?бот|голосов.{0,20}(помощ|робот)|распознаван.{0,25}(реч|документ|изображ)|видеоанал|видеопоток|предиктив|семантическ|рекомендательн|интеллектуальн|поддержк.{0,20}приняти.{0,20}решени`)}, result: Result{70, "Возможный ИИ-проект", "Есть прикладные признаки ИИ; требуется проверить техническое задание"}},
	{all: []*regexp.Regexp{licensing}, result: Result{25, "Лицензии / сопровождение", "По названию преобладает лицензирование; внедрение и доработки могут быть в ТЗ"}},
	{all: []*regexp.Regexp{software}, result: Result{45, "Проверить ТЗ", "ИТ-тематика есть, но заказная разработка или ИИ явно не подтверждены"}},
}
var fallback = Result{5, "Низкая релевантность", "В названии и описании нет явных признаков разработки ПО или ИИ; результат сохранён для проверки ТЗ"}

func normalize(text string) string { return strings.ReplaceAll(strings.ToLower(text), "ё", "е") }
func Evaluate(title, description string, published ...string) Result {
	if len(published) > 1 && len(published[1]) >= 10 {
		now := time.Now().UTC().Add(3 * time.Hour)
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		for _, layout := range []string{"02.01.2006", "2006-01-02"} {
			if date, err := time.Parse(layout, published[1][:10]); err == nil && date.Before(today) {
				return Result{0, "Срок подачи истёк", "В карточке указан прошедший срок подачи заявок; закупка сохранена для анализа"}
			}
		}
	}

	if len(published) > 0 {
		for _, layout := range []string{"02.01.2006", "2006-01-02"} {
			if date, err := time.Parse(layout, published[0]); err == nil && date.Before(time.Now().AddDate(-2, 0, 0)) {
				return Result{0, "Проверить актуальность", "Дата публикации старше двух лет; актуальность приёма заявок не подтверждена"}
			}
		}
	}

	text := normalize(title + " " + description)
	for _, r := range rules {
		match := true
		for _, pattern := range r.all {
			match = match && pattern.MatchString(text)
		}
		for _, pattern := range r.none {
			match = match && !pattern.MatchString(text)
		}
		if match {
			return r.result
		}
	}
	return fallback
}

// SQL uses the same rules as Evaluate so ranking remains consistent across pages.
// The arguments are column names supplied by application code, never request input.
func SQL(title, description string, published ...string) string {
	text := "replace(lower(" + title + " || ' ' || coalesce(" + description + ",'')), 'ё', 'е')"
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	q := "CASE"
	if len(published) > 1 {
		column := published[1]
		q += " WHEN CASE WHEN left(" + column + ",10) ~ '^\\d{2}\\.\\d{2}\\.\\d{4}$' THEN to_date(left(" + column + ",10),'DD.MM.YYYY') WHEN left(" + column + ",10) ~ '^\\d{4}-\\d{2}-\\d{2}$' THEN to_date(left(" + column + ",10),'YYYY-MM-DD') END < (now() AT TIME ZONE 'Europe/Moscow')::date THEN 0"
	}

	if len(published) > 0 {
		column := published[0]
		q += " WHEN CASE WHEN " + column + " ~ '^\\d{2}\\.\\d{2}\\.\\d{4}$' THEN to_date(" + column + ",'DD.MM.YYYY') WHEN " + column + " ~ '^\\d{4}-\\d{2}-\\d{2}$' THEN to_date(" + column + ",'YYYY-MM-DD') END < CURRENT_DATE - interval '2 years' THEN 0"
	}

	for _, r := range rules {
		conditions := []string{}
		for _, p := range r.all {
			conditions = append(conditions, text+" ~ "+quote(p.String()))
		}
		for _, p := range r.none {
			conditions = append(conditions, text+" !~ "+quote(p.String()))
		}
		q += " WHEN " + strings.Join(conditions, " AND ") + " THEN " + strconv.Itoa(r.result.Score)
	}
	return q + " ELSE " + strconv.Itoa(fallback.Score) + " END"
}
