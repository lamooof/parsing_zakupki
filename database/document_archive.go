package database

import "context"

// Archive is the complement of the unfiltered matches view, including legacy rows.
const archivedTender = `NOT EXISTS (SELECT 1 FROM (` + eligibilityScopes + `) scope
 WHERE tender_eligibility(tenders,scope.criteria)->>'state'<>'excluded')`

func (s *Store) TenderArchived(ctx context.Context, id int64) (bool, error) {
	var archived bool
	err := s.db.QueryRowContext(ctx, `SELECT `+archivedTender+` FROM tenders WHERE id=$1`, id).Scan(&archived)
	return archived, err
}

func (s *Store) ArchivedDocumentTenders(ctx context.Context) ([]Tender, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,purchase_number FROM tenders WHERE `+archivedTender+`
 AND EXISTS (SELECT 1 FROM jsonb_array_elements(documents) d WHERE d->>'status' IN ('downloaded','delete_failed'))`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Tender
	for rows.Next() {
		var t Tender
		if err := rows.Scan(&t.ID, &t.PurchaseNumber); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}
