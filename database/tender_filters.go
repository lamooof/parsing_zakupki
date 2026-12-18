package database

import (
	"context"
	"fmt"
)

func tenderWhere(f Filters) (string, []any) {
	q := " WHERE true"
	a := []any{}
	add := func(v any) string { a = append(a, v); return fmt.Sprintf("$%d", len(a)) }
	if f.View != "all" {
		q += " AND EXISTS (SELECT 1 FROM (" + eligibilityScopes + ") scope WHERE true"
		if f.ProfileID > 0 {
			q += " AND scope.profile_id=" + add(f.ProfileID)
		}
		q += " AND tender_eligibility(tenders,scope.criteria)->>'state'<>'excluded')"
	} else if f.ProfileID > 0 {
		q += " AND EXISTS (SELECT 1 FROM profile_tenders pt WHERE pt.tender_id=tenders.id AND pt.profile_id=" + add(f.ProfileID) + ")"
	}

	if f.Status != "" {
		q += " AND status=" + add(f.Status)
	}
	if f.Customer != "" {
		q += " AND customer ILIKE " + add("%"+f.Customer+"%")
	}
	if f.Query != "" {
		p := add("%" + f.Query + "%")
		q += " AND (title ILIKE " + p + " OR purchase_number ILIKE " + p + ")"
	}
	if f.MinPrice != nil {
		q += " AND price >= " + add(*f.MinPrice)
	}
	if f.MaxPrice != nil {
		q += " AND price <= " + add(*f.MaxPrice)
	}
	return q, a
}

func (s *Store) SummaryFiltered(ctx context.Context, f Filters) (Summary, error) {
	where, args := tenderWhere(f)
	var v Summary
	coverage := &v.FutureDocuments
	err := s.db.QueryRowContext(ctx, `WITH filtered AS MATERIALIZED (
 SELECT price,source_published_date,source_stage,source_deadline_date,documents FROM tenders`+where+`
 ), future AS (
 SELECT counts.* FROM filtered f CROSS JOIN LATERAL (
 SELECT count(*) total,count(*) FILTER (WHERE d->>'status'='downloaded'
 AND COALESCE(d->>'object_key',d->>'path','')<>'' AND COALESCE(d->>'sha256','')<>'' AND (d->>'size')::bigint>0) available
 FROM jsonb_array_elements(f.documents) d WHERE d->>'superseded' IS DISTINCT FROM 'true') counts
 WHERE f.source_stage='af' AND f.source_deadline_date>(now() AT TIME ZONE 'Europe/Moscow')::date
 )
 SELECT totals.*,docs.* FROM
 (SELECT COUNT(*),COALESCE(SUM(price),0),COALESCE(MAX(source_published_date)::text,''),
 COUNT(*) FILTER (WHERE source_published_date=(now() AT TIME ZONE 'Europe/Moscow')::date) FROM filtered) totals,
 (SELECT count(*), count(*) FILTER(WHERE available=total AND total>0),
 count(*) FILTER(WHERE available>0 AND available<total), count(*) FILTER(WHERE available=0) FROM future) docs`, args...).Scan(
		&v.Total, &v.TotalPrice, &v.LastPublishDate, &v.Today, &coverage.Total, &coverage.Complete, &coverage.Partial, &coverage.Unavailable)
	return v, err
}
