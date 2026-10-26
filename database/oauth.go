package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"time"
)

type oauthTxKey struct{}
type queryer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) oauthDB(ctx context.Context) queryer {
	if tx, ok := ctx.Value(oauthTxKey{}).(*sql.Tx); ok {
		return tx
	}
	return s.db
}

// Token exchanges are serialized across application instances, including refresh rotation.
func (s *Store) OAuthTransaction(ctx context.Context, fn func(context.Context)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(731830)`); err != nil {
		return err
	}
	fn(context.WithValue(ctx, oauthTxKey{}, tx))
	return tx.Commit()
}
func (s *Store) OAuthSecret(ctx context.Context) ([]byte, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO auth_secrets(name,value) VALUES('oauth_hmac',$1) ON CONFLICT DO NOTHING`, secret); err != nil {
		return nil, err
	}
	err := s.db.QueryRowContext(ctx, `SELECT value FROM auth_secrets WHERE name='oauth_hmac'`).Scan(&secret)
	return secret, err
}
func (s *Store) SaveOAuthClient(ctx context.Context, id string, data []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO oauth_clients(id,data) VALUES($1,$2)`, id, data)
	return err
}
func (s *Store) OAuthClient(ctx context.Context, id string) ([]byte, error) {
	var data []byte
	err := s.oauthDB(ctx).QueryRowContext(ctx, `SELECT data FROM oauth_clients WHERE id=$1`, id).Scan(&data)
	return data, err
}
func (s *Store) SaveOAuthSession(ctx context.Context, kind, signature, requestID string, userID int64, clientID string, data []byte, expires time.Time) error {
	_, err := s.oauthDB(ctx).ExecContext(ctx, `INSERT INTO oauth_sessions(kind,signature,request_id,user_id,client_id,data,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7)`, kind, signature, requestID, userID, clientID, data, expires)
	return err
}
func (s *Store) OAuthSession(ctx context.Context, kind, signature string) ([]byte, bool, error) {
	var data []byte
	var active bool
	err := s.oauthDB(ctx).QueryRowContext(ctx, `SELECT o.data,o.active FROM oauth_sessions o JOIN users u ON u.id=o.user_id WHERE kind=$1 AND signature=$2 AND expires_at>now() AND u.active`, kind, signature).Scan(&data, &active)
	return data, active, err
}
func (s *Store) InvalidateOAuthSession(ctx context.Context, kind, signature string) error {
	_, err := s.oauthDB(ctx).ExecContext(ctx, `UPDATE oauth_sessions SET active=false WHERE kind=$1 AND signature=$2`, kind, signature)
	return err
}
func (s *Store) RevokeOAuthRequest(ctx context.Context, requestID string) error {
	_, err := s.oauthDB(ctx).ExecContext(ctx, `UPDATE oauth_sessions SET active=false WHERE request_id=$1`, requestID)
	return err
}
func (s *Store) SaveConsent(ctx context.Context, userID int64, clientID, name string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO oauth_consents(user_id,client_id,name) VALUES($1,$2,$3) ON CONFLICT(user_id,client_id) DO NOTHING`, userID, clientID, name)
	return err
}

type OAuthConsent struct {
	ClientID  string    `json:"client_id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) OAuthConsents(ctx context.Context, userID int64) ([]OAuthConsent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT client_id,name,created_at FROM oauth_consents WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []OAuthConsent{}
	for rows.Next() {
		var c OAuthConsent
		if err = rows.Scan(&c.ClientID, &c.Name, &c.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return items, rows.Err()
}
func (s *Store) RevokeConsent(ctx context.Context, userID int64, clientID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(731830)`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE oauth_sessions SET active=false WHERE user_id=$1 AND client_id=$2`, userID, clientID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM oauth_consents WHERE user_id=$1 AND client_id=$2`, userID, clientID); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) OAuthClientName(ctx context.Context, id string) string {
	data, err := s.OAuthClient(ctx, id)
	if err != nil {
		return id
	}
	var c struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(data, &c)
	if c.Name == "" {
		return id
	}
	return c.Name
}
