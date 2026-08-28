package parser

import (
	"context"
	"fmt"
	"time"

	"github.com/chromedp/chromedp"
)

type browserRevolver struct {
	scraper *Scraper
	parent  context.Context
	routes  []string
	index   int
	ctx     context.Context
	cancel  context.CancelFunc
}

func newBrowserRevolver(parent context.Context, scraper *Scraper, proxies []string) *browserRevolver {
	routes := append(append([]string(nil), proxies...), "")
	return &browserRevolver{scraper: scraper, parent: parent, routes: routes}
}

func (r *browserRevolver) label() string {
	if r.routes[r.index] == "" {
		return "direct"
	}
	return r.routes[r.index]
}

func (r *browserRevolver) start() error {
	r.close()
	proxyURL := r.routes[r.index]
	client, err := newHTTPClient(proxyURL, 60*time.Second, r.scraper.cfg.Parser.IgnoreCertificateErrors)
	if err != nil {
		return err
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", r.scraper.cfg.Parser.Headless),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.UserAgent("Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/128 Safari/537.36"),
	)
	if proxyURL != "" {
		opts = append(opts, chromedp.ProxyServer(proxyURL))
	}
	if r.scraper.cfg.Parser.IgnoreCertificateErrors {
		opts = append(opts, chromedp.Flag("ignore-certificate-errors", true))
	}
	if path := r.scraper.cfg.Parser.BrowserPath; path != "" {
		opts = append(opts, chromedp.ExecPath(path))
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(r.parent, opts...)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	if err := chromedp.Run(ctx); err != nil {
		cancelCtx()
		cancelAlloc()
		return fmt.Errorf("start Chrome through %s: %w", r.label(), err)
	}
	r.ctx = ctx
	r.cancel = func() { cancelCtx(); cancelAlloc() }
	r.scraper.http = client
	r.scraper.log.Info("браузерный маршрут выбран", "route", r.label())
	return nil
}

func (r *browserRevolver) advance() {
	r.index = (r.index + 1) % len(r.routes)
	r.close()
}

func (r *browserRevolver) close() {
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
		r.ctx = nil
	}
}
