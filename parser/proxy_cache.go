package parser

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"zakupki-parser/config"
	"zakupki-parser/eis"
)

type proxyCache struct {
	sync.Mutex
	transport  *eis.Pool
	items      []string
	until      time.Time
	refreshing chan struct{}
}

var proxyCaches = struct {
	sync.Mutex
	entries map[string]*proxyCache
}{entries: map[string]*proxyCache{}}

func cacheFor(cfg config.Parser, plans bool) *proxyCache {
	key := fmt.Sprintf("%v|%v|%d|%d|%v|%t|%t", cfg.ProxySources, cfg.ProxySeeds, cfg.ProxyMaxCandidates, cfg.ProxyMaxWorking, cfg.ProxyCheckTimeout, cfg.IgnoreCertificateErrors, plans)
	proxyCaches.Lock()
	defer proxyCaches.Unlock()
	if proxyCaches.entries[key] == nil {
		proxyCaches.entries[key] = &proxyCache{}
	}
	return proxyCaches.entries[key]
}

func (p proxyPool) working(ctx context.Context) []string {
	cache := p.apiCache
	if cache == nil {
		cache = cacheFor(p.cfg, p.plans)
	}
	for {
		cache.Lock()
		items := append([]string(nil), cache.items...)
		if time.Now().Before(cache.until) {
			cache.Unlock()
			return items
		}
		if ready := cache.refreshing; ready != nil {
			cache.Unlock()
			if len(items) > 0 {
				return items
			}
			select {
			case <-ctx.Done():
				return nil
			case <-ready:
				continue
			}
		}
		cache.refreshing = make(chan struct{})
		cache.Unlock()
		if p.apiCache != nil && len(items) > 0 {
			// Keep verified routes available while we probe replacements.
			go func() {
				probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
				defer cancel()
				p.refresh(probe, cache, items)
			}()
			return items
		}
		return p.refresh(ctx, cache, items)
	}
}

func (p proxyPool) refresh(ctx context.Context, cache *proxyCache, previous []string) []string {
	fresh := p.probeWorking(ctx, previous)
	cache.Lock()
	defer cache.Unlock()
	if ctx.Err() == nil {
		if len(fresh) > 0 || p.apiCache == nil {
			cache.items = fresh
		}
		ttl := 5 * time.Minute
		if len(fresh) < p.cfg.ProxyMaxWorking {
			ttl = time.Minute
		}
		if len(fresh) == 0 {
			ttl = 30 * time.Second
		}
		cache.until = time.Now().Add(ttl)
	}
	close(cache.refreshing)
	cache.refreshing = nil
	return append([]string(nil), cache.items...)
}

func rejectProxy(cfg config.Parser, route string, plans bool) {
	if route == "" {
		return
	}
	cacheFor(cfg, plans).reject(route)
}

func (cache *proxyCache) reject(route string) {
	cache.Lock()
	defer cache.Unlock()
	for i, u := range cache.items {
		if u == route {
			cache.items = append(cache.items[:i], cache.items[i+1:]...)
			cache.until = minTime(cache.until, time.Now().Add(30*time.Second))
			if len(cache.items) <= 1 {
				cache.until = time.Time{}
			}
			break
		}
	}
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// MaintainProxyPool refreshes public sources even when no search is running.
func MaintainProxyPool(ctx context.Context, cfg config.Parser, log *slog.Logger) {
	if !cfg.ProxyEnabled {
		return
	}
	if log == nil {
		log = slog.Default()
	}
	pool := proxyPool{cfg: cfg, log: log}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		pool.working(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
