package config

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Search struct {
	BaseURL, SearchString, Morphology, SearchFilter, SortBy, SortDirection string
	RecordsPerPage, FZ44, FZ223, AF, CA, PC, PA                            string
	PublishDateFrom, PublishDateTo                                         string
	CurrencyIDGeneral, ShowLotsInfoHidden                                  string
}

type Notifications struct {
	SecretKey []byte
}

type Auth struct {
	PublicURL         string
	TrustedProxies    []netip.Prefix
	Enabled           bool
	BootstrapEmail    string
	BootstrapPassword string
	CookieSecure      bool
	SessionTTL        time.Duration
}

type Storage struct {
	Endpoint, Region, AccessKey, SecretKey, Bucket string
	UseSSL                                         bool
}

type Selectors struct {
	SearchResults, RegistryEntry, PurchaseNumber, Title, Customer string
	Price, PublishDate, Status, Link, LinkAttribute, URLPrefix    string
}

type Parser struct {
	MaxPages, StartPage, MaxRetries             int
	ProxyMaxCandidates, ProxyMaxWorking         int
	PageLoadTimeout, SelectorWaitTimeout        time.Duration
	ProxyCheckTimeout                           time.Duration
	DelayBetweenPagesMin                        time.Duration
	DelayBetweenPagesMax                        time.Duration
	RetryDelay                                  time.Duration
	Headless                                    bool
	BrowserPath, DatabaseURL, LogLevel, LogFile string
	HTTPAddr                                    string
	ParseFullPages, DownloadDocuments           bool
	ProxyEnabled                                bool
	IgnoreCertificateErrors                     bool
	ProxySources, ProxySeeds                    []string
	FullPageDelayMin, FullPageDelayMax          time.Duration
	DocumentsBaseDir                            string
}

type Config struct {
	Search        Search
	Selectors     Selectors
	Parser        Parser
	EIS           EIS
	Notifications Notifications
	Auth          Auth
	Storage       Storage
}

func Default() Config {
	return Config{
		Search: Search{
			BaseURL: "https://zakupki.gov.ru/epz/order/extendedsearch/results.html", SearchString: "разработка программного",
			Morphology: "on", SearchFilter: "Дата размещения", SortBy: "UPDATE_DATE", SortDirection: "false",
			RecordsPerPage: "_10", FZ44: "on", FZ223: "on", AF: "on", CA: "on", PC: "on", PA: "on",
			CurrencyIDGeneral: "-1", ShowLotsInfoHidden: "false",
		},
		Selectors: Selectors{
			SearchResults: ".search-results", RegistryEntry: ".registry-entry__form, .registry-entry",
			PurchaseNumber: ".registry-entry__header-mid__number", Title: ".registry-entry__body-value, .registry-entry__header-top__title",
			Customer: ".customer-name, .customer, .registry-entry__customer", Price: ".price-block__value",
			PublishDate: ".data-block__value, .date, .publish-date", Status: ".registry-entry__status, .status",
			Link: "a", LinkAttribute: "href", URLPrefix: "https://zakupki.gov.ru",
		},
		Parser: Parser{
			MaxPages: 10, StartPage: 1, MaxRetries: 5, PageLoadTimeout: 120 * time.Second,
			ProxyMaxCandidates: 200, ProxyMaxWorking: 25, ProxyCheckTimeout: 10 * time.Second,
			SelectorWaitTimeout: 60 * time.Second, DelayBetweenPagesMin: 2 * time.Second,
			DelayBetweenPagesMax: 5 * time.Second, RetryDelay: 5 * time.Second, Headless: true,
			DatabaseURL: "postgres://zakupki:zakupki@localhost:5432/zakupki?sslmode=disable", HTTPAddr: ":8080", LogLevel: "INFO", LogFile: "parser.log", ParseFullPages: true,
			DownloadDocuments: true, FullPageDelayMin: 2 * time.Second, FullPageDelayMax: 5 * time.Second,
			DocumentsBaseDir: "tender_documents",
		},
		Auth:    Auth{SessionTTL: 90 * 24 * time.Hour, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}},
		Storage: Storage{Bucket: "tender-documents"},
	}
}

// Load reads .env when present and then applies process environment variables.
func Load() (Config, error) {
	vals := map[string]string{}
	if f, err := os.Open(".env"); err == nil {
		defer f.Close()
		s := bufio.NewScanner(f)
		for s.Scan() {
			line := strings.TrimSpace(s.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if k, v, ok := strings.Cut(line, "="); ok {
				vals[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
		if err := s.Err(); err != nil {
			return Config{}, err
		}
	}
	get := func(k string) string {
		if v, ok := os.LookupEnv(k); ok {
			return v
		}
		return vals[k]
	}
	c := Default()
	if v := get("ZAKUPKI_SEARCH_STRING"); v != "" {
		c.Search.SearchString = v
	}
	if v := get("ZAKUPKI_MAX_PAGES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return c, err
		}
		c.Parser.MaxPages = n
	}
	if v := get("DATABASE_URL"); v != "" {
		c.Parser.DatabaseURL = v
	}
	if v := get("HTTP_ADDR"); v != "" {
		c.Parser.HTTPAddr = v
	}
	if v := get("ZAKUPKI_HEADLESS"); v != "" {
		c.Parser.Headless = parseBool(v)
	}
	if v := get("ZAKUPKI_LOG_LEVEL"); v != "" {
		c.Parser.LogLevel = strings.ToUpper(v)
	}
	if v := get("ZAKUPKI_BROWSER_PATH"); v != "" {
		c.Parser.BrowserPath = v
	}
	if v := get("ZAKUPKI_PARSE_FULL_PAGES"); v != "" {
		c.Parser.ParseFullPages = parseBool(v)
	}
	if v := get("ZAKUPKI_DOWNLOAD_DOCUMENTS"); v != "" {
		c.Parser.DownloadDocuments = parseBool(v)
	}
	if v := get("ZAKUPKI_IGNORE_CERT_ERRORS"); v != "" {
		c.Parser.IgnoreCertificateErrors = parseBool(v)
	}
	if v := get("ZAKUPKI_PROXY_ENABLED"); v != "" {
		c.Parser.ProxyEnabled = parseBool(v)
	}
	c.Parser.ProxySources = splitList(get("ZAKUPKI_PROXY_SOURCES"))
	c.Parser.ProxySeeds = splitList(get("ZAKUPKI_PROXY_SEEDS"))
	if v := get("ZAKUPKI_DOCUMENTS_DIR"); v != "" {
		c.Parser.DocumentsBaseDir = v
	}
	if v := get("MONITOR_SECRET_KEY"); v != "" {
		key, err := base64.StdEncoding.DecodeString(v)
		if err != nil || len(key) != 32 {
			return c, fmt.Errorf("MONITOR_SECRET_KEY must be base64 for exactly 32 bytes")
		}
		c.Notifications.SecretKey = key
	}
	if v := get("AUTH_ENABLED"); v != "" {
		c.Auth.Enabled = parseBool(v)
	}
	c.Auth.PublicURL = strings.TrimRight(strings.TrimSpace(get("AUTH_PUBLIC_URL")), "/")
	if c.Auth.PublicURL != "" {
		u, err := url.Parse(c.Auth.PublicURL)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
			return c, fmt.Errorf("AUTH_PUBLIC_URL must be an HTTPS origin (HTTP allowed on localhost)")
		}
	}

	if raw := get("AUTH_TRUSTED_PROXY_CIDRS"); raw != "" {
		c.Auth.TrustedProxies = nil
		for _, value := range strings.Split(raw, ",") {
			prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
			if err != nil {
				return c, fmt.Errorf("AUTH_TRUSTED_PROXY_CIDRS: %w", err)
			}
			c.Auth.TrustedProxies = append(c.Auth.TrustedProxies, prefix)
		}
	}
	c.Auth.BootstrapEmail = strings.ToLower(strings.TrimSpace(get("AUTH_EMAIL")))
	c.Auth.BootstrapPassword = get("AUTH_PASSWORD")
	if c.Auth.Enabled && (c.Auth.BootstrapEmail == "" || c.Auth.BootstrapPassword == "") {
		return c, fmt.Errorf("AUTH_EMAIL and AUTH_PASSWORD are required when AUTH_ENABLED=true")
	}
	if v := get("AUTH_COOKIE_SECURE"); v != "" {
		c.Auth.CookieSecure = parseBool(v)
	}
	if v := get("AUTH_SESSION_HOURS"); v != "" {
		hours, err := strconv.Atoi(v)
		if err != nil || hours < 1 {
			return c, fmt.Errorf("AUTH_SESSION_HOURS must be a positive integer")
		}
		c.Auth.SessionTTL = time.Duration(hours) * time.Hour
	}
	c.Storage.Endpoint = strings.TrimSpace(get("S3_ENDPOINT"))
	c.Storage.Region = strings.TrimSpace(get("S3_REGION"))
	c.Storage.AccessKey = get("S3_ACCESS_KEY")
	c.Storage.SecretKey = get("S3_SECRET_KEY")
	if v := strings.TrimSpace(get("S3_BUCKET")); v != "" {
		c.Storage.Bucket = v
	}
	if v := get("S3_USE_SSL"); v != "" {
		c.Storage.UseSSL = parseBool(v)
	}
	if c.Storage.Endpoint != "" && (c.Storage.AccessKey == "" || c.Storage.SecretKey == "") {
		return c, fmt.Errorf("S3_ACCESS_KEY and S3_SECRET_KEY are required when S3_ENDPOINT is set")
	}
	for key, target := range map[string]*time.Duration{
		"ZAKUPKI_DELAY_MIN": &c.Parser.DelayBetweenPagesMin, "ZAKUPKI_DELAY_MAX": &c.Parser.DelayBetweenPagesMax,
		"ZAKUPKI_FULL_PAGE_DELAY_MIN": &c.Parser.FullPageDelayMin, "ZAKUPKI_FULL_PAGE_DELAY_MAX": &c.Parser.FullPageDelayMax,
		"ZAKUPKI_RETRY_DELAY": &c.Parser.RetryDelay,
	} {
		if v := get(key); v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return c, err
			}
			*target = time.Duration(f * float64(time.Second))
		}
	}
	if v := get("ZAKUPKI_MAX_RETRIES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return c, err
		}
		c.Parser.MaxRetries = n
	}
	if v := get("ZAKUPKI_PAGE_TIMEOUT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return c, err
		}
		c.Parser.PageLoadTimeout = time.Duration(n) * time.Millisecond
	}
	if v := get("ZAKUPKI_PROXY_CHECK_TIMEOUT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1000 {
			return c, fmt.Errorf("ZAKUPKI_PROXY_CHECK_TIMEOUT must be at least 1000 ms")
		}
		c.Parser.ProxyCheckTimeout = time.Duration(n) * time.Millisecond
	}
	for key, target := range map[string]*int{
		"ZAKUPKI_PROXY_MAX_CANDIDATES": &c.Parser.ProxyMaxCandidates,
		"ZAKUPKI_PROXY_MAX_WORKING":    &c.Parser.ProxyMaxWorking,
	} {
		if v := get(key); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return c, fmt.Errorf("%s must be a positive integer", key)
			}
			*target = n
		}
	}
	eis, err := loadEIS(get)
	c.EIS = eis
	return c, err
}

func splitList(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' || r == '\n' })
}

func parseBool(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	return v == "true" || v == "1" || v == "yes" || v == "on"
}
