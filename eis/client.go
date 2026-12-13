package eis

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"zakupki-parser/config"
	"zakupki-parser/deploy/certificates"
)

const endpoint = "https://int.zakupki.gov.ru/eis-integration/services/getDocsIP"
const tokenHeader = "individualPerson_token"
const archiveLimit = 128 << 20

type Client struct {
	http  *http.Client
	token string
}

var bindInterface func(*net.Dialer, string)

func New(cfg config.EIS) *Client {
	client := HTTPClient(cfg)
	client.Timeout = 6 * time.Minute
	return &Client{token: cfg.Token, http: client}
}

// HTTPClient never adds credentials to public attachment requests.
func HTTPClient(cfg config.EIS) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 60 * time.Second
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	roots.AppendCertsFromPEM(certificates.RussianRoot)
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	if cfg.Interface != "" && bindInterface != nil {
		dialer := net.Dialer{Timeout: 15 * time.Second}
		bindInterface(&dialer, cfg.Interface)
		transport.DialContext = dialer.DialContext
	}
	var rt http.RoundTripper = transport
	if cfg.Proxy == "pool" {
		rt = cfg.Pool
		if rt == nil {
			rt = &Pool{}
		}
	} else if cfg.Proxy != "" {
		u, _ := url.Parse(cfg.Proxy)
		transport.Proxy = http.ProxyURL(u)
	}
	return &http.Client{
		Transport: rt,
		Timeout:   90 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || !eisURL(req.URL) || req.Method != via[0].Method {
				return errors.New("недопустимое перенаправление ЕИС")
			}
			if via[0].Header.Get(tokenHeader) != "" {
				req.Header.Set(tokenHeader, cfg.Token)
			}
			return nil
		},
	}
}

func eisURL(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	return u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443") &&
		(host == "zakupki.gov.ru" || strings.HasSuffix(host, ".zakupki.gov.ru"))
}

type archiveRequest struct {
	XMLName xml.Name `xml:"soap:Envelope"`
	SOAP    string   `xml:"xmlns:soap,attr"`
	WSDL    string   `xml:"xmlns:ws,attr"`
	Token   string   `xml:"soap:Header>individualPerson_token"`
	ID      string   `xml:"soap:Body>ws:getDocsByOrgRegionRequest>index>id"`
	Created string   `xml:"soap:Body>ws:getDocsByOrgRegionRequest>index>createDateTime"`
	Mode    string   `xml:"soap:Body>ws:getDocsByOrgRegionRequest>index>mode"`
	Region  string   `xml:"soap:Body>ws:getDocsByOrgRegionRequest>selectionParams>orgRegion"`
	System  string   `xml:"soap:Body>ws:getDocsByOrgRegionRequest>selectionParams>subsystemType"`
	Type44  string   `xml:"soap:Body>ws:getDocsByOrgRegionRequest>selectionParams>documentType44,omitempty"`
	Type223 string   `xml:"soap:Body>ws:getDocsByOrgRegionRequest>selectionParams>documentType223,omitempty"`
	Date    string   `xml:"soap:Body>ws:getDocsByOrgRegionRequest>selectionParams>periodInfo>exactDate"`
}

func (c *Client) Request(ctx context.Context, region, kind, date string) ([]string, error) {
	msg := archiveRequest{
		SOAP: "http://schemas.xmlsoap.org/soap/envelope/",
		WSDL: "http://zakupki.gov.ru/fz44/get-docs-ip/ws", Token: c.token,
		Created: time.Now().In(Moscow).Format("2006-01-02T15:04:05"), Mode: "PROD", Region: region, Date: date,
	}
	// The index schema requires an RFC 4122 UUID.
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	msg.ID = fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	law, doc, _ := strings.Cut(kind, ":")
	if law == "44" {
		msg.System, msg.Type44 = "PRIZ", doc
		if kind == config.PlanType {
			msg.System = "RPGZ"
		}
	} else {
		msg.System, msg.Type223 = "RI223", doc
		if config.IsPlan(kind) {
			msg.System = "RPZ223"
		}
	}
	body, err := xml.Marshal(msg)
	if err != nil {
		return nil, errors.New("не удалось сформировать запрос getDocsIP")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")
	req.Header.Set(tokenHeader, c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, networkError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, ErrToken
	}
	var reply struct {
		Data struct {
			URLs  []string `xml:"archiveUrl"`
			Empty bool     `xml:"noData"`
			Error *struct {
				Code    int    `xml:"code"`
				Message string `xml:"message"`
			} `xml:"errorInfo"`
		} `xml:"Body>getDocsByOrgRegionResponse>dataInfo"`
		Fault string `xml:"Body>Fault>faultstring"`
	}
	err = xml.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&reply)
	data := reply.Data
	if problem := data.Error; problem != nil {
		if problem.Code == 5 || tokenFailure(problem.Message) {
			return nil, ErrToken
		}
		return nil, fmt.Errorf("getDocsIP: ошибка ЕИС %d", problem.Code)
	}
	if tokenFailure(reply.Fault) {
		return nil, ErrToken
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("getDocsIP: HTTP %d", resp.StatusCode)
	}
	if err != nil || reply.Fault != "" || data.Empty == (len(data.URLs) > 0) {
		return nil, errors.New("некорректный ответ getDocsIP")
	}
	for i, raw := range data.URLs {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || !eisURL(u) {
			return nil, errors.New("недопустимая ссылка на архив ЕИС")
		}
		data.URLs[i] = u.String()
	}
	return data.URLs, nil
}

var ErrToken = errors.New("ЕИС отклонила токен. Обновите токен и дату окончания действия")

func tokenFailure(message string) bool {
	text := strings.ToLower(message)
	if strings.Contains(text, "лимит") || strings.Contains(text, "превышен") || strings.Contains(text, "квот") {
		return false
	}
	return strings.Contains(text, "токен") || strings.Contains(text, "token")
}

func (c *Client) Download(ctx context.Context, archive string) ([]byte, error) {
	u, err := url.Parse(archive)
	if err != nil || !eisURL(u) {
		return nil, errors.New("недопустимая ссылка на архив ЕИС")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("недопустимый запрос архива ЕИС")
	}
	req.Header.Set(tokenHeader, c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, networkError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, ErrToken
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("архив ЕИС: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, archiveLimit+1))
	if err != nil {
		return nil, networkError(err)
	}
	if len(body) < 8192 && !bytes.HasPrefix(body, []byte("PK")) && tokenFailure(string(body)) {
		return nil, ErrToken
	}
	if len(body) > archiveLimit {
		return nil, errors.New("архив ЕИС превышает 128 МиБ")
	}
	return body, nil
}

var errConnect = errors.New("ошибка подключения к ЕИС")
var errTimeout = errors.New("таймаут подключения или ответа ЕИС")

func IsNetworkError(err error) bool {
	return errors.Is(err, errConnect) || errors.Is(err, errTimeout)
}

func networkError(err error) error {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return errTimeout
	}
	return errConnect
}
