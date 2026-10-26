package web

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/ory/fosite"
	"zakupki-parser/database"
)

type oauthStore struct{ db *database.Store }
type oauthClient struct {
	fosite.DefaultClient
	Name string `json:"name"`
}

func (s *oauthStore) GetClient(ctx context.Context, id string) (fosite.Client, error) {
	data, err := s.db.OAuthClient(ctx, id)
	if err != nil {
		return nil, fosite.ErrNotFound
	}
	var c oauthClient
	if err = json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	return &c, nil
}
func (s *oauthStore) ClientAssertionJWTValid(context.Context, string) error {
	return fosite.ErrInvalidClient
}
func (s *oauthStore) SetClientAssertionJWT(context.Context, string, time.Time) error {
	return fosite.ErrInvalidClient
}
func (s *oauthStore) save(ctx context.Context, kind, key string, r fosite.Requester) error {
	// Persist only the common requester, never an interface-containing subtype.
	req := fosite.Request{ID: r.GetID(), RequestedAt: r.GetRequestedAt(), Client: r.GetClient(), RequestedScope: r.GetRequestedScopes(), GrantedScope: r.GetGrantedScopes(), Form: r.GetRequestForm(), Session: r.GetSession(), RequestedAudience: r.GetRequestedAudience(), GrantedAudience: r.GetGrantedAudience()}
	data, err := json.Marshal(&req)
	if err != nil {
		return err
	}
	id, err := strconv.ParseInt(r.GetSession().GetSubject(), 10, 64)
	if err != nil {
		return err
	}
	tokenType := fosite.AuthorizeCode
	if kind == "access" {
		tokenType = fosite.AccessToken
	}
	if kind == "refresh" {
		tokenType = fosite.RefreshToken
	}
	expires := r.GetSession().GetExpiresAt(tokenType)
	if expires.IsZero() {
		expires = time.Now().Add(5 * time.Minute)
	}
	return s.db.SaveOAuthSession(ctx, kind, key, r.GetID(), id, r.GetClient().GetID(), data, expires)
}
func (s *oauthStore) load(ctx context.Context, kind, key string) (fosite.Requester, error) {
	data, active, err := s.db.OAuthSession(ctx, kind, key)
	if err != nil {
		return nil, fosite.ErrNotFound
	}
	r := &fosite.Request{Client: &oauthClient{}, Session: &fosite.DefaultSession{}}
	if err = json.Unmarshal(data, r); err != nil {
		return nil, err
	}
	if !active {
		if kind == "code" {
			return r, fosite.ErrInvalidatedAuthorizeCode
		}
		if kind == "refresh" {
			return r, fosite.ErrInactiveToken
		}
		return r, fosite.ErrInactiveToken
	}
	return r, nil
}
func (s *oauthStore) CreateAuthorizeCodeSession(c context.Context, k string, r fosite.Requester) error {
	return s.save(c, "code", k, r)
}
func (s *oauthStore) GetAuthorizeCodeSession(c context.Context, k string, _ fosite.Session) (fosite.Requester, error) {
	return s.load(c, "code", k)
}
func (s *oauthStore) InvalidateAuthorizeCodeSession(c context.Context, k string) error {
	return s.db.InvalidateOAuthSession(c, "code", k)
}
func (s *oauthStore) CreateAccessTokenSession(c context.Context, k string, r fosite.Requester) error {
	return s.save(c, "access", k, r)
}
func (s *oauthStore) GetAccessTokenSession(c context.Context, k string, _ fosite.Session) (fosite.Requester, error) {
	return s.load(c, "access", k)
}
func (s *oauthStore) DeleteAccessTokenSession(c context.Context, k string) error {
	return s.db.InvalidateOAuthSession(c, "access", k)
}
func (s *oauthStore) CreateRefreshTokenSession(c context.Context, k, _ string, r fosite.Requester) error {
	return s.save(c, "refresh", k, r)
}
func (s *oauthStore) GetRefreshTokenSession(c context.Context, k string, _ fosite.Session) (fosite.Requester, error) {
	return s.load(c, "refresh", k)
}
func (s *oauthStore) DeleteRefreshTokenSession(c context.Context, k string) error {
	return s.db.InvalidateOAuthSession(c, "refresh", k)
}
func (s *oauthStore) RotateRefreshToken(c context.Context, id, k string) error {
	return s.db.InvalidateOAuthSession(c, "refresh", k)
}
func (s *oauthStore) RevokeRefreshToken(c context.Context, id string) error {
	return s.db.RevokeOAuthRequest(c, id)
}
func (s *oauthStore) RevokeAccessToken(c context.Context, id string) error {
	return s.db.RevokeOAuthRequest(c, id)
}
func (s *oauthStore) CreatePKCERequestSession(c context.Context, k string, r fosite.Requester) error {
	return s.save(c, "pkce", k, r)
}
func (s *oauthStore) GetPKCERequestSession(c context.Context, k string, _ fosite.Session) (fosite.Requester, error) {
	return s.load(c, "pkce", k)
}
func (s *oauthStore) DeletePKCERequestSession(c context.Context, k string) error {
	return s.db.InvalidateOAuthSession(c, "pkce", k)
}
