package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"zakupki-parser/database"
	"zakupki-parser/eis"
	"zakupki-parser/parser"
)

var monitorINN = regexp.MustCompile(`^[0-9]{10}([0-9]{2})?$`)

func normalizePlanSpec(spec SearchSpec) (SearchSpec, error) {
	if spec.Source != database.PlanKeywords && spec.Source != database.PlanCustomers {
		return spec, errors.New("неподдерживаемый источник мониторинга")
	}
	spec.Depth = 1 // Plan monitors always search the full index.
	terms := []string{}
	seen := map[string]bool{}
	for _, term := range spec.Keywords {
		term = strings.TrimSpace(term)
		if term == "" || seen[strings.ToLower(term)] {
			continue
		}
		if spec.Source == database.PlanCustomers && !monitorINN.MatchString(term) {
			return spec, fmt.Errorf("некорректный ИНН: %s", term)
		}
		seen[strings.ToLower(term)] = true
		terms = append(terms, term)
	}
	if len(terms) == 0 {
		return spec, errors.New("укажите ключевые фразы или ИНН заказчиков")
	}
	return SearchSpec{Source: spec.Source, Keywords: terms, Depth: spec.Depth, Stages: []string{}}, nil
}

func (s *Server) executePlanRun(run database.SearchRun, spec SearchSpec) {
	if run.ProfileID == nil {
		_ = s.store.FinishRun(s.root, run.ID, parser.Stats{}, errors.New("мониторинг планов удалён"), 0)
		return
	}
	profile, err := s.store.ProfileByID(s.root, *run.ProfileID)
	if err != nil {
		_ = s.store.FinishRun(s.root, run.ID, parser.Stats{}, err, 0)
		return
	}
	started := time.Now()
	s.mu.Lock()
	s.job = Job{Running: true, Query: profile.Name, StartedAt: started.Format(time.RFC3339)}
	s.mu.Unlock()

	cfg := s.cfg.EIS
	have, total, searchErr := s.store.EISCoverage(s.root, cfg.Regions, cfg.Kinds(true), cfg.From, started.In(eis.Moscow).Format(time.DateOnly))
	stats := parser.Stats{Success: have, Failed: total - have}
	var items []database.PlanPosition
	if searchErr == nil && have > 0 {
		items, searchErr = s.store.SearchEISPlans(s.root, cfg.Regions, cfg.Kinds(true), spec.Keywords, spec.Source == database.PlanCustomers, cfg.From)
		stats.Total = len(items)
	}
	if searchErr == nil && (have == 0 || have < total) {
		searchErr = fmt.Errorf("выгрузка планов ЕИС неполная: готово %d из %d", have, total)
	}
	var count int
	if searchErr == nil || len(items) > 0 {
		var saveErr error
		count, saveErr = s.store.SavePlanMatches(s.root, profile, run.ID, items, searchErr == nil)
		searchErr = errors.Join(searchErr, saveErr)
	}
	stats.Inserted = count
	finished := time.Now()
	stats.StartTime, stats.EndTime, stats.DurationSec = started.Format(time.RFC3339), finished.Format(time.RFC3339), finished.Sub(started).Seconds()
	if err = s.store.FinishRun(s.root, run.ID, stats, searchErr, count); err != nil {
		s.log.Error("не удалось завершить мониторинг планов", "run_id", run.ID, "error", err)
	}
	s.mu.Lock()
	s.job.Running, s.job.Stats, s.job.FinishedAt = false, stats, stats.EndTime
	if searchErr != nil {
		s.job.Error = searchErr.Error()
	}
	s.mu.Unlock()
	s.deliverPending()
}

func (s *Server) planPositions(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	profile, _ := strconv.ParseInt(query.Get("profile_id"), 10, 64)
	offset, _ := strconv.Atoi(query.Get("offset"))
	items, err := s.store.PlanFeed(r.Context(), profile, strings.TrimSpace(query.Get("q")), max(offset, 0))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось прочитать позиции планов"})
		return
	}
	writeJSON(w, 200, map[string]any{"items": items[:min(len(items), 50)], "has_more": len(items) > 50})
}

func (s *Server) deliverPlan(profile database.SearchProfile, d database.Delivery) error {
	var payload database.PlanNotification
	if err := json.Unmarshal(d.Payload, &payload); err != nil {
		return err
	}
	items := payload.Items[:0]
	for _, item := range payload.Items {
		linked, err := s.store.PlanNoticeExists(s.root, item.ID)
		if err != nil {
			return err
		}
		if !linked {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return nil
	}
	payload.Items = items
	switch d.Channel {
	case "webhook":
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		return s.sendWebhook(s.root, profile.WebhookURL, raw)
	case "telegram":
		token, err := openToken(s.cfg.Notifications.SecretKey, profile.TelegramToken, profile.TelegramNonce)
		if err != nil {
			return err
		}
		return s.sendTelegramText(s.root, token, profile.TelegramChatID, planTelegramMessage(payload))
	}
	return fmt.Errorf("неподдерживаемый канал %s", d.Channel)
}

func planTelegramMessage(payload database.PlanNotification) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Тендерный радар · %s\nНовых позиций планов: %d\n", planTextLimit(payload.ProfileName, 200), len(payload.Items))
	left := 3600
	for i, item := range payload.Items {
		var line strings.Builder
		fmt.Fprintf(&line, "\n%s-ФЗ · %s\n", item.Law, planTextLimit(item.Title, 280))
		for _, value := range []string{item.Customer, item.INN, item.Period, item.Phone, item.Email, item.URL} {
			if value != "" {
				line.WriteString(planTextLimit(value, 400) + "\n")
			}
		}
		n := len([]rune(line.String()))
		if n > left {
			fmt.Fprintf(&b, "\nЕщё позиций в ленте: %d", len(payload.Items)-i)
			break
		}
		left -= n
		b.WriteString(line.String())
	}
	return b.String()
}

func planTextLimit(value string, max int) string {
	runes := []rune(value)
	if len(runes) > max {
		return string(runes[:max-1]) + "…"
	}
	return value
}
