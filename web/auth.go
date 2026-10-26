package web

import (
	"crypto/sha256"
	"net/http"
	"net/url"
	"strings"
	"time"

	"zakupki-parser/auth"
)

const sessionCookie = "tender_session"

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if publicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		// MCP always authenticates Bearer credentials, even when browser auth is disabled.
		if r.URL.Path == "/mcp" {
			s.serveMCP(w, r)
			return
		}
		if u, ok := s.authenticate(r); ok {
			r = withIdentity(r, u.User, u.Token)
			if !u.Token && !s.safeBrowserMutation(r) {
				writeJSON(w, 403, map[string]string{"error": "Обновите страницу и повторите запрос"})
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if !s.cfg.Auth.Enabled {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, 401, map[string]string{"error": "Требуется авторизация"})
			return
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
}
func (s *Server) authenticate(r *http.Request) (identity, bool) {
	if h := r.Header.Get("Authorization"); h != "" {
		parts := strings.Fields(h)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return identity{}, false
		}
		return s.bearerIdentity(r, parts[1])
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return identity{}, false
	}
	hash := sha256.Sum256([]byte(cookie.Value))
	u, err := s.store.UserBySession(r.Context(), hash[:])
	return identity{User: u}, err == nil
}

func publicPath(path string) bool {
	return path == "/invite" || path == "/invite.js" || path == "/oauth/authorize" || path == "/oauth/token" || path == "/oauth/register" || path == "/.well-known/oauth-authorization-server" || path == "/.well-known/oauth-protected-resource/mcp" || path == "/.well-known/oauth-protected-resource" || path == "/healthz" || path == "/login" || path == "/login.css" || path == "/login.js" || path == "/favicon.svg"
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Auth.Enabled {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if _, ok := s.currentUser(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	page, err := assets.ReadFile("static/login.html")
	if err != nil {
		http.Error(w, "Страница входа недоступна", http.StatusInternalServerError)
		return
	}
	token := s.csrfToken(w, r)
	page = []byte(strings.ReplaceAll(string(page), "{{CSRF}}", token))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Auth.Enabled {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !s.allowAttempt(w, r) {
		return
	}
	if !s.safeBrowserMutation(r) {
		http.Error(w, "Обновите страницу входа", 403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		loginError(w, r)
		return
	}
	email := strings.ToLower(strings.TrimSpace(r.FormValue("email")))
	user, err := s.store.UserByEmail(r.Context(), email)
	if err != nil || !auth.VerifyPassword(user.PasswordHash, r.FormValue("password")) {
		time.Sleep(350 * time.Millisecond)
		loginError(w, r)
		return
	}
	if err = s.issueSession(w, r, user.ID); err != nil {
		http.Error(w, "Не удалось создать сессию", 500)
		return
	}
	target := "/"
	if next := r.FormValue("next"); strings.HasPrefix(next, "/oauth/authorize?") {
		target = next
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	raw := randomToken()
	hash := sha256.Sum256([]byte(raw))
	expires := time.Now().Add(s.cfg.Auth.SessionTTL)
	if err := s.store.CreateSession(r.Context(), userID, hash[:], expires); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: raw, Path: "/", Expires: expires, MaxAge: int(s.cfg.Auth.SessionTTL.Seconds()), HttpOnly: true, Secure: s.cfg.Auth.CookieSecure, SameSite: http.SameSiteLaxMode})
	return nil
}

func loginError(w http.ResponseWriter, r *http.Request) {
	query := url.Values{"error": {"1"}}
	if next := r.FormValue("next"); strings.HasPrefix(next, "/oauth/authorize?") {
		query.Set("next", next)
	}
	http.Redirect(w, r, "/login?"+query.Encode(), http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		hash := sha256.Sum256([]byte(cookie.Value))
		_ = s.store.DeleteSession(r.Context(), hash[:])
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.cfg.Auth.CookieSecure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) currentUser(r *http.Request) (string, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return "", false
	}
	hash := sha256.Sum256([]byte(cookie.Value))
	user, err := s.store.UserBySession(r.Context(), hash[:])
	return user.Email, err == nil
}
