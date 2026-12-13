package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const (
	PlanKeywords  = "plans"
	PlanCustomers = "customers"
)

type PlanPosition struct {
	ID          int64    `json:"id,omitempty"`
	Key         string   `json:"key"`
	Law         string   `json:"law"`
	PlanKey     string   `json:"plan_key"`
	Number      string   `json:"number,omitempty"`
	IKZ         string   `json:"ikz,omitempty"`
	Title       string   `json:"title"`
	Amount      string   `json:"amount,omitempty"`
	Period      string   `json:"period,omitempty"`
	Updated     string   `json:"updated,omitempty"`
	URL         string   `json:"url"`
	Customer    string   `json:"customer,omitempty"`
	INN         string   `json:"inn,omitempty"`
	CustomerURL string   `json:"customer_url,omitempty"`
	Phone       string   `json:"phone,omitempty"`
	Email       string   `json:"email,omitempty"`
	NoticeURL   string   `json:"notice_url,omitempty"`
	Matches     []string `json:"matches,omitempty"`
}

type PlanNotification struct {
	Type        string         `json:"type"`
	Event       string         `json:"event"`
	ProfileID   int64          `json:"profile_id"`
	ProfileName string         `json:"profile_name"`
	RunID       int64          `json:"run_id"`
	FoundAt     time.Time      `json:"found_at"`
	Items       []PlanPosition `json:"items"`
}

func (s *Store) initPlans(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
ALTER TABLE search_profiles ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'tenders';
ALTER TABLE search_profiles ADD COLUMN IF NOT EXISTS plan_initialized BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE search_profiles ADD COLUMN IF NOT EXISTS plan_scan_at TIMESTAMPTZ;
ALTER TABLE tenders ADD COLUMN IF NOT EXISTS ikz TEXT;
CREATE INDEX IF NOT EXISTS idx_tenders_ikz ON tenders(ikz) WHERE ikz IS NOT NULL;
CREATE TABLE IF NOT EXISTS plan_positions (
	id BIGSERIAL PRIMARY KEY, law TEXT NOT NULL, plan_key TEXT NOT NULL, position_key TEXT NOT NULL,
	data JSONB NOT NULL, updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	UNIQUE(law, plan_key, position_key)
);
CREATE TABLE IF NOT EXISTS profile_plan_positions (
	profile_id BIGINT NOT NULL REFERENCES search_profiles(id) ON DELETE CASCADE,
	position_id BIGINT NOT NULL REFERENCES plan_positions(id) ON DELETE CASCADE,
	matches JSONB NOT NULL,
	PRIMARY KEY(profile_id, position_id)
);
CREATE INDEX IF NOT EXISTS idx_profile_plan_position ON profile_plan_positions(position_id);
CREATE TABLE IF NOT EXISTS plan_file_cache (
	url TEXT PRIMARY KEY, revision TEXT NOT NULL, positions JSONB NOT NULL
);`)
	return err
}

func (s *Store) CachedPlanFile(ctx context.Context, url, revision string) ([]PlanPosition, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT positions FROM plan_file_cache WHERE url=$1 AND revision=$2`, url, revision).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var items []PlanPosition
	err = json.Unmarshal(raw, &items)
	return items, err
}

func (s *Store) CachePlanFile(ctx context.Context, url, revision string, items []PlanPosition) error {
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO plan_file_cache(url,revision,positions) VALUES($1,$2,$3)
		ON CONFLICT(url) DO UPDATE SET revision=EXCLUDED.revision,positions=EXCLUDED.positions`, url, revision, string(raw))
	return err
}

// SavePlanMatches commits first discoveries and their deliveries together.
func (s *Store) SavePlanMatches(ctx context.Context, profile SearchProfile, runID int64, items []PlanPosition, complete bool) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var initialized bool
	if err = tx.QueryRowContext(ctx, `SELECT plan_initialized FROM search_profiles WHERE id=$1 FOR UPDATE`, profile.ID).Scan(&initialized); err != nil {
		return 0, err
	}
	var newItems []PlanPosition
	for _, item := range items {
		matches, err := json.Marshal(item.Matches)
		if err != nil {
			return 0, err
		}
		item.Matches = nil
		raw, err := json.Marshal(item)
		if err != nil {
			return 0, err
		}
		var saved []byte
		err = tx.QueryRowContext(ctx, `INSERT INTO plan_positions(law,plan_key,position_key,data)
			VALUES($1,$2,$3,$4) ON CONFLICT(law,plan_key,position_key) DO UPDATE
			SET data=plan_positions.data || EXCLUDED.data,
			updated_at=CASE WHEN plan_positions.data IS DISTINCT FROM plan_positions.data || EXCLUDED.data
				THEN now() ELSE plan_positions.updated_at END RETURNING id,data`,
			item.Law, item.PlanKey, item.Key, string(raw)).Scan(&item.ID, &saved)
		if err != nil {
			return 0, err
		}
		id := item.ID
		if err = json.Unmarshal(saved, &item); err != nil {
			return 0, err
		}
		item.ID = id
		var inserted bool
		err = tx.QueryRowContext(ctx, `INSERT INTO profile_plan_positions(profile_id,position_id,matches)
			VALUES($1,$2,$3) ON CONFLICT DO NOTHING RETURNING true`, profile.ID, item.ID, string(matches)).Scan(&inserted)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.ExecContext(ctx, `UPDATE profile_plan_positions SET matches=$3 WHERE profile_id=$1 AND position_id=$2`, profile.ID, item.ID, string(matches))
		}
		if err != nil {
			return 0, err
		}
		if !inserted {
			continue
		}
		if item.NoticeURL == "" && (item.IKZ != "" || item.Law == "223") {
			item.NoticeURL, err = planNotice(ctx, tx, item)
			if err != nil {
				return 0, err
			}
		}
		if item.NoticeURL == "" {
			item.Matches, err = decodePlanMatches(matches)
			if err != nil {
				return 0, err
			}
			newItems = append(newItems, item)
		}
	}
	if initialized {
		if err = queuePlanDeliveries(ctx, tx, profile, runID, newItems); err != nil {
			return 0, err
		}
	}
	if complete {
		if _, err = tx.ExecContext(ctx, `UPDATE search_profiles SET plan_initialized=true,plan_scan_at=(SELECT started_at FROM search_runs WHERE id=$2) WHERE id=$1`, profile.ID, runID); err != nil {
			return 0, err
		}
	}
	return len(newItems), tx.Commit()
}

func (s *Store) PlanScanStarted(ctx context.Context, profileID int64) (time.Time, error) {
	var at sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT plan_scan_at FROM search_profiles WHERE id=$1`, profileID).Scan(&at)
	return at.Time, err
}

func decodePlanMatches(raw []byte) ([]string, error) {
	var matches []string
	err := json.Unmarshal(raw, &matches)
	return matches, err
}

func queuePlanDeliveries(ctx context.Context, tx *sql.Tx, profile SearchProfile, runID int64, items []PlanPosition) error {
	channels := []string{}
	if profile.WebhookURL != "" {
		channels = append(channels, "webhook")
	}
	if profile.TelegramConfigured {
		channels = append(channels, "telegram")
	}
	size := len(items)
	if profile.NotificationMode == "per_item" {
		size = 1
	}
	for i := 0; i < len(items); i += size {
		payload := PlanNotification{"plan_position", "new", profile.ID, profile.Name, runID, time.Now().UTC(), items[i:min(i+size, len(items))]}
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		for _, channel := range channels {
			if _, err = tx.ExecContext(ctx, `INSERT INTO notification_deliveries(profile_id,run_id,channel,payload)
				VALUES($1,$2,$3,$4)`, profile.ID, runID, channel, string(raw)); err != nil {
				return err
			}
		}
	}
	return nil
}

func planNotice(ctx context.Context, tx *sql.Tx, item PlanPosition) (string, error) {
	var linked string
	if item.Law == "223" {
		err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT data->>'url' FROM eis_notices WHERE (data->'_positions223') ? $1 ORDER BY revision DESC LIMIT 1),'')`, item.Key).Scan(&linked)
		return linked, err
	}
	err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT data->>'url' FROM eis_notices WHERE data->>'_ikz'=$1 ORDER BY revision DESC LIMIT 1),(SELECT url FROM tenders WHERE ikz=$1 ORDER BY id LIMIT 1),'')`, item.IKZ).Scan(&linked)
	return linked, err
}
