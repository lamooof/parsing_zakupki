package parser

import (
	"context"
	"time"
)

type httpRevolver struct {
	scraper *Scraper
	parent  context.Context
	routes  []string
	index   int
	ctx     context.Context
	cancel  context.CancelFunc
}

func newHTTPRevolver(parent context.Context, scraper *Scraper, proxies []string) *httpRevolver {
	routes := append(append([]string(nil), proxies...), "")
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
