package web

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ory/fosite"
	"github.com/ory/fosite/compose"
)

type oauthService struct{ provider fosite.OAuth2Provider }

func (s *Server) publicURL(_ *http.Request) string {
	if s.cfg.Auth.PublicURL != "" {
		return s.cfg.Auth.PublicURL
	}
	return "http://localhost:8080"
}
func (s *Server) setupIntegrations() {
	secret, err := s.store.OAuthSecret(s.root)
	if err != nil {
		s.log.Error("OAuth недоступен", "error", err)
	} else {
		cfg := &fosite.Config{GlobalSecret: secret, AccessTokenLifespan: time.Hour, RefreshTokenLifespan: 90 * 24 * time.Hour, AuthorizeCodeLifespan: 5 * time.Minute, EnforcePKCE: true, RefreshTokenScopes: []string{}, ScopeStrategy: fosite.ExactScopeStrategy}
		provider := compose.Compose(cfg, &oauthStore{db: s.store}, compose.NewOAuth2HMACStrategy(cfg), compose.OAuth2AuthorizeExplicitFactory, compose.OAuth2RefreshTokenGrantFactory, compose.OAuth2TokenIntrospectionFactory, compose.OAuth2PKCEFactory)
		s.oauth = &oauthService{provider: provider}
	}
	s.mcpMember = s.newMCP(false)
	s.mcpAdmin = s.newMCP(true)
}
func (s *Server) bearerIdentity(r *http.Request, token string) (identity, bool) {
	if strings.HasPrefix(token, "tr_") {
		hash := sha256.Sum256([]byte(token))
		u, err := s.store.UserByAPIKey(r.Context(), hash[:])
		return identity{User: u, Token: true}, err == nil
	}
	if s.oauth == nil {
		return identity{}, false
	}
	_, req, err := s.oauth.provider.IntrospectToken(r.Context(), token, fosite.AccessToken, &fosite.DefaultSession{}, "mcp")
	if err != nil || !req.GetGrantedAudience().Has(s.publicURL(r)+"/mcp") {
		return identity{}, false
	}
	id, err := strconv.ParseInt(req.GetSession().GetSubject(), 10, 64)
	if err != nil {
		return identity{}, false
	}
	u, err := s.store.UserByID(r.Context(), id)
	return identity{User: u, Token: true}, err == nil && u.Active
}
func (s *Server) oauthToken(w http.ResponseWriter, r *http.Request) {
	if !s.allowAttempt(w, r) {
		return
	}
	if s.oauth == nil {
		oauthError(w, 503, "temporarily_unavailable", "OAuth unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.ParseForm() != nil || r.PostForm.Get("resource") != s.publicURL(r)+"/mcp" {
		oauthError(w, 400, "invalid_target", "Invalid MCP resource")
		return
	}
	// Buffer the response until database commit, so a successful response never precedes persistence.
	out := newBufferedResponse(1 << 20)
	err := s.store.OAuthTransaction(r.Context(), func(ctx context.Context) {
		req, e := s.oauth.provider.NewAccessRequest(ctx, r, &fosite.DefaultSession{})
		if e != nil {
			s.oauth.provider.WriteAccessError(ctx, out, req, e)
			return
		}
		if !req.GetRequestedAudience().Has(s.publicURL(r) + "/mcp") {
			s.oauth.provider.WriteAccessError(ctx, out, req, fosite.ErrInvalidRequest)
			return
		}
		response, e := s.oauth.provider.NewAccessResponse(ctx, req)
		if e != nil {
			s.oauth.provider.WriteAccessError(ctx, out, req, e)
			return
		}
		s.oauth.provider.WriteAccessResponse(ctx, out, req, response)
	})
	if err != nil {
		oauthError(w, 500, "server_error", "Token persistence failed")
		return
	}
	out.flush(w)
}
func (s *Server) oauthConnections(w http.ResponseWriter, r *http.Request) {
	id, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	items, err := s.store.OAuthConsents(r.Context(), id)
	respond(w, items, err)
}
func (s *Server) disconnectOAuth(w http.ResponseWriter, r *http.Request) {
	id, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	if err := s.store.RevokeConsent(r.Context(), id, r.PathValue("id")); err != nil {
		oauthError(w, 500, "server_error", "Revocation failed")
		return
	}
	w.WriteHeader(204)
}
