package parser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var defaultProxySeeds = []string{
	"socks5://109.194.199.198:10808",
	"socks5://213.139.210.13:1088",
}
var defaultProxySources = []string{
	"https://api.proxyscrape.com/v4/free-proxy-list/get?request=display_proxies&protocol=socks5&proxy_format=protocolipport&format=text&timeout=10000&country=RU",
	"https://api.proxyscrape.com/v4/free-proxy-list/get?request=display_proxies&protocol=http&proxy_format=protocolipport&format=text&timeout=10000&country=RU",
	"https://proxycheck.app/free-proxies/ru/socks5",
	"https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/countries/RU/data.txt",
	"https://raw.githubusercontent.com/monosans/proxy-list/main/proxies.json",
}
var proxyPattern = regexp.MustCompile(`(?i)(?:socks5|https?)://[0-9a-f:.]+:[0-9]{1,5}`)

func sourceProxies(body []byte) []string {
	if strings.HasPrefix(strings.TrimSpace(string(body)), "[") {
		var rows []struct {
			Protocol, Host     string
			Port               int
			Username, Password *string
			Geolocation        struct {
				Country struct {
					ISOCode string `json:"iso_code"`
				}
			}
		}
		if json.Unmarshal(body, &rows) == nil {
			var out []string
			for _, row := range rows {
				if row.Geolocation.Country.ISOCode == "RU" && row.Username == nil && row.Password == nil {
					out = append(out, row.Protocol+"://"+net.JoinHostPort(row.Host, strconv.Itoa(row.Port)))
				}
			}
			return out
		}
	}
	return proxyPattern.FindAllString(string(body), -1)
}

func (p proxyPool) candidates(ctx context.Context, previous []string) []string {
	seeds, sources := p.cfg.ProxySeeds, p.cfg.ProxySources
	if len(seeds) == 0 {
		seeds = defaultProxySeeds
	}
	if len(sources) == 0 {
		sources = defaultProxySources
	}
	lists := make([][]string, len(sources))
	client := &http.Client{Timeout: p.cfg.ProxyCheckTimeout}
	var wg sync.WaitGroup
	for i, source := range sources {
		wg.Add(1)
		go func(i int, source string) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
			if err == nil {
				var resp *http.Response
				resp, err = client.Do(req)
				if err == nil {
					defer resp.Body.Close()
					if resp.StatusCode != http.StatusOK {
						err = fmt.Errorf("HTTP %d", resp.StatusCode)
					} else {
						var body []byte
						body, err = io.ReadAll(io.LimitReader(resp.Body, 2<<20))
						if err == nil {
							lists[i] = sourceProxies(body)
						}
					}
				}
			}
			if err != nil {
				p.log.Warn("не удалось обновить список прокси", "source", source, "error", err)
			} else {
				p.log.Info("источник прокси обновлён", "source", source, "candidates", len(lists[i]))
			}
		}(i, source)
	}
	wg.Wait()
	all := append(append([]string(nil), previous...), seeds...)
	// Interleave sources so the first provider cannot consume the entire limit.
	for i, more := 0, true; more; i++ {
		more = false
		for _, list := range lists {
			if i < len(list) {
				all = append(all, list[i])
				more = true
			}
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, p.cfg.ProxyMaxCandidates)
	for _, raw := range all {
		u := normalizeProxy(raw)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
		if len(out) >= p.cfg.ProxyMaxCandidates {
			break
		}
	}
	return out
}
