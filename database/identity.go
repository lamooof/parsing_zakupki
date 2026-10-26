package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"
)

func (s *Store) initIdentity(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `ALTER TABLE users ADD COLUMN IF NOT EXISTS role TEXT NOT NULL DEFAULT 'member' CHECK(role IN ('admin','member'));
CREATE TABLE IF NOT EXISTS invitations (
 id BIGSERIAL PRIMARY KEY, token_hash BYTEA NOT NULL UNIQUE, created_by BIGINT NOT NULL REFERENCES users(id),
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(), expires_at TIMESTAMPTZ NOT NULL,
 used_at TIMESTAMPTZ, revoked_at TIMESTAMPTZ);
CREATE TABLE IF NOT EXISTS oauth_clients (id TEXT PRIMARY KEY, data JSONB NOT NULL);
CREATE TABLE IF NOT EXISTS oauth_sessions (
 kind TEXT NOT NULL, signature TEXT NOT NULL, request_id TEXT NOT NULL, user_id BIGINT NOT NULL REFERENCES users(id),
 client_id TEXT NOT NULL, data JSONB NOT NULL, active BOOLEAN NOT NULL DEFAULT true,
 expires_at TIMESTAMPTZ NOT NULL, PRIMARY KEY(kind,signature));
CREATE INDEX IF NOT EXISTS idx_oauth_sessions_user ON oauth_sessions(user_id,client_id);
CREATE TABLE IF NOT EXISTS oauth_consents (
 user_id BIGINT NOT NULL REFERENCES users(id), client_id TEXT NOT NULL REFERENCES oauth_clients(id),
 name TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), PRIMARY KEY(user_id,client_id));
CREATE TABLE IF NOT EXISTS auth_secrets (name TEXT PRIMARY KEY, value BYTEA NOT NULL);`)
	return err
}

func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	var u User
	err := s.db.QueryRowContext(ctx, `SELECT id,email,password_hash,role,active FROM users WHERE id=$1`, id).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role, &u.Active)
	return u, err
}
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,email,role,active FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []User{}
	for rows.Next() {
		var u User
		if err = rows.Scan(&u.ID, &u.Email, &u.Role, &u.Active); err != nil {
			return nil, err
		}
		items = append(items, u)
	}
	return items, rows.Err()
}
func (s *Store) UpdateUser(ctx context.Context, id int64, role string, active bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize administrator changes so two simultaneous requests cannot remove the last one.
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(731829)`); err != nil {
		return err
	}
	var oldRole string
	var oldActive bool
	if err = tx.QueryRowContext(ctx, `SELECT role,active FROM users WHERE id=$1 FOR UPDATE`, id).Scan(&oldRole, &oldActive); err != nil {
		return err
	}
	if oldRole == "admin" && oldActive && (role != "admin" || !active) {
		var count int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE role='admin' AND active`).Scan(&count); err != nil {
			return err
		}
		if count <= 1 {
			return errors.New("нельзя отключить или понизить последнего администратора")
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE users SET role=$2,active=$3,updated_at=now() WHERE id=$1`, id, role, active); err != nil {
		return err
	}
	if !active {
		for _, q := range []string{`DELETE FROM auth_sessions WHERE user_id=$1`, `UPDATE api_keys SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, `UPDATE oauth_sessions SET active=false WHERE user_id=$1`, `DELETE FROM oauth_consents WHERE user_id=$1`, `UPDATE invitations SET revoked_at=now() WHERE created_by=$1 AND used_at IS NULL AND revoked_at IS NULL`} {
			if _, err = tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

type Invitation struct {
	ID        int64      `json:"id"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

func (s *Store) CreateInvitation(ctx context.Context, userID int64, token string) (Invitation, error) {
	hash := sha256.Sum256([]byte(token))
	var i Invitation
	err := s.db.QueryRowContext(ctx, `INSERT INTO invitations(token_hash,created_by,expires_at) VALUES($1,$2,now()+interval '7 days') RETURNING id,created_at,expires_at`, hash[:], userID).Scan(&i.ID, &i.CreatedAt, &i.ExpiresAt)
	return i, err
}
func (s *Store) ListInvitations(ctx context.Context) ([]Invitation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,created_at,expires_at,used_at,revoked_at FROM invitations ORDER BY id DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Invitation{}
	for rows.Next() {
		var i Invitation
		if err = rows.Scan(&i.ID, &i.CreatedAt, &i.ExpiresAt, &i.UsedAt, &i.RevokedAt); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}
func (s *Store) RevokeInvitation(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `UPDATE invitations SET revoked_at=now() WHERE id=$1 AND used_at IS NULL AND revoked_at IS NULL`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
func (s *Store) InvitationValid(ctx context.Context, token string) bool {
	hash := sha256.Sum256([]byte(token))
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM invitations WHERE token_hash=$1 AND expires_at>now() AND used_at IS NULL AND revoked_at IS NULL)`, hash[:]).Scan(&ok)
	return err == nil && ok
}
func (s *Store) AcceptInvitation(ctx context.Context, token, email, passwordHash string) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	hash := sha256.Sum256([]byte(token))
	var id int64
	err = tx.QueryRowContext(ctx, `UPDATE invitations SET used_at=now() WHERE token_hash=$1 AND expires_at>now() AND used_at IS NULL AND revoked_at IS NULL RETURNING id`, hash[:]).Scan(&id)
	if err != nil {
		return User{}, errors.New("приглашение недействительно или уже использовано")
	}
	var u User
	err = tx.QueryRowContext(ctx, `INSERT INTO users(email,password_hash) VALUES($1,$2) RETURNING id,email,role,active`, email, passwordHash).Scan(&u.ID, &u.Email, &u.Role, &u.Active)
	if err != nil {
		return User{}, errors.New("не удалось зарегистрироваться: проверьте email, возможно он уже занят")
	}
	return u, tx.Commit()
}
