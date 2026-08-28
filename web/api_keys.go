package web

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) sessionUser(w http.ResponseWriter, r *http.Request) (int64, bool) {
	email, ok := s.currentUser(r)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Требуется вход через интерфейс"})
		return 0, false
	}
	user, err := s.store.UserByEmail(r.Context(), email)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return 0, false
	}
	return user.ID, true
}

func (s *Server) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	items, err := s.store.ListAPIKeys(r.Context(), userID)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		req.Name = "Интеграция"
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		req.Name = "Интеграция"
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	token := "tr_" + base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	key, err := s.store.CreateAPIKey(r.Context(), userID, req.Name, token[:10], hash[:])
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"key": key, "token": token})
}

func (s *Server) revokeAPIKey(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "Некорректный ID"})
		return
	}
	removed, err := s.store.RevokeAPIKey(r.Context(), userID, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if !removed {
		writeJSON(w, 404, map[string]string{"error": "Ключ не найден"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
