package database

import (
	"context"
	"time"
	"zakupki-parser/relevance"
)

type DocumentJob struct {
	TenderID   int64      `json:"tender_id"`
	Status     string     `json:"status"`
	Attempts   int        `json:"attempts"`
	Found      int        `json:"found"`
	Downloaded int        `json:"downloaded"`
	Failed     int        `json:"failed"`
	Error      string     `json:"error,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

func (s *Store) initDocumentJobs(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS tender_document_jobs (
 tender_id BIGINT PRIMARY KEY REFERENCES tenders(id) ON DELETE CASCADE,
 status TEXT NOT NULL DEFAULT 'queued', attempts INTEGER NOT NULL DEFAULT 0,
 found INTEGER NOT NULL DEFAULT 0, downloaded INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0,
 error TEXT NOT NULL DEFAULT '', created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 started_at TIMESTAMPTZ,finished_at TIMESTAMPTZ,next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now());
 CREATE INDEX IF NOT EXISTS idx_tender_document_jobs_queue ON tender_document_jobs(status,next_attempt_at);`)
	return err
}
func (s *Store) RecoverDocumentJobs(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tender_document_jobs SET status='queued',next_attempt_at=now() WHERE status='running';
 UPDATE tender_document_jobs j SET status='completed',error=''
 FROM tenders t WHERE j.tender_id=t.id AND j.status='partial'
 AND j.error='нет рабочих прокси для загрузки документов из ЕИС'
 AND j.failed=0 AND j.found>0 AND j.found=j.downloaded AND j.found=jsonb_array_length(t.documents)
 AND NOT EXISTS (SELECT FROM jsonb_array_elements(t.documents) d
 WHERE d->>'status' IS DISTINCT FROM 'downloaded' OR COALESCE(d->>'object_key','')=''
 OR COALESCE(d->>'sha256','')='' OR COALESCE((d->>'size')::bigint,0)<=0)`)
	return err
}
func (s *Store) QueueMonitoredDocuments(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO tender_document_jobs(tender_id)
 SELECT DISTINCT pt.tender_id FROM profile_tenders pt JOIN search_profiles p ON p.id=pt.profile_id
 JOIN tenders t ON t.id=pt.tender_id
 LEFT JOIN tender_document_jobs j ON j.tender_id=t.id
 WHERE p.active AND p.documents
 AND (j.tender_id IS NULL OR (j.status IN ('completed','empty','failed','partial') AND j.finished_at<now()-interval '24 hours'))
 AND tender_eligibility(t,`+profileCriteria+`)->>'state'<>'excluded'
 AND (COALESCE(jsonb_array_length(t.documents),0)=0 OR EXISTS (
 SELECT FROM jsonb_array_elements(t.documents) d WHERE COALESCE(d->>'status','') NOT IN ('deleted','delete_failed'))
 OR EXISTS (SELECT FROM eis_notices n WHERE n.number=t.purchase_number AND n.revision>j.finished_at))
 ON CONFLICT(tender_id) DO UPDATE SET status='queued',attempts=0,error='',next_attempt_at=now()
 WHERE tender_document_jobs.status IN ('completed','empty','failed','partial') AND tender_document_jobs.finished_at<now()-interval '24 hours'`)
	return err
}
func (s *Store) QueueTenderDocuments(ctx context.Context, id int64) error {
	t, err := s.ByID(ctx, id)
	if err != nil {
		return err
	}
	return s.WithDocumentLock(ctx, t.PurchaseNumber, func(ctx context.Context) error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		_, err = tx.ExecContext(ctx, `INSERT INTO tender_document_jobs(tender_id) VALUES($1)
 ON CONFLICT(tender_id) DO UPDATE SET status='queued',attempts=0,error='',next_attempt_at=now()
 WHERE tender_document_jobs.status NOT IN ('queued','running')`, id)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE tenders SET documents=(SELECT jsonb_agg(
   CASE WHEN d->>'status' IN ('deleted','delete_failed') THEN d || '{"status":"pending","error":""}'::jsonb ELSE d END ORDER BY n)
   FROM jsonb_array_elements(documents) WITH ORDINALITY AS files(d,n)) WHERE id=$1 AND documents IS NOT NULL AND documents<>'[]'::jsonb`, id)
		if err != nil {
			return err
		}
		return tx.Commit()
	})
}
func (s *Store) ClaimDocumentJob(ctx context.Context) (int64, error) {
	var id int64
	q := `WITH candidate AS (SELECT j.tender_id FROM tender_document_jobs j JOIN tenders t ON t.id=j.tender_id
 WHERE (j.status='queued' OR (j.status IN ('failed','partial') AND j.attempts<3)) AND j.next_attempt_at<=now()
 ORDER BY ` + relevance.SQL("t.title", "t.object_description", "t.publish_date", "t.end_date") + ` DESC,j.created_at,j.tender_id FOR UPDATE OF j SKIP LOCKED LIMIT 1)
 UPDATE tender_document_jobs j SET status='running',attempts=attempts+1,started_at=now(),finished_at=NULL
 FROM candidate c WHERE j.tender_id=c.tender_id RETURNING j.tender_id`
	err := s.db.QueryRowContext(ctx, q).Scan(&id)
	return id, err
}
func (s *Store) FinishDocumentJob(ctx context.Context, id int64, status string, found, downloaded, failed int, message string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tender_document_jobs SET status=$2,found=$3,downloaded=$4,failed=$5,error=$6,finished_at=now(),next_attempt_at=now()+make_interval(mins=>attempts*2) WHERE tender_id=$1`, id, status, found, downloaded, failed, message)
	return err
}
func (s *Store) DocumentJobs(ctx context.Context, ids []int64) (map[int64]*DocumentJob, error) {
	items := map[int64]*DocumentJob{}
	if len(ids) == 0 {
		return items, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT tender_id,status,attempts,found,downloaded,failed,error,finished_at FROM tender_document_jobs WHERE tender_id=ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var j DocumentJob
		if err = rows.Scan(&j.TenderID, &j.Status, &j.Attempts, &j.Found, &j.Downloaded, &j.Failed, &j.Error, &j.FinishedAt); err != nil {
			return nil, err
		}
		items[j.TenderID] = &j
	}
	return items, rows.Err()
}
func (s *Store) AttachDocumentJobs(ctx context.Context, items []Tender) error {
	ids := make([]int64, len(items))
	for i, t := range items {
		ids[i] = t.ID
	}
	jobs, err := s.DocumentJobs(ctx, ids)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].DocumentJob = jobs[items[i].ID]
	}
	return nil
}

func (s *Store) QueueAllDocuments(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO tender_document_jobs(tender_id) SELECT id FROM tenders
 ON CONFLICT(tender_id) DO UPDATE SET status='queued',attempts=0,next_attempt_at=now()
 WHERE tender_document_jobs.status IN ('failed','partial') AND tender_document_jobs.attempts>=3`)
	return err
}
