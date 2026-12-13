package database

import (
	"context"
	"encoding/json"
)

func (s *Store) PlanFeed(ctx context.Context, profileID int64, q string, offset int) ([]PlanPosition, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT p.id,p.data,COALESCE(p.data->>'notice_url',n.url,t.url,''),hits.matches
FROM plan_positions p
LEFT JOIN eis_plans current_plan ON current_plan.number=p.plan_key
JOIN LATERAL (
	SELECT jsonb_agg(DISTINCT hit.value) matches
	FROM profile_plan_positions m CROSS JOIN LATERAL jsonb_array_elements_text(m.matches) hit
	WHERE m.position_id=p.id AND ($1=0 OR m.profile_id=$1)
) hits ON hits.matches IS NOT NULL
LEFT JOIN LATERAL (SELECT data->>'url' AS url FROM eis_notices WHERE data->>'_ikz'=p.data->>'ikz' OR (p.law='223' AND (data->'_positions223') ? p.position_key) ORDER BY revision DESC LIMIT 1) n ON true
LEFT JOIN LATERAL (SELECT url FROM tenders WHERE ikz=p.data->>'ikz' ORDER BY id LIMIT 1) t ON true
WHERE (current_plan.number IS NULL OR current_plan.positions @> jsonb_build_array(jsonb_build_object('key',p.position_key)))
 AND ($2='' OR strpos(lower(p.data->>'title'), lower($2))>0
	OR strpos(lower(p.data->>'customer'), lower($2))>0 OR strpos(p.data->>'inn', $2)>0)
ORDER BY p.updated_at DESC,p.id DESC LIMIT 51 OFFSET $3`, profileID, q, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []PlanPosition{}
	for rows.Next() {
		var id int64
		var data, matches []byte
		var notice string
		if err = rows.Scan(&id, &data, &notice, &matches); err != nil {
			return nil, err
		}
		var item PlanPosition
		if err = json.Unmarshal(data, &item); err != nil {
			return nil, err
		}
		item.ID, item.NoticeURL = id, notice
		if item.Matches, err = decodePlanMatches(matches); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) PlanNoticeExists(ctx context.Context, positionID int64) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM plan_positions p
		WHERE p.id=$1 AND (p.data ? 'notice_url' OR EXISTS(SELECT 1 FROM eis_notices WHERE data->>'_ikz'=p.data->>'ikz' OR (p.law='223' AND (data->'_positions223') ? p.position_key)) OR EXISTS(SELECT 1 FROM tenders t WHERE t.ikz=p.data->>'ikz')))`, positionID).Scan(&exists)
	return exists, err
}
