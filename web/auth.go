package web

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"zakupki-parser/auth"
)

const sessionCookie = "tender_session"

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.cfg.Auth.Enabled || publicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := s.currentUser(r); ok {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			if token != "" && token != r.Header.Get("Authorization") {
				hash := sha256.Sum256([]byte(token))
				if _, err := s.store.UserByAPIKey(r.Context(), hash[:]); err == nil {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Требуется авторизация"})
			return
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
}

func publicPath(path string) bool {
	return path == "/healthz" || path == "/login" || path == "/login.css" || path == "/login.js" || path == "/favicon.svg"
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
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Auth.Enabled {
		http.Redirect(w, r, "/", http.StatusSeeOther)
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
	token := make([]byte, 32)
	if _, err = rand.Read(token); err != nil {
		http.Error(w, "Не удалось создать сессию", http.StatusInternalServerError)
		return
	}
	raw := base64.RawURLEncoding.EncodeToString(token)
	hash := sha256.Sum256([]byte(raw))
	expires := time.Now().Add(s.cfg.Auth.SessionTTL)
	if err = s.store.CreateSession(r.Context(), user.ID, hash[:], expires); err != nil {
		http.Error(w, "Не удалось создать сессию", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: raw, Path: "/", Expires: expires,
		MaxAge: int(s.cfg.Auth.SessionTTL.Seconds()), HttpOnly: true, Secure: s.cfg.Auth.CookieSecure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func loginError(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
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
