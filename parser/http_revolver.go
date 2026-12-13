package parser

import (
	"context"
	"math/rand/v2"
	"time"
)

type httpRevolver struct {
	scraper *Scraper
	parent  context.Context
	routes  []string
	index   int
	ctx     context.Context
	cancel  context.CancelFunc
	plans   bool
}

func newHTTPRevolver(parent context.Context, scraper *Scraper, proxies []string, allowDirect bool) *httpRevolver {
	routes := append([]string(nil), proxies...)
	rand.Shuffle(len(routes), func(i, j int) { routes[i], routes[j] = routes[j], routes[i] })
	// A larger pool must not multiply the duration of a single failed operation.
	routes = routes[:min(len(routes), max(1, scraper.cfg.Parser.MaxRetries))]
	if allowDirect {
		routes = append(routes, "")
	}
	return &httpRevolver{scraper: scraper, parent: parent, routes: routes}
}

func (r *httpRevolver) label() string {
	if r.routes[r.index] == "" {
		return "direct"
	}
	return r.routes[r.index]
}

func (r *httpRevolver) start() error {
	r.close()
	proxyURL := r.routes[r.index]
	client, err := newHTTPClient(proxyURL, 60*time.Second, r.scraper.cfg.Parser.IgnoreCertificateErrors)
	if err != nil {
		return err
	}
	r.ctx, r.cancel = context.WithCancel(r.parent)
	r.scraper.http = client
	r.scraper.log.Info("HTTP-маршрут выбран", "route", r.label())
	return nil
}

func (r *httpRevolver) advance() {
	rejectProxy(r.scraper.cfg.Parser, r.routes[r.index], r.plans)
	r.index = (r.index + 1) % len(r.routes)
	r.close()
}

func (r *httpRevolver) close() {
	if r.cancel != nil {
		r.scraper.http.CloseIdleConnections()
		r.cancel()
		r.cancel = nil
		r.ctx = nil
	}
}
