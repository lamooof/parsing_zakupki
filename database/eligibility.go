package database

import (
	"context"
	"encoding/json"
	"zakupki-parser/source"
)

type Eligibility struct {
	State     string  `json:"state"`
	Reason    string  `json:"reason"`
	CheckedAt *string `json:"checked_at"`
}

const eligibilityScopes = `SELECT ` + profileCriteria + ` AS criteria,p.id AS profile_id FROM profile_tenders pt JOIN search_profiles p ON p.id=pt.profile_id WHERE pt.tender_id=tenders.id UNION ALL SELECT r.request,NULL::bigint FROM run_tenders rt JOIN search_runs r ON r.id=rt.run_id WHERE rt.tender_id=tenders.id AND r.profile_id IS NULL AND r.kind='one_shot'`

const profileCriteria = `jsonb_build_object('stages',p.stages,'publish_date_from',p.publish_date_from,'publish_date_to',p.publish_date_to,'max_publication_age_days',p.max_publication_age_days)`

func (s *Store) initEligibility(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `ALTER TABLE tenders ADD COLUMN IF NOT EXISTS source_stage text NOT NULL DEFAULT 'unknown', ADD COLUMN IF NOT EXISTS source_deadline_at timestamptz, ADD COLUMN IF NOT EXISTS source_deadline_date date, ADD COLUMN IF NOT EXISTS source_deadline_precision text NOT NULL DEFAULT '', ADD COLUMN IF NOT EXISTS source_published_date date, ADD COLUMN IF NOT EXISTS source_checked_at timestamptz, ADD COLUMN IF NOT EXISTS source_normalized boolean NOT NULL DEFAULT false;
 ALTER TABLE search_profiles ADD COLUMN IF NOT EXISTS max_publication_age_days integer NOT NULL DEFAULT 60 CHECK(max_publication_age_days BETWEEN 1 AND 365);
 ALTER TABLE tenders ALTER COLUMN status SET DEFAULT 'unknown';
 CREATE TABLE IF NOT EXISTS run_tenders(run_id bigint NOT NULL REFERENCES search_runs(id) ON DELETE CASCADE,tender_id bigint NOT NULL REFERENCES tenders(id) ON DELETE CASCADE,PRIMARY KEY(run_id,tender_id));
 CREATE INDEX IF NOT EXISTS idx_run_tenders_tender ON run_tenders(tender_id);
 CREATE INDEX IF NOT EXISTS idx_profile_tenders_tender ON profile_tenders(tender_id);
 ALTER TABLE profile_tenders ADD COLUMN IF NOT EXISTS match_seen boolean NOT NULL DEFAULT true;
 ALTER TABLE profile_tenders ALTER COLUMN match_seen SET DEFAULT false;`)
	if err != nil {
		return err
	}
	var items []Tender
	// Migrate in bounded batches; a separate marker makes repeated Init calls harmless.
	for {
		rows, e := s.db.QueryContext(ctx, `SELECT purchase_number,COALESCE(status,''),COALESCE(end_date,''),COALESCE(publish_date,''),COALESCE(timezone,'') FROM tenders WHERE NOT source_normalized LIMIT 200`)
		if e != nil {
			return e
		}
		items = nil
		for rows.Next() {
			var t Tender
			if e = rows.Scan(&t.PurchaseNumber, &t.Status, &t.EndDate, &t.PublishDate, &t.Timezone); e != nil {
				rows.Close()
				return e
			}
			items = append(items, t)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		if len(items) == 0 {
			break
		}
		for _, t := range items {
			d := source.ParseDeadline(t.EndDate, t.Timezone)
			_, e = s.db.ExecContext(ctx, `UPDATE tenders SET source_stage=$2,source_deadline_at=$3,source_deadline_date=$4,source_deadline_precision=$5,source_published_date=$6,source_normalized=true WHERE purchase_number=$1`, t.PurchaseNumber, source.Stage(t.Status), d.At, d.Date, d.Precision, source.Date(t.PublishDate))
			if e != nil {
				return e
			}
		}
	}
	_, err = s.db.ExecContext(ctx, eligibilityFunction)
	return err
}

// One predicate serves list, count, notification admission and API explanations.
const eligibilityFunction = `CREATE OR REPLACE FUNCTION tender_eligibility(t tenders, criteria jsonb) RETURNS jsonb LANGUAGE plpgsql STABLE AS $$
DECLARE stages jsonb:=COALESCE(NULLIF(NULLIF(criteria->'stages','[]'::jsonb),'null'::jsonb),'["af"]'::jsonb); state text:='accepted'; reason text:='Соответствует условиям мониторинга';
BEGIN
 IF t.source_published_date IS NULL THEN
  state:='excluded';reason:='Дата публикации неизвестна: доступно только в архиве';
 ELSIF t.source_published_date<(now() AT TIME ZONE 'Europe/Moscow')::date-COALESCE(NULLIF((criteria->>'max_publication_age_days')::integer,0),60) THEN
  state:='excluded';reason:='Публикация старше '||COALESCE(NULLIF((criteria->>'max_publication_age_days')::integer,0),60)||' дней';
 ELSIF t.source_stage<>'unknown' AND NOT stages ? t.source_stage THEN
  state:='excluded';reason:='Этап закупки не входит в условия мониторинга';
 ELSIF stages ? 'af' AND (t.source_stage='af' OR (t.source_stage='unknown' AND jsonb_array_length(stages)=1)) AND
  ((t.source_deadline_precision='time' AND t.source_deadline_at<=now()) OR (t.source_deadline_precision='date' AND t.source_deadline_date<(now() AT TIME ZONE 'Europe/Moscow')::date)) THEN
  state:='excluded';reason:='Срок подачи заявок истёк';
 ELSIF (NULLIF(criteria->>'publish_date_from','') IS NOT NULL AND t.source_published_date<(criteria->>'publish_date_from')::date) OR
       (NULLIF(criteria->>'publish_date_to','') IS NOT NULL AND t.source_published_date>(criteria->>'publish_date_to')::date) THEN
  state:='excluded';reason:='Дата публикации вне условий мониторинга';
 ELSIF t.source_stage='unknown' THEN state:='unverified';reason:='Этап закупки не подтверждён';
 ELSIF t.source_stage='af' AND (t.source_deadline_precision='' OR (t.source_deadline_precision='date' AND t.source_deadline_date=(now() AT TIME ZONE 'Europe/Moscow')::date)) THEN
  state:='unverified';reason:='Точный срок подачи заявок не подтверждён';
 END IF;
 RETURN jsonb_build_object('state',state,'reason',reason,'checked_at',t.source_checked_at);
END $$;`

func (s *Store) AttachEligibility(ctx context.Context, items []Tender, profileID int64) error {
	for i := range items {
		var raw []byte
		err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT tender_eligibility(tenders,scope.criteria) FROM (`+eligibilityScopes+`) scope WHERE ($2::bigint=0 OR scope.profile_id=$2) ORDER BY CASE tender_eligibility(tenders,scope.criteria)->>'state' WHEN 'accepted' THEN 0 WHEN 'unverified' THEN 1 ELSE 2 END LIMIT 1),tender_eligibility(tenders,'{}')) FROM tenders WHERE id=$1`, items[i].ID, profileID).Scan(&raw)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &items[i].Eligibility); err != nil {
			return err
		}
	}
	return nil
}
