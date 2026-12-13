package web

import (
	"context"
	"errors"
	"sync"
	"time"

	"zakupki-parser/eis"
)

// A token rejection pauses both workers. Only a successful SOAP check clears it.
func (s *Server) syncEIS() {
	cfg := s.cfg.EIS
	client := eis.New(cfg)
	for s.root.Err() == nil && cfg.TokenError() == nil {
		_, err := client.Request(s.root, cfg.Regions[0], cfg.Types[0], time.Now().In(eis.Moscow).Format(time.DateOnly))
		s.recordEIS(err, true)
		if err == nil {
			ctx, cancel := context.WithCancel(s.root)
			var wg sync.WaitGroup
			for _, oldest := range []bool{false, true} {
				wg.Go(func() { s.syncEISDates(ctx, cancel, oldest) })
			}
			wg.Wait()
			cancel()
		}
		delay := 30 * time.Second
		if errors.Is(s.tokenError(), eis.ErrToken) {
			delay = 15 * time.Minute
		}
		select {
		case <-s.root.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (s *Server) recordEIS(err error, probe bool) {
	s.mu.Lock()
	if (probe && err == nil) || !errors.Is(s.eisErr, eis.ErrToken) {
		s.eisErr = err
	}
	s.mu.Unlock()
	if err != nil && s.root.Err() == nil {
		s.log.Warn("выгрузка ЕИС", "error", err)
	}
}

func (s *Server) syncEISDates(ctx context.Context, stop context.CancelFunc, oldest bool) {
	feed := eis.Feed{Config: s.cfg.EIS, Store: s.store, Log: s.log, OldestFirst: oldest}
	backoff := time.Second
	for ctx.Err() == nil && feed.Config.TokenError() == nil {
		work, err := feed.Step(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, eis.ErrToken) {
			stop()
			s.recordEIS(err, false)
			return
		}
		delay := 30 * time.Second
		if work || err != nil {
			s.recordEIS(err, false)
		}
		if eis.IsNetworkError(err) {
			delay = backoff
			backoff = min(30*time.Second, backoff*2)
		} else if work && err == nil {
			delay = 500 * time.Millisecond
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
