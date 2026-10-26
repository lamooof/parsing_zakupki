package database

import (
	"context"
	"time"
)

type APIKey struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

func (s *Store) CreateAPIKey(ctx context.Context, userID int64, name, prefix string, hash []byte) (APIKey, error) {
	var key APIKey
	err := s.db.QueryRowContext(ctx, `INSERT INTO api_keys(user_id,name,prefix,token_hash) VALUES($1,$2,$3,$4) RETURNING id,name,prefix,created_at`, userID, name, prefix, hash).
		Scan(&key.ID, &key.Name, &key.Prefix, &key.CreatedAt)
	return key, err
}

func (s *Store) ListAPIKeys(ctx context.Context, userID int64) ([]APIKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,prefix,created_at,last_used_at FROM api_keys WHERE user_id=$1 AND revoked_at IS NULL ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []APIKey{}
	for rows.Next() {
		var key APIKey
		if err = rows.Scan(&key.ID, &key.Name, &key.Prefix, &key.CreatedAt, &key.LastUsedAt); err != nil {
			return nil, err
		}
		items = append(items, key)
	}
	return items, rows.Err()
}

func (s *Store) UserByAPIKey(ctx context.Context, hash []byte) (User, error) {
	var user User
	err := s.db.QueryRowContext(ctx, `UPDATE api_keys k SET last_used_at=now() FROM users u WHERE k.token_hash=$1 AND k.revoked_at IS NULL AND u.id=k.user_id AND u.active=true RETURNING u.id,u.email,u.password_hash,u.role,u.active`, hash).
		Scan(&user.ID, &user.Email, &user.PasswordHash, &user.Role, &user.Active)
	return user, err
}

func (s *Store) RevokeAPIKey(ctx context.Context, userID, id int64) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE api_keys SET revoked_at=now() WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, id, userID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}
