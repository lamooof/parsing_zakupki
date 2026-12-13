package parser

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"zakupki-parser/config"
	"zakupki-parser/eis"
)

func ConfigureEISPool(cfg *config.Config, log *slog.Logger) {
	if cfg.EIS.Proxy != "pool" {
		return
	}
	pool := proxyPool{cfg: cfg.Parser, log: log, apiCache: &proxyCache{}}
	pool.apiCache.transport = eis.NewPool(pool.working, pool.apiCache.reject)
	cfg.EIS.Pool = pool.apiCache.transport
}

func (cache *proxyCache) checkEISProxy(ctx context.Context, route string, timeout time.Duration) error {
	u, err := url.Parse(route)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(u.Hostname())
	ip = ip.Unmap()
	if err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return errors.New("непубличный прокси")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://int.zakupki.gov.ru/eis-integration/services/getDocsIP?wsdl", nil)
	if err != nil {
		return err
	}
	resp, err := cache.transport.Probe(req, u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil || resp.StatusCode != 200 || !strings.Contains(string(data), "getDocsByOrgRegionRequest") {
		return errors.New("недоступен WSDL ЕИС")
	}
	return nil
}
