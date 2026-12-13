package database

import (
	"context"
	"encoding/json"
)

type EISPlan struct {
	Number, INN string
	Version     int
	Positions   []PlanPosition
}

func (s *Store) ImportEISPlans(ctx context.Context, b EISBatch, decode func(func(EISPlan) error) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = decode(func(p EISPlan) error {
		if p.Positions == nil {
			p.Positions = []PlanPosition{}
		}
		raw, err := json.Marshal(p.Positions)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO eis_plans(number,version,region,published,inn,positions,kind)
 VALUES($1,$2,$3,$4::date,$5,$6,$7)
 ON CONFLICT(number) DO UPDATE SET version=excluded.version,region=excluded.region,
 published=excluded.published,inn=excluded.inn,positions=excluded.positions,kind=excluded.kind
 WHERE eis_plans.version<excluded.version OR (eis_plans.version=excluded.version
 AND eis_plans.kind='223:purchasePlanCutted' AND excluded.kind='223:purchasePlan')`, p.Number, p.Version, b.Region, b.Day, p.INN, string(raw), b.Kind)
		return err
	})
	if err != nil {
		return err
	}
	return finishArchive(ctx, tx, b)
}

func (s *Store) SearchEISPlans(ctx context.Context, regions, kinds, terms []string, customers bool, from string) ([]PlanPosition, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT pos, hits.matches FROM eis_plans p
 CROSS JOIN LATERAL jsonb_array_elements(p.positions) pos
 JOIN LATERAL (SELECT jsonb_agg(term) matches FROM unnest($2::text[]) term
 WHERE CASE WHEN $3 THEN term=p.inn ELSE
 strpos(lower(pos->>'title'),lower(term))>0 OR to_tsvector('russian',pos->>'title') @@ plainto_tsquery('russian',term) END
 ) hits ON hits.matches IS NOT NULL
 WHERE p.kind=ANY($5) AND p.region=ANY($1) AND p.published>=$4::date AND (NOT $3 OR p.inn=ANY($2))
 ORDER BY p.published DESC,p.number`, regions, terms, customers, from, kinds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []PlanPosition
	for rows.Next() {
		var item PlanPosition
		var data, matches []byte
		if err = rows.Scan(&data, &matches); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &item); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(matches, &item.Matches); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
