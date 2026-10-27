package web

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"zakupki-parser/database"
	"zakupki-parser/parser"
)

type SearchSpec struct {
	MaxPublicationAgeDays int      `json:"max_publication_age_days,omitempty"`
	Keywords              []string `json:"keywords"`
	Depth                 int      `json:"depth"`
	Stages                []string `json:"stages"`
	PublishDateFrom       string   `json:"publish_date_from,omitempty"`
	PublishDateTo         string   `json:"publish_date_to,omitempty"`
	FullCards             bool     `json:"full_cards"`
	Documents             bool     `json:"documents"`
}

type MonitorRequest struct {
	SearchSpec
	Name             string `json:"name"`
	IntervalMinutes  int    `json:"interval_minutes"`
	NotificationMode string `json:"notification_mode"`
	WebhookURL       string `json:"webhook_url"`
	TelegramToken    string `json:"telegram_token"`
	TelegramChatID   string `json:"telegram_chat_id"`
}

type notificationPayload struct {
	ProfileID   int64             `json:"profile_id"`
	ProfileName string            `json:"profile_name"`
	RunID       int64             `json:"run_id"`
	FoundAt     string            `json:"found_at"`
	Items       []database.Tender `json:"items"`
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func normalizeSpec(spec SearchSpec) (SearchSpec, error) {
	if spec.MaxPublicationAgeDays == 0 {
		spec.MaxPublicationAgeDays = 60
	}
	if spec.MaxPublicationAgeDays < 1 || spec.MaxPublicationAgeDays > 365 {
		return spec, errors.New("возраст публикации должен быть от 1 до 365 дней")
	}
	seen := map[string]bool{}
	keywords := make([]string, 0, len(spec.Keywords))
	for _, keyword := range spec.Keywords {
		keyword = strings.TrimSpace(keyword)
		if keyword != "" && !seen[keyword] {
			seen[keyword] = true
			keywords = append(keywords, keyword)
		}
	}
	spec.Keywords = keywords
	if len(spec.Keywords) == 0 {
		return spec, errors.New("укажите хотя бы одну ключевую фразу")
	}
	if spec.Depth < 1 {
		return spec, errors.New("глубина должна быть положительным числом")
	}
	allowed := map[string]bool{"af": true, "ca": true, "pc": true, "pa": true}
	seen = map[string]bool{}
	stages := make([]string, 0, len(spec.Stages))
	for _, stage := range spec.Stages {
		if allowed[stage] && !seen[stage] {
			seen[stage] = true
			stages = append(stages, stage)
		}
	}
	spec.Stages = stages
	if len(spec.Stages) == 0 {
		return spec, errors.New("выберите хотя бы один этап закупки")
	}
	var from, to time.Time
	var err error
	if spec.PublishDateFrom != "" {
		from, err = time.Parse("2006-01-02", spec.PublishDateFrom)
		if err != nil {
			return spec, errors.New("неверная дата начала")
		}
	}
	if spec.PublishDateTo != "" {
		to, err = time.Parse("2006-01-02", spec.PublishDateTo)
		if err != nil {
			return spec, errors.New("неверная дата окончания")
		}
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return spec, errors.New("дата начала не может быть позже даты окончания")
	}
	return spec, nil
}

func validWebhook(value string) bool {
	if value == "" {
		return true
	}
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func (s *Server) startSearch(w http.ResponseWriter, r *http.Request) {
	var spec SearchSpec
	if err := decodeJSON(w, r, &spec); err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный запрос"})
		return
	}
	spec, err := normalizeSpec(spec)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	id, err := s.createQueuedRun(r.Context(), nil, "one_shot", spec)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 202, map[string]any{"status": "queued", "run_id": id})
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	runs, err := s.store.ListRuns(r.Context(), limit)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"items": runs})
}

func (s *Server) listMonitors(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListProfiles(r.Context())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) profileFromRequest(req MonitorRequest, keepTelegram bool) (database.SearchProfile, error) {
	spec, err := normalizeSpec(req.SearchSpec)
	if err != nil {
		return database.SearchProfile{}, err
	}
	if req.IntervalMinutes != 60 && req.IntervalMinutes != 360 && req.IntervalMinutes != 720 && req.IntervalMinutes != 1440 {
		return database.SearchProfile{}, errors.New("неподдерживаемый интервал мониторинга")
	}
	if req.NotificationMode == "" {
		req.NotificationMode = "digest"
	}
	if req.NotificationMode != "digest" && req.NotificationMode != "per_item" {
		return database.SearchProfile{}, errors.New("неподдерживаемый режим уведомлений")
	}
	if !validWebhook(strings.TrimSpace(req.WebhookURL)) {
		return database.SearchProfile{}, errors.New("webhook должен быть корректным HTTP(S) URL")
	}
	if !keepTelegram && (req.TelegramToken == "") != (strings.TrimSpace(req.TelegramChatID) == "") {
		return database.SearchProfile{}, errors.New("для Telegram нужны bot token и chat ID")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = spec.Keywords[0]
	}
	p := database.SearchProfile{Name: name, Keywords: spec.Keywords, Depth: spec.Depth, Stages: spec.Stages, MaxPublicationAgeDays: spec.MaxPublicationAgeDays, PublishDateFrom: spec.PublishDateFrom, PublishDateTo: spec.PublishDateTo, FullCards: spec.FullCards, Documents: spec.Documents, IntervalMinutes: req.IntervalMinutes, Active: true, NotificationMode: req.NotificationMode, WebhookURL: strings.TrimSpace(req.WebhookURL), TelegramChatID: strings.TrimSpace(req.TelegramChatID)}
	if req.TelegramToken != "" {
		token, nonce, err := sealToken(s.cfg.Notifications.SecretKey, req.TelegramToken)
		if err != nil {
			return database.SearchProfile{}, err
		}
		p.TelegramToken, p.TelegramNonce = token, nonce
	}
	return p, nil
}

func (s *Server) createMonitor(w http.ResponseWriter, r *http.Request) {
	var req MonitorRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный запрос"})
		return
	}
	p, err := s.profileFromRequest(req, false)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	p, err = s.store.CreateProfile(r.Context(), p)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	spec := profileSpec(p)
	id, err := s.createQueuedRun(r.Context(), &p.ID, "monitor_initial", spec)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]any{"profile": p, "run_id": id})
}

func (s *Server) updateMonitor(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный ID"})
		return
	}
	current, err := s.store.ProfileByID(r.Context(), id)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "Мониторинг не найден"})
		return
	}
	var req MonitorRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный запрос"})
		return
	}
	p, err := s.profileFromRequest(req, current.TelegramConfigured && req.TelegramToken == "" && strings.TrimSpace(req.TelegramChatID) != "")
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	p.ID, p.Active = id, current.Active
	keepToken := req.TelegramToken == ""
	if keepToken && req.TelegramChatID == "" {
		p.TelegramChatID = ""
	}
	p, err = s.store.UpdateProfile(r.Context(), p, keepToken)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) toggleMonitor(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный ID"})
		return
	}
	var req struct {
		Active *bool `json:"active"`
	}
	if decodeJSON(w, r, &req) != nil || req.Active == nil {
		writeJSON(w, 400, map[string]string{"error": "Укажите active"})
		return
	}
	ok, err := s.store.SetProfileActive(r.Context(), id, *req.Active)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, 404, map[string]string{"error": "Мониторинг не найден"})
		return
	}
	writeJSON(w, 200, map[string]bool{"active": *req.Active})
}

func (s *Server) deleteMonitor(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный ID"})
		return
	}
	ok, err := s.store.DeleteProfile(r.Context(), id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if !ok {
		writeJSON(w, 404, map[string]string{"error": "Мониторинг не найден"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runMonitorNow(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный ID"})
		return
	}
	p, err := s.store.ProfileByID(r.Context(), id)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "Мониторинг не найден"})
		return
	}
	runID, err := s.createQueuedRun(r.Context(), &p.ID, "monitor_manual", profileSpec(p))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 202, map[string]any{"status": "queued", "run_id": runID})
}

func pathID(r *http.Request) (int64, error) { return strconv.ParseInt(r.PathValue("id"), 10, 64) }

func profileSpec(p database.SearchProfile) SearchSpec {
	return SearchSpec{Keywords: p.Keywords, Depth: p.Depth, Stages: p.Stages, MaxPublicationAgeDays: p.MaxPublicationAgeDays, PublishDateFrom: p.PublishDateFrom, PublishDateTo: p.PublishDateTo, FullCards: p.FullCards, Documents: p.Documents}
}

func sealToken(key []byte, plaintext string) ([]byte, []byte, error) {
	if len(key) != 32 {
		return nil, nil, errors.New("Telegram недоступен: задайте MONITOR_SECRET_KEY")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	return gcm.Seal(nil, nonce, []byte(plaintext), nil), nonce, nil
}

func openToken(key, ciphertext, nonce []byte) (string, error) {
	if len(key) != 32 {
		return "", errors.New("MONITOR_SECRET_KEY не настроен")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *Server) createQueuedRun(ctx context.Context, profileID *int64, kind string, spec SearchSpec) (int64, error) {
	id, err := s.store.CreateRun(ctx, profileID, kind, spec)
	if err != nil {
		return 0, err
	}
	s.enqueue(id)
	return id, nil
}

func (s *Server) enqueue(id int64) {
	select {
	case s.queue <- id:
	case <-s.root.Done():
	}
}

func (s *Server) runQueue() {
	for {
		select {
		case <-s.root.Done():
			return
		case id := <-s.queue:
			s.executeRun(id)
		}
	}
}

func (s *Server) executeRun(id int64) {
	run, err := s.store.RunByID(s.root, id)
	if err != nil {
		s.log.Error("не удалось прочитать задание", "run_id", id, "error", err)
		return
	}
	var spec SearchSpec
	if err = json.Unmarshal(run.Request, &spec); err != nil {
		_ = s.store.FinishRun(s.root, id, parser.Stats{}, err, 0)
		return
	}
	if spec, err = normalizeSpec(spec); err != nil {
		_ = s.store.FinishRun(s.root, id, parser.Stats{}, err, 0)
		return
	}
	if err = s.store.StartRun(s.root, id); err != nil {
		s.log.Error("не удалось начать задание", "run_id", id, "error", err)
		return
	}
	started := time.Now()
	aggregate := parser.Stats{StartTime: started.Format("2006-01-02T15:04:05")}
	var newItems []database.Tender
	var observeErr error
	s.mu.Lock()
	s.job = Job{Running: true, Query: strings.Join(spec.Keywords, ", "), StartedAt: started.Format(time.RFC3339)}
	s.mu.Unlock()
	for _, keyword := range spec.Keywords {
		cfg := s.cfg
		cfg.Search.SearchString = keyword
		cfg.Parser.MaxPages = spec.Depth
		cfg.Parser.ParseFullPages = spec.FullCards
		cfg.Parser.DownloadDocuments = false
		cfg.Search.AF, cfg.Search.CA, cfg.Search.PC, cfg.Search.PA = "", "", "", ""
		for _, stage := range spec.Stages {
			switch stage {
			case "af":
				cfg.Search.AF = "on"
			case "ca":
				cfg.Search.CA = "on"
			case "pc":
				cfg.Search.PC = "on"
			case "pa":
				cfg.Search.PA = "on"
			}
		}
		cfg.Search.PublishDateFrom = formatEISDate(spec.PublishDateFrom)
		cfg.Search.PublishDateTo = formatEISDate(spec.PublishDateTo)
		scraper := parser.New(cfg, s.store, s.log.With("run_id", id, "keyword", keyword))
		if run.ProfileID == nil {
			scraper.WithObserver(func(_ database.Tender, tenderID int64) {
				if e := s.store.LinkRunTender(s.root, id, tenderID); e != nil {
					observeErr = e
					return
				}
				if !spec.Documents {
					return
				}
				if e := s.store.QueueTenderDocuments(s.root, tenderID); e != nil {
					s.log.Error("очередь документов", "error", e)
				}
			})
		}
		if run.ProfileID != nil {
			profileID := *run.ProfileID
			scraper.WithObserver(func(t database.Tender, tenderID int64) {
				fresh, linkErr := s.store.LinkProfileTender(s.root, profileID, tenderID, id)
				if linkErr != nil {
					observeErr = linkErr
					return
				}
				t.ID = tenderID
				checked := []database.Tender{t}
				if e := s.store.AttachEligibility(s.root, checked, profileID); e != nil {
					observeErr = e
					return
				}
				t = checked[0]
				s.log.Info("проверка результата", "run_id", id, "keyword", keyword, "page", t.PageNumber, "url", t.URL, "purchase_number", t.PurchaseNumber, "eligibility", t.Eligibility.State, "reason", t.Eligibility.Reason)
				if fresh {
					newItems = append(newItems, t)
				}
			})
		}
		stats := scraper.Run(s.root)
		aggregate.Success += stats.Success
		aggregate.Failed += stats.Failed
		aggregate.Total += stats.Total
		aggregate.Duplicates += stats.Duplicates
		aggregate.Inserted += stats.Inserted
		aggregate.DocumentsFound += stats.DocumentsFound
		aggregate.DocumentsDownloaded += stats.DocumentsDownloaded
		aggregate.DocumentsSkipped += stats.DocumentsSkipped
		aggregate.DocumentsFailed += stats.DocumentsFailed
		if s.root.Err() != nil {
			break
		}
	}
	if checked, e := s.store.RunMatches(s.root, id, newItems); e != nil {
		observeErr = e
		newItems = nil
	} else {
		newItems = checked
	}
	finished := time.Now()
	aggregate.EndTime = finished.Format("2006-01-02T15:04:05")
	aggregate.DurationSec = finished.Sub(started).Seconds()
	if observeErr != nil {
		err = observeErr
	} else if aggregate.Failed > 0 {
		err = fmt.Errorf("обход завершён с ошибками: %d; успешных страниц: %d. Часть результатов могла не загрузиться", aggregate.Failed, aggregate.Success)
	}
	if finishErr := s.store.FinishRun(s.root, id, aggregate, err, len(newItems)); finishErr != nil {
		s.log.Error("не удалось завершить задание", "run_id", id, "error", finishErr)
	}
	s.mu.Lock()
	s.job.Running = false
	s.job.Stats = aggregate
	s.job.FinishedAt = finished.Format(time.RFC3339)
	if err != nil {
		s.job.Error = err.Error()
	} else {
		s.job.Error = ""
	}
	s.mu.Unlock()
	if run.ProfileID != nil && len(newItems) > 0 && (err == nil || aggregate.Success > 0) {
		if notifyErr := s.queueNotifications(*run.ProfileID, id, newItems); notifyErr != nil {
			s.log.Error("не удалось создать уведомления", "run_id", id, "error", notifyErr)
		}
	}
	s.deliverPending()
}

func formatEISDate(value string) string {
	if value == "" {
		return ""
	}
	t, err := time.Parse("2006-01-02", value)
	if err != nil {
		return ""
	}
	return t.Format("02.01.2006")
}

func (s *Server) scheduleMonitors() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	s.claimMonitors()
	s.deliverPending()
	for {
		select {
		case <-s.root.Done():
			return
		case <-ticker.C:
			s.claimMonitors()
			s.deliverPending()
		}
	}
}

func (s *Server) claimMonitors() {
	profiles, err := s.store.ClaimDueProfiles(s.root, 20)
	if err != nil {
		s.log.Error("ошибка планировщика", "error", err)
		return
	}
	for _, p := range profiles {
		if _, err = s.createQueuedRun(s.root, &p.ID, "monitor_scheduled", profileSpec(p)); err != nil {
			s.log.Error("не удалось поставить мониторинг в очередь", "profile_id", p.ID, "error", err)
		}
	}
}

func (s *Server) queueNotifications(profileID, runID int64, items []database.Tender) error {
	p, err := s.store.ProfileByID(s.root, profileID)
	if err != nil {
		return err
	}
	channels := []string{}
	if p.WebhookURL != "" {
		channels = append(channels, "webhook")
	}
	if p.TelegramConfigured {
		channels = append(channels, "telegram")
	}
	if len(channels) == 0 {
		return nil
	}
	if p.NotificationMode == "per_item" {
		for _, item := range items {
			payload := notificationPayload{ProfileID: p.ID, ProfileName: p.Name, RunID: runID, FoundAt: time.Now().Format(time.RFC3339), Items: []database.Tender{item}}
			for _, channel := range channels {
				if err = s.store.CreateDelivery(s.root, p.ID, runID, channel, payload); err != nil {
					return err
				}
			}
		}
		return nil
	}
	payload := notificationPayload{ProfileID: p.ID, ProfileName: p.Name, RunID: runID, FoundAt: time.Now().Format(time.RFC3339), Items: items}
	for _, channel := range channels {
		if err = s.store.CreateDelivery(s.root, p.ID, runID, channel, payload); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) deliverPending() {
	deliveries, err := s.store.PendingDeliveries(s.root, 20)
	if err != nil {
		s.log.Error("не удалось прочитать уведомления", "error", err)
		return
	}
	for _, d := range deliveries {
		p, profileErr := s.store.ProfileByID(s.root, d.ProfileID)
		if profileErr != nil {
			_ = s.store.FinishDelivery(s.root, d.ID, profileErr)
			continue
		}
		var payload notificationPayload
		if e := json.Unmarshal(d.Payload, &payload); e != nil {
			_ = s.store.FinishDelivery(s.root, d.ID, e)
			continue
		}
		checked, e := s.store.RunMatches(s.root, d.RunID, payload.Items)
		if e != nil {
			_ = s.store.FinishDelivery(s.root, d.ID, e)
			continue
		}
		if len(checked) == 0 {
			_ = s.store.FinishDelivery(s.root, d.ID, nil)
			continue
		}
		payload.Items = checked
		d.Payload, _ = json.Marshal(payload)
		var sendErr error
		switch d.Channel {
		case "webhook":
			sendErr = s.sendWebhook(s.root, p.WebhookURL, d.Payload)
		case "telegram":
			token, tokenErr := openToken(s.cfg.Notifications.SecretKey, p.TelegramToken, p.TelegramNonce)
			if tokenErr != nil {
				sendErr = tokenErr
			} else {
				sendErr = s.sendTelegram(s.root, token, p.TelegramChatID, d.Payload)
			}
		}
		_ = s.store.FinishDelivery(s.root, d.ID, sendErr)
	}
}

func (s *Server) sendWebhook(ctx context.Context, target string, payload []byte) error {
	if !validWebhook(target) || target == "" {
		return errors.New("webhook URL не настроен")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook status %d", resp.StatusCode)
	}
	return nil
}

func (s *Server) sendTelegram(ctx context.Context, token, chatID string, payload []byte) error {
	var p notificationPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	message := telegramMessage(p)
	body, _ := json.Marshal(map[string]string{"chat_id": chatID, "text": message, "disable_web_page_preview": "true"})
	endpoint := "https://api.telegram.org/bot" + url.PathEscape(token) + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("Telegram status %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return nil
}

func telegramMessage(p notificationPayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Тендерный радар · %s\nНовых закупок: %d\n", p.ProfileName, len(p.Items))
	limit := len(p.Items)
	if limit > 20 {
		limit = 20
	}
	for i := 0; i < limit; i++ {
		item := p.Items[i]
		fmt.Fprintf(&b, "\n%d. %s\n%s", i+1, item.Title, item.URL)
	}
	if len(p.Items) > limit {
		fmt.Fprintf(&b, "\n\nИ ещё %d", len(p.Items)-limit)
	}
	message := b.String()
	r := []rune(message)
	if len(r) > 4000 {
		return string(r[:4000])
	}
	return message
}

func (s *Server) testNotification(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Channel        string `json:"channel"`
		WebhookURL     string `json:"webhook_url"`
		TelegramToken  string `json:"telegram_token"`
		TelegramChatID string `json:"telegram_chat_id"`
	}
	if decodeJSON(w, r, &req) != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный запрос"})
		return
	}
	payload, _ := json.Marshal(notificationPayload{ProfileName: "Проверка уведомлений", FoundAt: time.Now().Format(time.RFC3339), Items: []database.Tender{{Title: "Тестовое уведомление Тендерного радара", URL: "https://zakupki.gov.ru"}}})
	var err error
	switch req.Channel {
	case "webhook":
		err = s.sendWebhook(r.Context(), req.WebhookURL, payload)
	case "telegram":
		if req.TelegramToken == "" || req.TelegramChatID == "" {
			err = errors.New("укажите bot token и chat ID")
		} else {
			err = s.sendTelegram(r.Context(), req.TelegramToken, req.TelegramChatID, payload)
		}
	default:
		err = errors.New("неизвестный канал")
	}
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "sent"})
}
