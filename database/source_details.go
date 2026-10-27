package database

import "context"

func (s *Store) UpdateSourceDetails(ctx context.Context, number, status, deadline, description string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tenders SET status=COALESCE(NULLIF($2,''),status),end_date=COALESCE(NULLIF($3,''),end_date),object_description=COALESCE(NULLIF($4,''),object_description) WHERE purchase_number=$1`, number, status, deadline, description)
	return err
}
