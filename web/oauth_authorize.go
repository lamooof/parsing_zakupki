package web

import (
	"github.com/ory/fosite"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
)

var consentPage = template.Must(template.ParseFS(assets, "static/oauth-consent.html"))

func (s *Server) authorizeOAuth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if s.oauth == nil {
		oauthError(w, 503, "temporarily_unavailable", "OAuth unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.ParseForm() != nil {
		oauthError(w, 400, "invalid_request", "Invalid form")
		return
	}
	if r.Form.Get("resource") != s.publicURL(r)+"/mcp" {
		oauthError(w, 400, "invalid_target", "Invalid MCP resource")
		return
	}
	if r.Form.Get("scope") == "" {
		r.Form.Set("scope", "mcp offline_access")
	}
	if r.Form.Get("code_challenge_method") != "S256" {
		oauthError(w, 400, "invalid_request", "PKCE S256 required")
		return
	}
	if mode := r.Form.Get("response_mode"); mode != "" && mode != "query" {
		oauthError(w, 400, "invalid_request", "Only query response mode is supported")
		return
	}
	req, err := s.oauth.provider.NewAuthorizeRequest(r.Context(), r)
	if err != nil {
		s.authorizeError(w, r, req, err)
		return
	}
	p, ok := s.authenticate(r)
	if !ok || p.Token {
		http.Redirect(w, r, "/login?"+url.Values{"next": {r.URL.RequestURI()}}.Encode(), 303)
		return
	}
	if r.Method == "GET" {
		rights := "закупки, поиск, документы, мониторинги, уведомления и собственные ключи"
		if p.User.Role == "admin" {
			rights += ", управление пользователями и очистка документов"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = consentPage.Execute(w, map[string]string{"Action": r.URL.RequestURI(), "CSRF": s.csrfToken(w, r), "Name": s.store.OAuthClientName(r.Context(), req.GetClient().GetID()), "Email": p.User.Email, "Rights": rights, "Redirect": req.GetRedirectURI().String()})
		return
	}
	if !s.safeBrowserMutation(r) {
		oauthError(w, 403, "access_denied", "Invalid CSRF token")
		return
	}
	if r.PostForm.Get("decision") != "allow" {
		s.authorizeError(w, r, req, fosite.ErrAccessDenied)
		return
	}
	if !req.GetRequestedScopes().Has("mcp") {
		s.authorizeError(w, r, req, fosite.ErrInvalidScope)
		return
	}
	req.SetRequestedAudience(fosite.Arguments{s.publicURL(r) + "/mcp"})
	for _, scope := range req.GetRequestedScopes() {
		req.GrantScope(scope)
	}
	req.GrantAudience(s.publicURL(r) + "/mcp")
	session := &fosite.DefaultSession{Subject: strconv.FormatInt(p.User.ID, 10), Username: p.User.Email}
	if err = s.store.SaveConsent(r.Context(), p.User.ID, req.GetClient().GetID(), s.store.OAuthClientName(r.Context(), req.GetClient().GetID())); err != nil {
		oauthError(w, 500, "server_error", "Consent could not be saved")
		return
	}
	response, err := s.oauth.provider.NewAuthorizeResponse(r.Context(), req, session)
	if err != nil {
		s.authorizeError(w, r, req, err)
		return
	}
	response.GetParameters().Set("iss", s.publicURL(r))
	s.oauth.provider.WriteAuthorizeResponse(r.Context(), w, req, response)
}

// Include RFC 9207 issuer identification on error redirects as well as success.
func (s *Server) authorizeError(w http.ResponseWriter, r *http.Request, req fosite.AuthorizeRequester, err error) {
	out := newBufferedResponse(1 << 20)
	s.oauth.provider.WriteAuthorizeError(r.Context(), out, req, err)
	if location := out.header.Get("Location"); location != "" {
		if target, e := url.Parse(location); e == nil {
			query := target.Query()
			query.Set("iss", s.publicURL(r))
			target.RawQuery = query.Encode()
			out.header.Set("Location", target.String())
		}
	}
	out.flush(w)
}
