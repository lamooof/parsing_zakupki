package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"zakupki-parser/database"
)

type identityKey struct{}
type identity struct {
	User  database.User
	Token bool
}

func principal(r *http.Request) (identity, bool) {
	v, ok := r.Context().Value(identityKey{}).(identity)
	return v, ok
}
func withIdentity(r *http.Request, u database.User, token bool) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), identityKey{}, identity{u, token}))
}
func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Server) csrfToken(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie("tender_csrf"); err == nil {
		if decoded, err := base64.RawURLEncoding.DecodeString(c.Value); err == nil && len(decoded) == 32 {
			return c.Value
		}
	}
	token := randomToken()
	http.SetCookie(w, &http.Cookie{Name: "tender_csrf", Value: token, Path: "/", Secure: s.cfg.Auth.CookieSecure, SameSite: http.SameSiteStrictMode})
	return token
}
func (s *Server) safeBrowserMutation(r *http.Request) bool {
	if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" {
		return true
	}
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	cookie, err := r.Cookie("tender_csrf")
	if err != nil {
		return false
	}
	token := r.Header.Get("X-CSRF-Token")
	if token == "" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		r.Body = http.MaxBytesReader(nil, r.Body, 16<<10)
		if r.ParseForm() != nil {
			return false
		}
		token = r.PostFormValue("csrf")
	}
	return token != "" && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(token)) == 1
}
func (s *Server) admin(w http.ResponseWriter, r *http.Request) bool {
	p, ok := principal(r)
	if !ok || p.User.Role != "admin" {
		writeJSON(w, 403, map[string]string{"error": "Требуются права администратора"})
		return false
	}
	return true
}

// Trust X-Real-IP only from configured reverse proxies. Other connections use the socket address.
type attempt struct {
	Count int
	Until time.Time
}
type attemptLimiter struct {
	mu    sync.Mutex
	items map[string]attempt
}

func (l *attemptLimiter) allow(r *http.Request, trustedProxy bool) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.items == nil {
		l.items = map[string]attempt{}
	}
	for key, v := range l.items {
		if now.After(v.Until) {
			delete(l.items, key)
		}
	}
	if trustedProxy {
		if real := net.ParseIP(r.Header.Get("X-Real-IP")); real != nil {
			host = real.String()
		}
	}
	host = r.URL.Path + ":" + host
	if len(l.items) >= 10000 {
		return false
	}
	a := l.items[host]
	if a.Until.IsZero() {
		a.Until = now.Add(10 * time.Minute)
	}
	a.Count++
	l.items[host] = a
	limit := 30
	if r.URL.Path == "/oauth/token" {
		limit = 120
	}
	return a.Count <= limit
}
func (s *Server) allowAttempt(w http.ResponseWriter, r *http.Request) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	address, _ := netip.ParseAddr(host)
	trusted := false
	for _, prefix := range s.cfg.Auth.TrustedProxies {
		if prefix.Contains(address.Unmap()) {
			trusted = true
			break
		}
	}
	if !s.attempts.allow(r, trusted) {
		w.Header().Set("Retry-After", "600")
		writeJSON(w, 429, map[string]string{"error": "Слишком много попыток. Повторите позже"})
		return false
	}
	return true
}
