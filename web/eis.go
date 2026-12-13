package web

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"zakupki-parser/database"
	"zakupki-parser/eis"
	"zakupki-parser/parser"
)

func (s *Server) syncEIS() {
	cfg := s.cfg.EIS
	feed := eis.Feed{Config: cfg, Store: s.store, Log: s.log}
	// Verify the credential even when all batches are already up to date.
	check := true
	for s.root.Err() == nil && cfg.TokenError() == nil {
		var err error
		work := true
		if check {
			_, err = eis.New(cfg).Request(s.root, cfg.Regions[0], cfg.Types[0], time.Now().In(eis.Moscow).Format(time.DateOnly))
			check = err != nil
		} else {
			work, err = feed.Step(s.root)
		}
		delay := 250 * time.Millisecond
		if !work {
			delay = 30 * time.Second
		}
		s.mu.Lock()
		if err == nil && work || err != nil && !errors.Is(s.eisErr, eis.ErrToken) {
			s.eisErr = err
		}
		s.mu.Unlock()
		if err != nil && s.root.Err() == nil {
			s.log.Warn("выгрузка ЕИС", "error", err)
			delay = 30 * time.Second
			if errors.Is(err, eis.ErrToken) {
				check = true
				delay = 15 * time.Minute
			}
		}
		select {
		case <-s.root.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (s *Server) tokenError() error {
	if err := s.cfg.EIS.TokenError(); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if errors.Is(s.eisErr, eis.ErrToken) {
		return eis.ErrToken
	}
	return nil
}

func (s *Server) eisStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.EIS
	status := map[string]any{"expires_at": cfg.Expires, "from": cfg.From, "regions": len(cfg.Regions), "types": cfg.Types}
	w.Header().Set("Cache-Control", "no-store")
	if err := s.tokenError(); err != nil {
		status["error"] = err.Error()
		status["code"] = "eis_token_invalid"
		if cfg.Token == "" {
			status["code"] = "eis_token_missing"
		} else if cfg.TokenError() != nil {
			status["code"] = "eis_token_expired"
		}
		writeJSON(w, http.StatusServiceUnavailable, status)
		return
	}
	s.mu.RLock()
	if s.eisErr != nil {
		status["sync_error"] = s.eisErr.Error()
	}
	s.mu.RUnlock()
	have, total, err := s.store.EISCoverage(r.Context(), cfg.Regions, cfg.Types, cfg.From, time.Now().In(eis.Moscow).Format(time.DateOnly))
	if err != nil {
		status["sync_error"] = "Не удалось получить состояние индекса ЕИС"
	} else {
		status["completed"] = have
		status["total"] = total
	}
	writeJSON(w, 200, status)
}

func (s *Server) requireEIS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.tokenError() != nil {
			s.eisStatus(w, r)
			return
		}
		next(w, r)
	}
}

func (s *Server) searchEIS(run database.SearchRun, spec SearchSpec, observe func(database.Tender, int64, string)) (parser.Stats, error) {
	var stats parser.Stats
	cfg := s.cfg.EIS
	now := time.Now().In(eis.Moscow)
	from := now.AddDate(0, 0, -spec.MaxPublicationAgeDays).Format(time.DateOnly)
	today := now.Format(time.DateOnly)
	if spec.PublishDateFrom != "" {
		from = max(from, spec.PublishDateFrom)
	}
	to := today
	if spec.PublishDateTo != "" {
		to = min(to, spec.PublishDateTo)
	}
	if from > to {
		return stats, nil
	}
	start := max(from, cfg.From)
	have, total, err := s.store.EISCoverage(s.root, cfg.Regions, cfg.Kinds(false), start, to)
	if err != nil {
		return stats, err
	}
	if have == 0 {
		return stats, errors.New("для выбранного периода ещё нет выгруженных архивов ЕИС")
	}
	stats.Success = have
	limit := 0
	if run.ProfileID == nil {
		limit = min(spec.Depth, 1000) * 10
	}
	seen := map[string]bool{}
	for _, keyword := range spec.Keywords {
		rows, err := s.store.SearchEIS(s.root, cfg.Regions, cfg.Kinds(false), spec.Stages, keyword, start, to, limit)
		if err != nil {
			return stats, err
		}
		for _, row := range rows {
			number := row.Tender.PurchaseNumber
			if seen[number] {
				continue
			}
			t, fresh, err := s.store.SaveEISMatch(s.root, row)
			if err != nil {
				return stats, err
			}
			if t.ID == 0 {
				continue
			}
			seen[number] = true
			stats.Total++
			if fresh {
				stats.Inserted++
			} else {
				stats.Duplicates++
			}
			observe(t, t.ID, keyword)
		}
	}
	if have < total {
		stats.Failed = total - have
		return stats, fmt.Errorf("выгрузка ЕИС неполная: готово %d из %d выгрузок", have, total)
	}
	if spec.PublishDateFrom != "" && spec.PublishDateFrom < cfg.From {
		return stats, fmt.Errorf("архивы ЕИС настроены с %s, более ранние публикации могли не попасть в результаты", cfg.From)
	}
	return stats, nil
}
