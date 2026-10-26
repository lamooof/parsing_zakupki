package web

import (
	"encoding/json"
	"net/http"
	"net/mail"
	"strings"
	"unicode/utf8"

	"zakupki-parser/auth"
)

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(r)
	if !ok {
		writeJSON(w, 401, map[string]string{"error": "Требуется вход"})
		return
	}
	s.csrfToken(w, r)
	writeJSON(w, 200, map[string]any{"user": p.User, "mcp_url": s.publicURL(r) + "/mcp"})
}
func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	items, err := s.store.ListUsers(r.Context())
	respond(w, items, err)
}
func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный ID"})
		return
	}
	var req struct {
		Role   string `json:"role"`
		Active *bool  `json:"active"`
	}
	if decodeJSON(w, r, &req) != nil || (req.Role != "admin" && req.Role != "member") || req.Active == nil {
		writeJSON(w, 400, map[string]string{"error": "Укажите role и active"})
		return
	}
	if err = s.store.UpdateUser(r.Context(), id, req.Role, *req.Active); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(204)
}
func respond(w http.ResponseWriter, items any, err error) {
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось прочитать данные"})
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
func (s *Server) listInvitations(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	items, err := s.store.ListInvitations(r.Context())
	respond(w, items, err)
}
func (s *Server) createInvitation(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	p, _ := principal(r)
	token := randomToken()
	i, err := s.store.CreateInvitation(r.Context(), p.User.ID, token)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось создать приглашение"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 201, map[string]any{"invitation": i, "url": s.publicURL(r) + "/invite?token=" + token})
}
func (s *Server) revokeInvitation(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	id, err := pathID(r)
	if err == nil {
		err = s.store.RevokeInvitation(r.Context(), id)
	}
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "Приглашение не найдено"})
		return
	}
	w.WriteHeader(204)
}
func (s *Server) invitePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !s.store.InvitationValid(r.Context(), r.URL.Query().Get("token")) {
		http.Error(w, "Приглашение истекло, отозвано или уже использовано. Попросите администратора создать новое.", 410)
		return
	}
	page, err := assets.ReadFile("static/invite.html")
	if err != nil {
		http.Error(w, "Страница недоступна", 500)
		return
	}
	page = []byte(strings.ReplaceAll(string(page), "{{CSRF}}", s.csrfToken(w, r)))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}
func (s *Server) acceptInvitation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.allowAttempt(w, r) {
		return
	}
	if !s.safeBrowserMutation(r) {
		writeJSON(w, 403, map[string]string{"error": "Обновите страницу"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req struct{ Token, Email, Password, Confirm string }
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректные данные"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 254 || utf8.RuneCountInString(req.Password) < 12 || len(req.Password) > 1024 || req.Password != req.Confirm {
		writeJSON(w, 400, map[string]string{"error": "Введите email и одинаковые пароли длиной от 12 символов"})
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось создать пароль"})
		return
	}
	u, err := s.store.AcceptInvitation(r.Context(), req.Token, email, hash)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if err = s.issueSession(w, r, u.ID); err != nil {
		writeJSON(w, 500, map[string]string{"error": "Пользователь создан. Войдите через страницу входа"})
		return
	}
	writeJSON(w, 201, map[string]string{"status": "created"})
}
