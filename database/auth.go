package database

import (
	"context"
	"time"
)

type User struct {
	ID           int64  `json:"id"`
	Email        string `json:"email"`
	PasswordHash string `json:"-"`
	Role         string `json:"role"`
	Active       bool   `json:"active"`
}

func (s *Store) EnsureUser(ctx context.Context, email, passwordHash string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO users (email,password_hash,role) VALUES ($1,$2,'admin') ON CONFLICT (email) DO UPDATE SET role='admin'`, email, passwordHash)
	return err
}

func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	var user User
	err := s.db.QueryRowContext(ctx, `SELECT id,email,password_hash,role,active FROM users WHERE email=$1 AND active=true`, email).
		Scan(&user.ID, &user.Email, &user.PasswordHash, &user.Role, &user.Active)
	return user, err
}

func (s *Store) CreateSession(ctx context.Context, userID int64, tokenHash []byte, expiresAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE expires_at <= now()`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO auth_sessions (user_id,token_hash,expires_at) VALUES ($1,$2,$3)`, userID, tokenHash, expiresAt); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE users SET last_login_at=now() WHERE id=$1`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UserBySession(ctx context.Context, tokenHash []byte) (User, error) {
	var user User
	err := s.db.QueryRowContext(ctx, `SELECT u.id,u.email,u.password_hash,u.role,u.active
FROM auth_sessions s JOIN users u ON u.id=s.user_id
WHERE s.token_hash=$1 AND s.expires_at>now() AND u.active=true`, tokenHash).
		Scan(&user.ID, &user.Email, &user.PasswordHash, &user.Role, &user.Active)
	return user, err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM auth_sessions WHERE token_hash=$1`, tokenHash)
	return err
}
