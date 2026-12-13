package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type SearchProfile struct {
	Source                string     `json:"source"`
	MaxPublicationAgeDays int        `json:"max_publication_age_days"`
	ID                    int64      `json:"id"`
	Name                  string     `json:"name"`
	Keywords              []string   `json:"keywords"`
	Depth                 int        `json:"depth"`
	Stages                []string   `json:"stages"`
	PublishDateFrom       string     `json:"publish_date_from,omitempty"`
	PublishDateTo         string     `json:"publish_date_to,omitempty"`
	FullCards             bool       `json:"full_cards"`
	Documents             bool       `json:"documents"`
	IntervalMinutes       int        `json:"interval_minutes"`
	Active                bool       `json:"active"`
	NotificationMode      string     `json:"notification_mode"`
	WebhookURL            string     `json:"webhook_url,omitempty"`
	TelegramChatID        string     `json:"telegram_chat_id,omitempty"`
	TelegramConfigured    bool       `json:"telegram_configured"`
	TelegramToken         []byte     `json:"-"`
	TelegramNonce         []byte     `json:"-"`
	LastRunAt             *time.Time `json:"last_run_at,omitempty"`
	NextRunAt             *time.Time `json:"next_run_at,omitempty"`
	LastError             string     `json:"last_error,omitempty"`
	LastNewCount          int        `json:"last_new_count"`
	CreatedAt             time.Time  `json:"created_at"`
}

type SearchRun struct {
	ID         int64           `json:"id"`
	ProfileID  *int64          `json:"profile_id,omitempty"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	Request    json.RawMessage `json:"request,omitempty"`
	Stats      json.RawMessage `json:"stats,omitempty"`
	Error      string          `json:"error,omitempty"`
	StartedAt  *time.Time      `json:"started_at,omitempty"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
}

type Delivery struct {
	ID        int64
	ProfileID int64
	RunID     int64
	Channel   string
	Payload   json.RawMessage
	Attempts  int
}

const profileColumns = `id,name,keywords::text,depth,stages::text,COALESCE(publish_date_from,''),COALESCE(publish_date_to,''),full_cards,documents,interval_minutes,active,notification_mode,COALESCE(webhook_url,''),COALESCE(telegram_chat_id,''),telegram_token,telegram_nonce,last_run_at,next_run_at,COALESCE(last_error,''),last_new_count,created_at,max_publication_age_days,source`

func scanProfile(scan func(...any) error) (SearchProfile, error) {
	var p SearchProfile
	var keywords, stages string
	var token, nonce []byte
	err := scan(&p.ID, &p.Name, &keywords, &p.Depth, &stages, &p.PublishDateFrom, &p.PublishDateTo, &p.FullCards, &p.Documents, &p.IntervalMinutes, &p.Active, &p.NotificationMode, &p.WebhookURL, &p.TelegramChatID, &token, &nonce, &p.LastRunAt, &p.NextRunAt, &p.LastError, &p.LastNewCount, &p.CreatedAt, &p.MaxPublicationAgeDays, &p.Source)
	if err != nil {
		return p, err
	}
	_ = json.Unmarshal([]byte(keywords), &p.Keywords)
	_ = json.Unmarshal([]byte(stages), &p.Stages)
	p.TelegramToken, p.TelegramNonce = token, nonce
	p.TelegramConfigured = len(token) > 0 && len(nonce) > 0 && p.TelegramChatID != ""
	return p, nil
}

func (s *Store) CreateProfile(ctx context.Context, p SearchProfile) (SearchProfile, error) {
	keywords, _ := json.Marshal(p.Keywords)
	stages, _ := json.Marshal(p.Stages)
	q := `INSERT INTO search_profiles(name,keywords,depth,stages,publish_date_from,publish_date_to,full_cards,documents,interval_minutes,active,notification_mode,webhook_url,telegram_token,telegram_nonce,telegram_chat_id,next_run_at,max_publication_age_days,source)
VALUES($1,$2,$3,$4,NULLIF($5,''),NULLIF($6,''),$7,$8,$9,$10,$11,NULLIF($12,''),$13,$14,NULLIF($15,''),now()+make_interval(mins=>$9),COALESCE(NULLIF($16,0),60),COALESCE(NULLIF($17,''),'tenders')) RETURNING ` + profileColumns
	return scanProfile(s.db.QueryRowContext(ctx, q, p.Name, string(keywords), p.Depth, string(stages), p.PublishDateFrom, p.PublishDateTo, p.FullCards, p.Documents, p.IntervalMinutes, p.Active, p.NotificationMode, p.WebhookURL, p.TelegramToken, p.TelegramNonce, p.TelegramChatID, p.MaxPublicationAgeDays, p.Source).Scan)
}

func (s *Store) ListProfiles(ctx context.Context) ([]SearchProfile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+profileColumns+` FROM search_profiles ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SearchProfile{}
	for rows.Next() {
		p, err := scanProfile(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ProfileByID(ctx context.Context, id int64) (SearchProfile, error) {
	return scanProfile(s.db.QueryRowContext(ctx, `SELECT `+profileColumns+` FROM search_profiles WHERE id=$1`, id).Scan)
}

func (s *Store) SetProfileActive(ctx context.Context, id int64, active bool) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE search_profiles SET active=$2,next_run_at=CASE WHEN $2 THEN now()+make_interval(mins=>interval_minutes) ELSE next_run_at END,updated_at=now() WHERE id=$1`, id, active)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (s *Store) DeleteProfile(ctx context.Context, id int64) (bool, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM search_profiles WHERE id=$1`, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (s *Store) ClaimDueProfiles(ctx context.Context, limit int) ([]SearchProfile, error) {
	if limit <= 0 {
		limit = 20
	}
	q := `WITH due AS (SELECT id FROM search_profiles WHERE active AND next_run_at<=now() ORDER BY next_run_at FOR UPDATE SKIP LOCKED LIMIT $1)
UPDATE search_profiles p SET next_run_at=now()+make_interval(mins=>p.interval_minutes),updated_at=now() FROM due WHERE p.id=due.id RETURNING `
	// profileColumns must be qualified because the CTE also has an id column.
	qualified := `p.id,p.name,p.keywords::text,p.depth,p.stages::text,COALESCE(p.publish_date_from,''),COALESCE(p.publish_date_to,''),p.full_cards,p.documents,p.interval_minutes,p.active,p.notification_mode,COALESCE(p.webhook_url,''),COALESCE(p.telegram_chat_id,''),p.telegram_token,p.telegram_nonce,p.last_run_at,p.next_run_at,COALESCE(p.last_error,''),p.last_new_count,p.created_at,p.max_publication_age_days,p.source`
	rows, err := s.db.QueryContext(ctx, q+qualified, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SearchProfile{}
	for rows.Next() {
		p, err := scanProfile(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) CreateRun(ctx context.Context, profileID *int64, kind string, request any) (int64, error) {
	b, err := json.Marshal(request)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.db.QueryRowContext(ctx, `INSERT INTO search_runs(profile_id,kind,request) VALUES($1,$2,$3) RETURNING id`, profileID, kind, string(b)).Scan(&id)
	return id, err
}

func scanRun(scan func(...any) error) (SearchRun, error) {
	var r SearchRun
	var profileID sql.NullInt64
	var stats []byte
	var errText sql.NullString
	err := scan(&r.ID, &profileID, &r.Kind, &r.Status, &r.Request, &stats, &errText, &r.StartedAt, &r.FinishedAt, &r.CreatedAt)
	if profileID.Valid {
		r.ProfileID = &profileID.Int64
	}
	r.Stats = stats
	r.Error = errText.String
	return r, err
}

const runColumns = `id,profile_id,kind,status,request,stats, error,started_at,finished_at,created_at`

func (s *Store) RunByID(ctx context.Context, id int64) (SearchRun, error) {
	return scanRun(s.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM search_runs WHERE id=$1`, id).Scan)
}

func (s *Store) ListRuns(ctx context.Context, limit int) ([]SearchRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+runColumns+` FROM search_runs ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SearchRun{}
	for rows.Next() {
		r, err := scanRun(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) RecoverPendingRuns(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `UPDATE search_runs SET status='queued',started_at=NULL WHERE status IN ('queued','running') RETURNING id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) StartRun(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE search_runs SET status='running',started_at=now(),error=NULL WHERE id=$1`, id)
	return err
}

func (s *Store) FinishRun(ctx context.Context, id int64, stats any, runErr error, newCount int) error {
	b, _ := json.Marshal(stats)
	status, message := runOutcome(b, runErr)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var profileID sql.NullInt64
	if err = tx.QueryRowContext(ctx, `UPDATE search_runs SET status=$2,stats=$3,error=NULLIF($4,''),finished_at=now() WHERE id=$1 RETURNING profile_id`, id, status, string(b), message).Scan(&profileID); err != nil {
		return err
	}
	if profileID.Valid {
		_, err = tx.ExecContext(ctx, `UPDATE search_profiles SET last_run_at=now(),last_error=$2,last_new_count=$3,updated_at=now() WHERE id=$1`, profileID.Int64, message, newCount)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) LinkProfileTender(ctx context.Context, profileID, tenderID, runID int64) (bool, error) {
	_, err := s.db.ExecContext(ctx, `INSERT INTO profile_tenders(profile_id,tender_id,first_seen_run_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, profileID, tenderID, runID)
	if err != nil {
		return false, err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE profile_tenders pt SET match_seen=true FROM tenders t,search_runs r WHERE pt.profile_id=$1 AND pt.tender_id=$2 AND t.id=pt.tender_id AND r.id=$3 AND NOT pt.match_seen AND tender_eligibility(t,r.request)->>'state'<>'excluded'`, profileID, tenderID, runID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (s *Store) CreateDelivery(ctx context.Context, profileID, runID int64, channel string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO notification_deliveries(profile_id,run_id,channel,payload) VALUES($1,$2,$3,$4)`, profileID, runID, channel, string(b))
	return err
}

func (s *Store) PendingDeliveries(ctx context.Context, limit int) ([]Delivery, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,profile_id,COALESCE(run_id,0),channel,payload,attempts FROM notification_deliveries WHERE status='pending' AND attempts<3 AND next_attempt_at<=now() ORDER BY created_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Delivery
	for rows.Next() {
		var d Delivery
		if err := rows.Scan(&d.ID, &d.ProfileID, &d.RunID, &d.Channel, &d.Payload, &d.Attempts); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) FinishDelivery(ctx context.Context, id int64, sendErr error) error {
	if sendErr == nil {
		_, err := s.db.ExecContext(ctx, `UPDATE notification_deliveries SET status='sent',attempts=attempts+1,error=NULL,sent_at=now() WHERE id=$1`, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE notification_deliveries SET attempts=attempts+1,error=$2,next_attempt_at=now()+make_interval(mins=>LEAST(60,5*(attempts+1))),status=CASE WHEN attempts+1>=3 THEN 'failed' ELSE 'pending' END WHERE id=$1`, id, sendErr.Error())
	return err
}

func IsNotFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func (s *Store) UpdateProfile(ctx context.Context, p SearchProfile, keepTelegram bool) (SearchProfile, error) {
	keywords, _ := json.Marshal(p.Keywords)
	stages, _ := json.Marshal(p.Stages)
	q := `UPDATE search_profiles SET name=$2,keywords=$3,depth=$4,stages=$5,publish_date_from=NULLIF($6,''),publish_date_to=NULLIF($7,''),full_cards=$8,documents=$9,interval_minutes=$10,notification_mode=$11,webhook_url=NULLIF($12,''),telegram_token=CASE WHEN $16 THEN telegram_token ELSE $13::bytea END,telegram_nonce=CASE WHEN $16 THEN telegram_nonce ELSE $14::bytea END,telegram_chat_id=NULLIF($15,''),max_publication_age_days=COALESCE(NULLIF($17,0),60),updated_at=now() WHERE id=$1 RETURNING ` + profileColumns
	return scanProfile(s.db.QueryRowContext(ctx, q, p.ID, p.Name, string(keywords), p.Depth, string(stages), p.PublishDateFrom, p.PublishDateTo, p.FullCards, p.Documents, p.IntervalMinutes, p.NotificationMode, p.WebhookURL, p.TelegramToken, p.TelegramNonce, p.TelegramChatID, keepTelegram, p.MaxPublicationAgeDays).Scan)
}
