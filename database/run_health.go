package database

import (
	"context"
	"encoding/json"
	"fmt"
)

func runOutcome(stats []byte, runErr error) (string, string) {
	var counts struct {
		Success int `json:"success"`
		Failed  int `json:"failed"`
	}
	_ = json.Unmarshal(stats, &counts)
	status, message := "completed", ""
	if runErr != nil {
		status, message = "failed", runErr.Error()
	}
	if counts.Failed > 0 {
		if message == "" {
			message = fmt.Sprintf("Обход завершён с ошибками: %d; успешных страниц: %d", counts.Failed, counts.Success)
		}
		status = "failed"
		if counts.Success > 0 {
			status = "partial"
		}
	}
	return status, message
}
func (s *Store) repairRunHealth(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE search_runs SET status='partial',error='В обходе были ошибки загрузки: ' || (stats->>'failed') || '; часть результатов могла не загрузиться'
 WHERE status='completed' AND COALESCE((stats->>'failed')::int,0)>0;
 UPDATE search_profiles p SET last_error=r.error FROM search_runs r
 WHERE r.id=(SELECT max(last.id) FROM search_runs last WHERE last.profile_id=p.id AND last.finished_at IS NOT NULL) AND r.status='partial';`)
	return err
}
