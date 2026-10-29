package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"time"
)

type documentLockKey struct{}

// WithDocumentLock serializes file operations across processes. Nested calls for
// the same key reuse the lock through ctx; always pass that context onward.
func (s *Store) WithDocumentLock(ctx context.Context, key string, fn func(context.Context) error) error {
	locks, _ := ctx.Value(documentLockKey{}).(map[string]bool)
	if locks[key] {
		return fn(ctx)
	}
	var conn *sql.Conn
	for {
		var err error
		conn, err = s.documentLocks.Conn(ctx)
		if err != nil {
			return err
		}
		var locked bool
		err = conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1,731831))`, key).Scan(&locked)
		if err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			conn.Close()
			return err
		}
		if locked {
			break
		}
		conn.Close()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer conn.Close()
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, unlockErr := conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock(hashtextextended($1,731831))`, key); unlockErr != nil {
			// A session lock must never return to the pool if unlocking failed.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	next := make(map[string]bool, len(locks)+1)
	for k, v := range locks {
		next[k] = v
	}
	next[key] = true
	return fn(context.WithValue(ctx, documentLockKey{}, next))
}
