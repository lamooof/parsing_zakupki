package eis

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"
	"time"
	"zakupki-parser/config"
)

type routeKey struct{}
type Pool struct {
	fileRoute atomic.Uint64
	*http.Transport
	routes func(context.Context) []string
	reject func(string)
}

func NewPool(routes func(context.Context) []string, reject func(string)) *Pool {
	t := HTTPClient(config.EIS{}).Transport.(*http.Transport)
	// Bound the proxy handshake as well as the TCP dial. Clear the deadline
	// once the connection is ready so large archives can keep streaming.
	dialer := net.Dialer{Timeout: 6 * time.Second}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, addr)
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
		}
		return conn, err
	}
	t.Proxy = func(r *http.Request) (*url.URL, error) {
		route, ok := r.Context().Value(routeKey{}).(*url.URL)
		if !ok {
			return nil, errors.New("маршрут к ЕИС не задан")
		}
		return route, nil
	}
	return &Pool{Transport: t, routes: routes, reject: reject}
}

// Probe shares the verified tunnel with subsequent requests. Never follow redirects here.
func (p *Pool) Probe(req *http.Request, route *url.URL) (*http.Response, error) {
	if req.URL.String() != endpoint+"?wsdl" {
		return nil, errors.New("недопустимый адрес WSDL")
	}
	return p.send(req, route)
}

func (p *Pool) send(req *http.Request, route *url.URL) (*http.Response, error) {
	ctx := httptrace.WithClientTrace(context.WithValue(req.Context(), routeKey{}, route), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { _ = info.Conn.SetDeadline(time.Time{}) },
	})
	return p.Transport.RoundTrip(req.WithContext(ctx))
}

func (p *Pool) RoundTrip(req *http.Request) (*http.Response, error) {
	if p.routes == nil || !eisURL(req.URL) {
		return nil, errors.New("недоступный маршрут ЕИС")
	}
	routes := p.routes(req.Context())
	if len(routes) == 0 {
		return nil, errors.New("нет доступных прокси ЕИС с проверенным TLS")
	}
	// Spread simultaneous file transfers across verified routes. HTTP
	// responses, including 429, always go back to the shared request limiter.
	start := 0
	if req.Method == http.MethodGet && req.URL.Hostname() == "zakupki.gov.ru" {
		start = int((p.fileRoute.Add(1) - 1) % uint64(len(routes)))
	}
	for i := 0; i < min(len(routes), 4); i++ {
		raw := routes[(start+i)%len(routes)]
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
		route, err := url.Parse(raw)
		if err != nil {
			return nil, err
		}
		attempt := req.Clone(req.Context())
		if i > 0 && req.Body != nil {
			if req.GetBody == nil {
				break
			}
			attempt.Body, err = req.GetBody()
			if err != nil {
				return nil, err
			}
		}
		resp, err := p.send(attempt, route)
		if err == nil {
			return resp, nil
		}
		if p.reject != nil && req.Context().Err() == nil {
			p.reject(raw)
		}
	}
	return nil, errors.New("ошибка подключения через прокси ЕИС")
}
