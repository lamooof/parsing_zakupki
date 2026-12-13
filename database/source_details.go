package database

import (
	"context"
	"database/sql"
	"errors"
	"zakupki-parser/source"
)

func (s *Store) UpdateSourceDetails(ctx context.Context, number, status, deadline, description string) error {
	return s.ObserveSource(ctx, Tender{PurchaseNumber: number, Status: status, EndDate: deadline, ObjectDescription: description})
}

// Merge absent fields without throwing away verified metadata from a full card.
func (s *Store) ObserveSource(ctx context.Context, t Tender) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `UPDATE tenders SET status=COALESCE(NULLIF(NULLIF($2,''),'unknown'),status),end_date=COALESCE(NULLIF($3,''),end_date),object_description=COALESCE(NULLIF($4,''),object_description),publish_date=COALESCE(NULLIF($5,''),publish_date),timezone=COALESCE(NULLIF($6,''),timezone),update_date=COALESCE(NULLIF($7,''),update_date),customer=COALESCE(NULLIF($8,''),customer),ikz=COALESCE(NULLIF($9,''),ikz) WHERE purchase_number=$1 RETURNING COALESCE(status,''),COALESCE(end_date,''),COALESCE(publish_date,''),COALESCE(timezone,'')`, t.PurchaseNumber, t.Status, t.EndDate, t.ObjectDescription, t.PublishDate, t.Timezone, t.UpdateDate, t.Customer, t.IKZ).Scan(&t.Status, &t.EndDate, &t.PublishDate, &t.Timezone)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	d := source.ParseDeadline(t.EndDate, t.Timezone)
	_, err = tx.ExecContext(ctx, `UPDATE tenders SET source_stage=$2,source_deadline_at=$3,source_deadline_date=$4,source_deadline_precision=$5,source_published_date=$6,source_checked_at=now(),source_normalized=true WHERE purchase_number=$1`, t.PurchaseNumber, source.Stage(t.Status), d.At, d.Date, d.Precision, source.Date(t.PublishDate))
	if err != nil {
		return err
	}
	return tx.Commit()
}
