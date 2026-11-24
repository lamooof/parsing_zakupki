package parser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"zakupki-parser/database"
	"zakupki-parser/storage"
)

// OffloadDocument makes S3 the only copy: uploads the local file when needed and
// removes it from disk once the object is confirmed. Without S3 it does nothing.
func OffloadDocument(ctx context.Context, s3 *storage.S3, purchaseNumber string, doc *database.Document) error {
	if !s3.Enabled() || doc.Path == "" {
		return nil
	}
	if doc.ObjectKey == "" {
		key := filepath.ToSlash(filepath.Join(purchaseNumber, filepath.Base(doc.Path)))
		if err := s3.Upload(ctx, doc.Path, key, doc.ContentType); err != nil {
			doc.Error = "S3: " + err.Error()
			return err
		}
		doc.ObjectKey, doc.Error = key, ""
	} else if size, err := s3.Stat(ctx, doc.ObjectKey); err != nil {
		return err
	} else if doc.Size > 0 && size != doc.Size {
		return fmt.Errorf("S3 object %s size %d, expected %d", doc.ObjectKey, size, doc.Size)
	}
	if err := os.Remove(doc.Path); err != nil && !os.IsNotExist(err) {
		return err
	}
	doc.Path = ""
	return nil
}

// removeStoredCopies deletes files of a document record that was replaced.
func removeStoredCopies(ctx context.Context, s3 *storage.S3, old, current database.Document) {
	if old.Path != "" && old.Path != current.Path {
		_ = os.Remove(old.Path)
	}
	if old.ObjectKey != "" && old.ObjectKey != current.ObjectKey && s3.Enabled() {
		_ = s3.Remove(ctx, old.ObjectKey)
	}
}
