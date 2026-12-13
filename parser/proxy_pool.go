package parser

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	xproxy "golang.org/x/net/proxy"
	"zakupki-parser/config"
)

const proxyProbeURL = "https://zakupki.gov.ru/epz/order/extendedsearch/results.html?searchString=LLM&pageNumber=1&recordsPerPage=_10"

type proxyPool struct {
	cfg      config.Parser
	log      *slog.Logger
	plans    bool
	apiCache *proxyCache
}

func newHTTPClient(proxyURL string, timeout time.Duration, insecure bool) (*http.Client, error) {
	transport := &http.Transport{TLSHandshakeTimeout: timeout, DialContext: (&net.Dialer{Timeout: min(timeout, 10*time.Second)}).DialContext}
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure} //nolint:gosec
	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil {
			return nil, err
		}
		switch u.Scheme {
		case "http", "https":
			transport.Proxy = http.ProxyURL(u)
		case "socks5":
			dialer, err := xproxy.SOCKS5("tcp", u.Host, nil, &net.Dialer{Timeout: timeout})
			if err != nil {
				return nil, err
			}
			transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				if d, ok := dialer.(xproxy.ContextDialer); ok {
					return d.DialContext(ctx, network, address)
				}
				return dialer.Dial(network, address)
			}
		default:
			return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
		}
	}
	jar, _ := cookiejar.New(nil)
	return &http.Client{Timeout: timeout, Transport: transport, Jar: jar}, nil
}

func normalizeProxy(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") {
		return ""
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || net.ParseIP(host) == nil {
		return ""
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + net.JoinHostPort(host, port)
}

func (p proxyPool) check(ctx context.Context, proxyURL string) error {
	if p.apiCache != nil {
		return p.apiCache.checkEISProxy(ctx, proxyURL, p.cfg.ProxyCheckTimeout)
	}
	client, err := newHTTPClient(proxyURL, p.cfg.ProxyCheckTimeout, p.cfg.IgnoreCertificateErrors)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	scraper := &Scraper{cfg: config.Config{Parser: p.cfg}, http: client}
	target, selector := proxyProbeURL, ".registry-entry__form"
	if p.plans {
		target = "https://zakupki.gov.ru/epz/orderplan/search/results.html?searchType=true&fz44=on&pageNumber=1&recordsPerPage=_10"
		selector = planResult
	}
	markup, _, err := scraper.pageHTML(ctx, target)
	if err != nil {
		return err
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		return err
	}
	if doc.Find(selector).Length() == 0 && !confirmedEmptySearch(doc) {
		return fmt.Errorf("ЕИС не вернула поисковую выдачу")
	}
	return nil
}

func (p proxyPool) probeWorking(ctx context.Context, previous []string) []string {
	candidates := p.candidates(ctx, previous)
	if len(candidates) == 0 {
		return nil
	}
	checkCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan string, len(candidates))
	sem := make(chan struct{}, 20)
	var wg sync.WaitGroup
	for _, proxyURL := range candidates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-checkCtx.Done():
				return
			}
			defer func() { <-sem }()
			if p.check(checkCtx, proxyURL) == nil {
				results <- proxyURL
			}
		}()
	}
	go func() { wg.Wait(); close(results) }()
	working := make([]string, 0, p.cfg.ProxyMaxWorking)
	for proxyURL := range results {
		if len(working) < p.cfg.ProxyMaxWorking {
			working = append(working, proxyURL)
			p.log.Info("прокси прошёл проверку ЕИС", "proxy", proxyURL)
		}
		if len(working) == p.cfg.ProxyMaxWorking {
			cancel()
		}
	}
	p.log.Info("проверка прокси завершена", "candidates", len(candidates), "working", len(working))
	return working
}
