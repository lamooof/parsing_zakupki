package database

import (
	"context"
	"fmt"
	"time"
)

type DocumentRetention struct {
	DeleteArchived bool       `json:"delete_archived"`
	Enabled        bool       `json:"enabled"`
	OlderThanDays  int        `json:"older_than_days"`
	NextRunAt      *time.Time `json:"next_run_at"`
}

func (s *Store) initDocumentRetention(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS document_retention (
 id INTEGER PRIMARY KEY CHECK(id=1), enabled BOOLEAN NOT NULL DEFAULT false,
 older_than_days INTEGER NOT NULL DEFAULT 90 CHECK(older_than_days>0), next_run_at TIMESTAMPTZ);
 ALTER TABLE document_retention ADD COLUMN IF NOT EXISTS delete_archived boolean NOT NULL DEFAULT false;
 INSERT INTO document_retention(id) VALUES(1) ON CONFLICT DO NOTHING`)
	return err
}

func (s *Store) DocumentRetention(ctx context.Context) (v DocumentRetention, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT enabled,older_than_days,next_run_at,delete_archived FROM document_retention WHERE id=1`).Scan(&v.Enabled, &v.OlderThanDays, &v.NextRunAt, &v.DeleteArchived)
	return
}

func (s *Store) SaveDocumentRetention(ctx context.Context, v DocumentRetention) error {
	if v.OlderThanDays < 1 || v.OlderThanDays > 2147483647 {
		return fmt.Errorf("Укажите положительное целое число дней (не больше 2147483647)")
	}
	_, err := s.db.ExecContext(ctx, `UPDATE document_retention SET enabled=$1,older_than_days=$2,delete_archived=$3,
 next_run_at=CASE WHEN NOT $1 THEN NULL WHEN NOT enabled OR older_than_days<>$2 THEN now() ELSE next_run_at END WHERE id=1`, v.Enabled, v.OlderThanDays, v.DeleteArchived)
	return err
}

func (s *Store) FinishDocumentRetention(ctx context.Context, v DocumentRetention) error {
	_, err := s.db.ExecContext(ctx, `UPDATE document_retention SET next_run_at=now()+interval '24 hours'
 WHERE id=1 AND enabled AND older_than_days=$1 AND next_run_at=$2`, v.OlderThanDays, v.NextRunAt)
	return err
}
