package parser

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	xproxy "golang.org/x/net/proxy"
	"zakupki-parser/config"
)

const proxyProbeURL = "https://zakupki.gov.ru/epz/order/extendedsearch/results.html?searchString=LLM&pageNumber=1&recordsPerPage=_10"

var (
	defaultProxySeeds = []string{
		"socks5://185.49.110.155:1080",
		"socks5://45.12.18.106:1080",
		"socks5://213.110.227.154:2080",
		"socks5://185.179.188.54:1080",
		"socks5://212.46.215.90:1080",
	}
	defaultProxySources = []string{
		"https://api.proxyscrape.com/v4/free-proxy-list/get?request=display_proxies&protocol=socks5&proxy_format=protocolipport&format=text&timeout=10000&country=RU",
		"https://proxycheck.app/free-proxies/ru/socks5",
	}
	proxyPattern = regexp.MustCompile(`(?i)(?:socks5|https?)://[0-9a-f:.]+:[0-9]{1,5}`)
)

type proxyPool struct {
	cfg config.Parser
	log *slog.Logger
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

func (p proxyPool) candidates(ctx context.Context) []string {
	seeds, sources := p.cfg.ProxySeeds, p.cfg.ProxySources
	if len(seeds) == 0 {
		seeds = defaultProxySeeds
	}
	if len(sources) == 0 {
		sources = defaultProxySources
	}
	all := append([]string(nil), seeds...)
	client := &http.Client{Timeout: p.cfg.ProxyCheckTimeout}
	for _, source := range sources {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		resp, err := client.Do(req)
		if err != nil {
			p.log.Warn("не удалось обновить список прокси", "source", source, "error", err)
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		resp.Body.Close()
		if readErr == nil && resp.StatusCode == http.StatusOK {
			all = append(all, proxyPattern.FindAllString(string(body), -1)...)
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, p.cfg.ProxyMaxCandidates)
	for _, raw := range all {
		proxyURL := normalizeProxy(raw)
		if proxyURL == "" || seen[proxyURL] {
			continue
		}
		seen[proxyURL] = true
		out = append(out, proxyURL)
		if len(out) >= p.cfg.ProxyMaxCandidates {
			break
		}
	}
	return out
}

func (p proxyPool) check(ctx context.Context, proxyURL string) error {
	client, err := newHTTPClient(proxyURL, p.cfg.ProxyCheckTimeout, p.cfg.IgnoreCertificateErrors)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	scraper := &Scraper{cfg: config.Config{Parser: p.cfg}, http: client}
	markup, _, err := scraper.pageHTML(ctx, proxyProbeURL)
	if err != nil {
		return err
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		return err
	}
	if doc.Find(".registry-entry__form").Length() == 0 && !confirmedEmptySearch(doc) {
		return fmt.Errorf("ЕИС не вернула поисковую выдачу")
	}
	return nil
}

func (p proxyPool) probeWorking(ctx context.Context) []string {
	candidates := p.candidates(ctx)
	if len(candidates) == 0 {
		return nil
	}
	checkCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan string, len(candidates))
	sem := make(chan struct{}, 10)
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

var workingProxyCache struct {
	sync.Mutex
	key   string
	until time.Time
	items []string
}

func (p proxyPool) working(ctx context.Context) []string {
	key := fmt.Sprintf("%v|%v|%d|%d|%v|%t", p.cfg.ProxySources, p.cfg.ProxySeeds, p.cfg.ProxyMaxCandidates, p.cfg.ProxyMaxWorking, p.cfg.ProxyCheckTimeout, p.cfg.IgnoreCertificateErrors)
	workingProxyCache.Lock()
	defer workingProxyCache.Unlock()
	if workingProxyCache.key == key && time.Now().Before(workingProxyCache.until) {
		return append([]string(nil), workingProxyCache.items...)
	}
	items := p.probeWorking(ctx)
	ttl := 5 * time.Minute
	if len(items) == 0 {
		ttl = 30 * time.Second
	}
	workingProxyCache.key = key
	workingProxyCache.items = items
	workingProxyCache.until = time.Now().Add(ttl)
	return append([]string(nil), items...)
}
