package database

import (
	"context"
	"encoding/json"
)

// Recheck before counting or sending: a document worker may have just found a closed deadline.
func (s *Store) RunMatches(ctx context.Context, runID int64, items []Tender) ([]Tender, error) {
	out := []Tender{}
	for _, item := range items {
		t, err := s.ByID(ctx, item.ID)
		if err != nil {
			return nil, err
		}
		var raw []byte
		err = s.db.QueryRowContext(ctx, `SELECT tender_eligibility(t,r.request) FROM tenders t,search_runs r WHERE t.id=$1 AND r.id=$2`, t.ID, runID).Scan(&raw)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &t.Eligibility); err != nil {
			return nil, err
		}
		if t.Eligibility.State != "excluded" {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *Store) LinkRunTender(ctx context.Context, runID, tenderID int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO run_tenders(run_id,tender_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, runID, tenderID)
	return err
}
