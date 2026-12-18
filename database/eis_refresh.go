package database

import (
	"context"
	"database/sql"
	"encoding/json"

	"zakupki-parser/source"
)

// Preserve indices and storage keys for previously published links. A later
// edition can restore a URL, so superseded is recalculated on each revision.
const mergeDocumentsSQL = `CREATE OR REPLACE FUNCTION eis_documents(stored jsonb, latest jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
 WITH old AS (SELECT d,i FROM jsonb_array_elements(stored) WITH ORDINALITY AS x(d,i)),
 fresh AS (SELECT DISTINCT ON (d->>'url') d,i FROM jsonb_array_elements(latest)
 WITH ORDINALITY AS x(d,i) ORDER BY d->>'url',i)
 SELECT jsonb_agg(
 CASE WHEN old.d IS NULL THEN fresh.d || '{"status":"pending"}'::jsonb
      WHEN fresh.d IS NULL THEN old.d || '{"superseded":true}'::jsonb
      ELSE (old.d-'superseded') || fresh.d END
 ORDER BY old.i NULLS LAST,fresh.i)
 FROM old FULL JOIN fresh ON old.d->>'url'=fresh.d->>'url'
$$;`

func (s *Store) initEISRefresh(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, mergeDocumentsSQL+`
 ALTER TABLE tenders ADD COLUMN IF NOT EXISTS eis_kind text, ADD COLUMN IF NOT EXISTS eis_documents_updated_at timestamptz;
 ALTER TABLE tender_document_jobs ADD COLUMN IF NOT EXISTS retry_limited boolean NOT NULL DEFAULT false;`)
	if err != nil {
		return err
	}
	// Backfill once per indexed tender. Do not turn a migration into a fresh observation.
	rows, err := tx.QueryContext(ctx, `SELECT n.data,n.revision FROM tenders t JOIN eis_notices n ON n.number=t.purchase_number
 WHERE t.eis_kind IS NULL AND n.data IS NOT NULL AND n.stage<>'pa'
 AND (t.eis_revision=n.revision OR (t.eis_revision IS NULL AND n.revision>=COALESCE(t.source_checked_at,'-infinity')))`)
	if err != nil {
		return err
	}
	var notices []EISNotice
	for rows.Next() {
		var raw []byte
		var n EISNotice
		if err = rows.Scan(&raw, &n.Revision); err != nil {
			rows.Close()
			return err
		}
		if err = json.Unmarshal(raw, &n.Tender); err != nil {
			rows.Close()
			return err
		}
		notices = append(notices, n)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, n := range notices {
		if err = updateEISTender(ctx, tx, n, true); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func updateEISTender(ctx context.Context, tx *sql.Tx, n EISNotice, backfill bool) error {
	t := n.Tender
	d := source.ParseDeadline(t.EndDate, t.Timezone)
	_, err := tx.ExecContext(ctx, `
 UPDATE tenders t SET price=$12,nmck=$12,price_str=$13,ikz=COALESCE(NULLIF(n.data->>'_ikz',''),t.ikz),
 customer_inn=COALESCE(NULLIF(n.data->>'customer_inn',''),t.customer_inn),title=$3,customer=COALESCE(NULLIF($4,''),t.customer),
 customer_kpp=COALESCE(n.data->>'customer_kpp',t.customer_kpp),url=n.data->>'url',
 law=n.data->>'law',procedure_type=n.data->>'procedure_type',timezone=n.data->>'timezone',
 region=n.data->>'region',object_description=COALESCE(n.data->>'object_description',t.object_description),
 documents=eis_documents(t.documents,n.data->'documents'),eis_kind=n.kind,
 eis_documents_updated_at=CASE WHEN NOT $14 OR EXISTS (
 SELECT FROM jsonb_array_elements(n.data->'documents') f WHERE NOT EXISTS (
 SELECT FROM jsonb_array_elements(t.documents) d WHERE d->>'url'=f->>'url' AND d->>'status'='downloaded'))
 THEN now() ELSE t.eis_documents_updated_at END,
 status=$5,source_stage=$6,end_date=$7,source_deadline_at=$8,source_deadline_date=$9,source_deadline_precision=$10,
 source_checked_at=CASE WHEN t.eis_revision=$2 OR $14 THEN t.source_checked_at ELSE now() END,
 eis_revision=$2,update_date=$11,publish_date=LEAST(t.source_published_date,n.published)::text,
 source_published_date=LEAST(t.source_published_date,n.published)
 FROM eis_notices n WHERE t.purchase_number=$1 AND n.number=$1 AND n.revision=$2 AND n.stage=$6
 AND (COALESCE(t.eis_revision,'-infinity')<$2 OR (t.eis_revision=$2 AND t.eis_kind IS NULL))`,
		t.PurchaseNumber, n.Revision, t.Title, t.Customer, t.Status, source.Stage(t.Status),
		t.EndDate, d.At, d.Date, d.Precision, t.UpdateDate, t.Price, t.PriceString, backfill)
	return err
}
