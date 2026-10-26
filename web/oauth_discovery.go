package web

import (
	"encoding/json"
	"github.com/ory/fosite"
	"net/http"
	"net/url"
	"strings"
)

func (s *Server) oauthRoutes() {
	s.mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.oauthMetadata)
	s.mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.resourceMetadata)
	s.mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", s.resourceMetadata)
	s.mux.HandleFunc("POST /oauth/register", s.registerOAuthClient)
	s.mux.HandleFunc("GET /oauth/authorize", s.authorizeOAuth)
	s.mux.HandleFunc("POST /oauth/authorize", s.authorizeOAuth)
	s.mux.HandleFunc("POST /oauth/token", s.oauthToken)
	s.mux.HandleFunc("GET /api/oauth/connections", s.oauthConnections)
	s.mux.HandleFunc("DELETE /api/oauth/connections/{id}", s.disconnectOAuth)
}
func (s *Server) oauthMetadata(w http.ResponseWriter, r *http.Request) {
	base := s.publicURL(r)
	writeJSON(w, 200, map[string]any{"issuer": base, "authorization_endpoint": base + "/oauth/authorize", "token_endpoint": base + "/oauth/token", "registration_endpoint": base + "/oauth/register", "response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_methods_supported": []string{"none"}, "code_challenge_methods_supported": []string{"S256"}, "scopes_supported": []string{"mcp", "offline_access"}, "authorization_response_iss_parameter_supported": true})
}
func (s *Server) resourceMetadata(w http.ResponseWriter, r *http.Request) {
	base := s.publicURL(r)
	writeJSON(w, 200, map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}, "scopes_supported": []string{"mcp", "offline_access"}, "bearer_methods_supported": []string{"header"}})
}
func oauthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}
func (s *Server) registerOAuthClient(w http.ResponseWriter, r *http.Request) {
	if !s.allowAttempt(w, r) {
		return
	}
	var req struct {
		Name          string   `json:"client_name"`
		RedirectURIs  []string `json:"redirect_uris"`
		Method        string   `json:"token_endpoint_auth_method"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 || len(req.Name) > 200 || (req.Method != "" && req.Method != "none") {
		oauthError(w, 400, "invalid_client_metadata", "Use public client authentication (none)")
		return
	}
	for _, g := range req.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			oauthError(w, 400, "invalid_client_metadata", "Unsupported grant")
			return
		}
	}
	for _, t := range req.ResponseTypes {
		if t != "code" {
			oauthError(w, 400, "invalid_client_metadata", "Only code is supported")
			return
		}
	}
	for _, raw := range req.RedirectURIs {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"))) {
			oauthError(w, 400, "invalid_redirect_uri", "HTTPS or localhost redirect required")
			return
		}
	}
	c := oauthClient{DefaultClient: fosite.DefaultClient{ID: randomToken(), RedirectURIs: req.RedirectURIs, GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"}, Scopes: []string{"mcp", "offline_access"}, Audience: []string{s.publicURL(r) + "/mcp"}, Public: true}, Name: strings.TrimSpace(req.Name)}
	if c.Name == "" {
		c.Name = "MCP-клиент"
	}
	data, err := json.Marshal(c)
	if err == nil {
		err = s.store.SaveOAuthClient(r.Context(), c.ID, data)
	}
	if err != nil {
		oauthError(w, 500, "server_error", "Registration failed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 201, map[string]any{"client_id": c.ID, "client_name": c.Name, "redirect_uris": c.RedirectURIs, "grant_types": c.GrantTypes, "response_types": c.ResponseTypes, "token_endpoint_auth_method": "none", "scope": "mcp offline_access"})
}
