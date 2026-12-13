package config

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type EIS struct {
	Token, Expires, From, Proxy, Interface string
	Regions, Types                         []string
	Pool                                   http.RoundTripper
}

var eisRegion = regexp.MustCompile(`^[0-9]{2}$`)
var eisType = regexp.MustCompile(`^(44|223):[a-zA-Z][a-zA-Z0-9]{1,63}$`)

func loadEIS(get func(string) string) (EIS, error) {
	cfg := EIS{Token: strings.TrimSpace(get("EIS_TOKEN"))}
	if cfg.Token == "" {
		return cfg, nil
	}
	cfg.Expires = strings.TrimSpace(get("EIS_TOKEN_EXPIRES"))
	if _, err := time.Parse(time.DateOnly, cfg.Expires); cfg.Expires != "" && err != nil {
		return cfg, fmt.Errorf("EIS_TOKEN_EXPIRES: ожидается ГГГГ-ММ-ДД")
	}
	cfg.From = strings.TrimSpace(get("EIS_FROM"))
	from, err := time.Parse(time.DateOnly, cfg.From)
	if err != nil || from.After(time.Now().In(time.FixedZone("MSK", 3*3600))) {
		return cfg, fmt.Errorf("EIS_FROM: укажите дату начала выгрузки в формате ГГГГ-ММ-ДД")
	}
	cfg.Regions = eisValues(get("EIS_REGIONS"), eisRegion)
	if strings.EqualFold(strings.TrimSpace(get("EIS_REGIONS")), "all") {
		for i := 1; i <= 99; i++ {
			cfg.Regions = append(cfg.Regions, fmt.Sprintf("%02d", i))
		}
	}
	cfg.Types = eisValues(get("EIS_DOCUMENT_TYPES"), eisType)
	if len(cfg.Regions) == 0 || len(cfg.Types) == 0 {
		return cfg, fmt.Errorf("укажите EIS_REGIONS и EIS_DOCUMENT_TYPES (например 77 и 44:epNotificationEF2020)")
	}
	cfg.Interface = strings.TrimSpace(get("EIS_INTERFACE"))
	cfg.Proxy = strings.TrimSpace(get("EIS_HTTPS_PROXY"))
	if cfg.Proxy != "" && cfg.Proxy != "pool" {
		u, err := url.Parse(cfg.Proxy)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return cfg, fmt.Errorf("EIS_HTTPS_PROXY: ожидается URL доверенного HTTP(S)-прокси")
		}
	}
	return cfg, nil
}

func eisValues(raw string, pattern *regexp.Regexp) []string {
	var values []string
	seen := map[string]bool{}
	for _, item := range splitList(raw) {
		item = strings.TrimSpace(item)
		if !pattern.MatchString(item) {
			return nil
		}
		if !seen[item] {
			values = append(values, item)
			seen[item] = true
		}
	}
	return values
}

const PlanType = "44:tenderPlan2020"

func IsPlan(kind string) bool {
	return kind == PlanType || kind == "223:purchasePlan" || kind == "223:purchasePlanCutted"
}

func (cfg EIS) Kinds(plans bool) []string {
	var kinds []string
	for _, kind := range cfg.Types {
		if IsPlan(kind) == plans {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func (cfg EIS) TokenError() error {
	if cfg.Token == "" {
		return fmt.Errorf("Токен ЕИС не задан. Укажите EIS_TOKEN")
	}
	if cfg.Expires != "" && time.Now().In(time.FixedZone("MSK", 10800)).Format(time.DateOnly) > cfg.Expires {
		return fmt.Errorf("Срок действия токена ЕИС истёк. Обновите токен и дату окончания действия")
	}
	return nil
}
