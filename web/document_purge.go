package web

import (
	"context"
	"os"
	"strings"
	"time"

	"zakupki-parser/database"
)

// Caller holds the purge lock; each tender also shares a lock with downloads.
func (s *Server) purgeOldDocuments(ctx context.Context, days int) (purgeResult, error) {
	return s.purgeDocumentFiles(ctx, days, false)
}

func (s *Server) purgeDocumentFiles(ctx context.Context, days int, archivedOnly bool) (purgeResult, error) {
	result := purgeResult{OlderThanDays: days}
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	var items []database.Tender
	var err error
	if archivedOnly {
		items, err = s.store.ArchivedDocumentTenders(ctx)
	} else {
		items, err = s.store.TendersWithDocuments(ctx)
	}
	if err != nil {
		return result, err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		err = s.store.WithDocumentLock(ctx, item.PurchaseNumber, func(ctx context.Context) error {
			if archivedOnly {
				archived, err := s.store.TenderArchived(ctx, item.ID)
				if err != nil || !archived {
					return err
				}
			}
			tender, err := s.store.ByID(ctx, item.ID)
			if err != nil {
				return err
			}
			// Persist the deletion intent before removing files, so a failed final
			// update cannot cause background downloads to resurrect them.
			eligible := make([]int, 0)
			for i, doc := range tender.Documents {
				at, parseErr := time.Parse(time.RFC3339, doc.DownloadedAt)
				if (doc.Status == "downloaded" || doc.Status == "delete_failed") && (archivedOnly || (parseErr == nil && at.Before(cutoff))) {
					eligible = append(eligible, i)
					tender.Documents[i].Status = "delete_failed"
				}
			}
			if len(eligible) == 0 {
				return nil
			}
			if err = s.store.UpdateDocuments(ctx, tender.PurchaseNumber, tender.Documents); err != nil {
				return err
			}
			deleted, failed := 0, 0
			for _, i := range eligible {
				doc := &tender.Documents[i]
				var problems []string
				if doc.Path != "" {
					if err = os.Remove(doc.Path); err != nil && !os.IsNotExist(err) {
						problems = append(problems, "local: "+err.Error())
					} else {
						doc.Path = ""
					}
				}
				if doc.ObjectKey != "" {
					if !s.s3.Enabled() {
						problems = append(problems, "S3 недоступен")
					} else if err = s.s3.Remove(ctx, doc.ObjectKey); err != nil {
						problems = append(problems, "S3: "+err.Error())
					} else {
						doc.ObjectKey = ""
					}
				}
				doc.Error = strings.Join(problems, "; ")
				if len(problems) > 0 {
					doc.Status = "delete_failed"
					failed++
				} else {
					doc.Status = "deleted"
					deleted++
				}
			}
			if err = s.store.UpdateDocuments(ctx, tender.PurchaseNumber, tender.Documents); err != nil {
				return err
			}
			result.Deleted += deleted
			result.Failed += failed
			return nil
		})
		if err != nil {
			result.Failed++
			s.log.Error("очистка документов закупки", "tender_id", item.ID, "error", err)
		}
	}
	return result, ctx.Err()
}
