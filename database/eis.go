package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"zakupki-parser/source"
)

type EISNotice struct {
	Tender       Tender
	Revision     time.Time
	Cancelled    bool
	Positions223 []string
}

type EISBatch struct {
	Region, Kind, Day string
	Archive           string
}

func (s *Store) initEIS(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS eis_batches (
	region text NOT NULL, kind text NOT NULL, day date NOT NULL,
	requested_at timestamptz,
	completed_at timestamptz, retry_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (region, kind, day)
);
ALTER TABLE eis_batches ADD COLUMN IF NOT EXISTS pending text[] NOT NULL DEFAULT '{}';
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='eis_batches' AND column_name='archive') THEN
 UPDATE eis_batches SET completed_at=NULL,retry_at=now();
 ALTER TABLE eis_batches DROP COLUMN archive;
 END IF;
END $$;
CREATE INDEX IF NOT EXISTS eis_batches_retry ON eis_batches (retry_at, day DESC);
`)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS eis_plans (
 number text PRIMARY KEY, version integer NOT NULL, region text NOT NULL, published date NOT NULL,
 inn text NOT NULL, positions jsonb NOT NULL
);
ALTER TABLE eis_plans ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT '44:tenderPlan2020';
CREATE INDEX IF NOT EXISTS eis_plans_inn ON eis_plans(inn);
CREATE TABLE IF NOT EXISTS eis_notices (
	number text PRIMARY KEY, revision timestamptz NOT NULL, published date,
	region text NOT NULL, kind text NOT NULL, stage text NOT NULL, data jsonb
);
CREATE INDEX IF NOT EXISTS eis_notices_date ON eis_notices (published DESC);
CREATE INDEX IF NOT EXISTS eis_notices_search ON eis_notices USING gin
	(to_tsvector('russian', COALESCE(data->>'title','') || ' ' || COALESCE(data->>'object_description','')));
CREATE INDEX IF NOT EXISTS eis_notices_positions223 ON eis_notices USING gin ((data->'_positions223'));
CREATE INDEX IF NOT EXISTS eis_notices_ikz ON eis_notices ((data->>'_ikz'));
`)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `ALTER TABLE tenders ADD COLUMN IF NOT EXISTS eis_revision timestamptz;
`)
	return err
}

func (s *Store) PrepareEISBatches(ctx context.Context, regions, kinds []string, from, to string) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO eis_batches (region,kind,day)
SELECT region,kind,day::date FROM unnest($1::text[]) AS region
CROSS JOIN unnest($2::text[]) AS kind
CROSS JOIN generate_series($3::date::timestamp,$4::date::timestamp,interval '1 day') AS day
ON CONFLICT DO NOTHING`, regions, kinds, from, to)
	return err
}

func (s *Store) NextEISBatch(ctx context.Context, regions, kinds []string, from, today string, oldestFirst bool) (EISBatch, error) {
	var b EISBatch
	err := s.db.QueryRowContext(ctx, `
WITH next AS (
	SELECT region,kind,day FROM eis_batches
	WHERE region=ANY($1) AND kind=ANY($2) AND day BETWEEN $3::date AND $4::date
	AND retry_at<=now()
	AND (completed_at IS NULL OR day=$4::date OR (day=$4::date-1 AND (completed_at AT TIME ZONE 'Europe/Moscow')::date<$4::date))
	ORDER BY (cardinality(pending)>0 AND requested_at>now()-interval '30 minutes') DESC,
	 CASE WHEN $5 THEN day END ASC, day DESC, retry_at, region, kind
	LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE eis_batches b SET retry_at=now()+interval '15 minutes' FROM next
WHERE (b.region,b.kind,b.day)=(next.region,next.kind,next.day)
RETURNING b.region,b.kind,b.day::text,CASE WHEN requested_at>now()-interval '30 minutes' THEN COALESCE(pending[1],'') ELSE '' END`,
		regions, kinds, from, today, oldestFirst).Scan(&b.Region, &b.Kind, &b.Day, &b.Archive)
	return b, err
}

// Release a failed request early, preserving the remaining archive URLs.
func (s *Store) RetryEISBatch(ctx context.Context, b EISBatch) error {
	_, err := s.db.ExecContext(ctx, `UPDATE eis_batches SET retry_at=now()+interval '1 minute'
	WHERE (region,kind,day)=($1,$2,$3::date)`, b.Region, b.Kind, b.Day)
	return err
}

func (s *Store) SetEISArchives(ctx context.Context, b EISBatch, urls []string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE eis_batches
 SET pending=COALESCE($4::text[],'{}'),requested_at=now(),
 completed_at=CASE WHEN COALESCE(cardinality($4),0)=0 THEN now() END,
 retry_at=CASE WHEN COALESCE(cardinality($4),0)=0 THEN now()+interval '2 hours' ELSE now() END
 WHERE (region,kind,day)=($1,$2,$3::date)`, b.Region, b.Kind, b.Day, urls)
	return err
}

func finishArchive(ctx context.Context, tx *sql.Tx, b EISBatch) error {
	_, err := tx.ExecContext(ctx, `UPDATE eis_batches SET pending=pending[2:],
 completed_at=CASE WHEN cardinality(pending)=1 THEN now() END,
 retry_at=CASE WHEN cardinality(pending)=1 THEN now()+interval '2 hours' ELSE now() END
 WHERE (region,kind,day)=($1,$2,$3::date) AND pending[1]=$4`, b.Region, b.Kind, b.Day, b.Archive)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ImportEISBatch(ctx context.Context, b EISBatch, decode func(func(EISNotice) error) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = decode(func(n EISNotice) error {
		t := n.Tender
		if n.Cancelled {
			result, err := tx.ExecContext(ctx, `
INSERT INTO eis_notices (number,revision,region,kind,stage) VALUES ($1,$2,$3,$4,'pa')
ON CONFLICT (number) DO UPDATE SET revision=excluded.revision,stage='pa'
WHERE eis_notices.revision<=excluded.revision`, t.PurchaseNumber, n.Revision, b.Region, b.Kind)
			if err != nil {
				return err
			}
			changed, err := result.RowsAffected()
			if err != nil || changed == 0 {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE tenders SET status='Закупка отменена',source_stage='pa',
source_checked_at=now(),eis_revision=$2,update_date=$3
WHERE purchase_number=$1 AND COALESCE(eis_revision,source_checked_at,'-infinity')<=$2`,
				t.PurchaseNumber, n.Revision, n.Revision.Format(time.RFC3339Nano))
			return err
		}
		data, err := json.Marshal(struct {
			Tender
			IKZ       string   `json:"_ikz,omitempty"`
			Positions []string `json:"_positions223,omitempty"`
		}{t, t.IKZ, n.Positions223})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO eis_notices (number,revision,published,region,kind,stage,data)
VALUES ($1,$2,$3::date,$4,$5,$6,$7)
ON CONFLICT (number) DO UPDATE SET
 revision=GREATEST(eis_notices.revision,excluded.revision), published=LEAST(eis_notices.published,excluded.published),
 region=excluded.region,kind=excluded.kind,data=jsonb_set(excluded.data,'{publish_date}',to_jsonb(LEAST(eis_notices.published,excluded.published))),
 stage=CASE WHEN eis_notices.stage='pa' AND eis_notices.revision>=excluded.revision THEN 'pa' ELSE excluded.stage END
WHERE eis_notices.data IS NULL OR eis_notices.revision<excluded.revision`,
			t.PurchaseNumber, n.Revision, t.PublishDate, b.Region, b.Kind, source.Stage(t.Status), string(data))
		if err != nil {
			return err
		}
		return updateEISTender(ctx, tx, n)
	})
	if err != nil {
		return err
	}
	return finishArchive(ctx, tx, b)
}

func (s *Store) EISCoverage(ctx context.Context, regions, kinds []string, from, today string) (int, int, error) {
	var completed, total int
	err := s.db.QueryRowContext(ctx, `
SELECT count(b.completed_at),count(*)
FROM unnest($1::text[]) r(region) CROSS JOIN unnest($2::text[]) k(kind)
CROSS JOIN generate_series($3::date::timestamp,$4::date::timestamp,interval '1 day') d(day)
LEFT JOIN eis_batches b ON (b.region,b.kind,b.day)=(r.region,k.kind,d.day::date)`,
		regions, kinds, from, today).Scan(&completed, &total)
	return completed, total, err
}

func (s *Store) SearchEIS(ctx context.Context, regions, kinds, stages []string, keyword, from, to string, limit int) ([]EISNotice, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT data, revision, stage='pa' FROM eis_notices
WHERE data IS NOT NULL AND region=ANY($1) AND kind=ANY($2)
AND (stage=ANY($3) OR stage='unknown')
AND published BETWEEN $5::date AND $6::date
AND (to_tsvector('russian', COALESCE(data->>'title','') || ' ' || COALESCE(data->>'object_description','')) @@ plainto_tsquery('russian',$4)
	OR strpos(lower(data->>'title'),lower($4))>0)
ORDER BY revision DESC, number LIMIT NULLIF($7,0)`, regions, kinds, stages, keyword, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var notices []EISNotice
	for rows.Next() {
		var n EISNotice
		var raw []byte
		if err := rows.Scan(&raw, &n.Revision, &n.Cancelled); err != nil {
			return nil, err
		}
		var item struct {
			Tender
			IKZ string `json:"_ikz"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		n.Tender, n.Tender.IKZ = item.Tender, item.IKZ
		notices = append(notices, n)
	}
	return notices, rows.Err()
}

func updateEISTender(ctx context.Context, tx *sql.Tx, n EISNotice) error {
	t := n.Tender
	d := source.ParseDeadline(t.EndDate, t.Timezone)
	_, err := tx.ExecContext(ctx, `
UPDATE tenders t SET price=$12, nmck=$12,price_str=$13,ikz=COALESCE(NULLIF($14,''),t.ikz),
customer_inn=COALESCE(NULLIF($15,''),t.customer_inn),title=$3, customer=COALESCE(NULLIF($4,''),t.customer),
status=COALESCE(NULLIF(NULLIF($5,''),'unknown'),t.status), source_stage=CASE WHEN $6='unknown' THEN t.source_stage ELSE $6 END,
end_date=COALESCE(NULLIF($7,''),t.end_date), source_deadline_at=CASE WHEN $7='' THEN t.source_deadline_at ELSE $8 END,
source_deadline_date=COALESCE($9,t.source_deadline_date), source_deadline_precision=COALESCE(NULLIF($10,''),t.source_deadline_precision),
	source_checked_at=now(), eis_revision=$2, update_date=$11,
	publish_date=LEAST(t.source_published_date,n.published)::text, source_published_date=LEAST(t.source_published_date,n.published)
FROM eis_notices n
WHERE t.purchase_number=$1 AND n.number=$1 AND n.revision=$2 AND n.stage=$6
AND COALESCE(t.eis_revision,'-infinity')<$2`,
		t.PurchaseNumber, n.Revision, t.Title, t.Customer, t.Status, source.Stage(t.Status),
		t.EndDate, d.At, d.Date, d.Precision, t.UpdateDate, t.Price, t.PriceString, t.IKZ, t.CustomerINN)
	return err
}

func (s *Store) SaveEISMatch(ctx context.Context, n EISNotice) (Tender, bool, error) {
	t := n.Tender
	if n.Cancelled {
		t.Status = "Закупка отменена"
		t.UpdateDate = n.Revision.Format(time.RFC3339Nano)
	}
	if err := normalize(&t); err != nil {
		return Tender{}, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tender{}, false, err
	}
	defer tx.Rollback()
	// Serialize promotion with changes to this notice made by the importer.
	var revision time.Time
	var cancelled bool
	if err := tx.QueryRowContext(ctx, `SELECT revision,stage='pa' FROM eis_notices WHERE number=$1 FOR SHARE`, t.PurchaseNumber).Scan(&revision, &cancelled); err != nil {
		return Tender{}, false, err
	}
	if !revision.Equal(n.Revision) || cancelled != n.Cancelled {
		return Tender{}, false, nil
	}
	err = tx.QueryRowContext(ctx, insertSQL, insertArgs(t)...).Scan(&t.ID)
	fresh := err == nil
	if err == sql.ErrNoRows {
		t, err = scanTender(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM tenders WHERE purchase_number=$1`, t.PurchaseNumber).Scan)
	} else if err == nil {
		_, err = tx.ExecContext(ctx, `UPDATE tenders SET eis_revision=$2 WHERE id=$1`, t.ID, n.Revision)
	}
	if err != nil {
		return Tender{}, false, err
	}
	return t, fresh, tx.Commit()
}

func (s *Store) EISDocuments(ctx context.Context, number string) ([]Document, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT data->'documents' FROM eis_notices WHERE number=$1`, number).Scan(&raw)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var docs []Document
	err = json.Unmarshal(raw, &docs)
	return docs, err
}
