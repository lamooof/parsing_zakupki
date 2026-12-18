package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"zakupki-parser/relevance"
	"zakupki-parser/source"

	_ "github.com/jackc/pgx/v5/stdlib"
)

type Revision struct {
	Date   string `json:"date"`
	Status string `json:"status"`
}
type Document struct {
	Superseded   bool   `json:"superseded,omitempty"`
	Name         string `json:"name"`
	Path         string `json:"path,omitempty"`
	URL          string `json:"url,omitempty"`
	Source       string `json:"source,omitempty"`
	Size         int64  `json:"size,omitempty"`
	ContentType  string `json:"content_type,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	DownloadedAt string `json:"downloaded_at,omitempty"`
	Status       string `json:"status,omitempty"`
	Error        string `json:"error,omitempty"`
	ObjectKey    string `json:"object_key,omitempty"`
}
type Tender struct {
	DeadlineMSK *time.Time        `json:"deadline_msk,omitempty"`
	MSPOnly     bool              `json:"msp_only,omitempty"`
	Coverage    *DocumentCoverage `json:"document_coverage,omitempty"`

	IKZ               string           `json:"-"`
	Eligibility       Eligibility      `json:"eligibility"`
	Relevance         relevance.Result `json:"relevance"`
	DocumentJob       *DocumentJob     `json:"document_job,omitempty"`
	ID                int64            `json:"id,omitempty"`
	PurchaseNumber    string           `json:"purchase_number"`
	Title             string           `json:"title"`
	Customer          string           `json:"customer"`
	Price             float64          `json:"price"`
	PriceString       string           `json:"price_str,omitempty"`
	PublishDate       string           `json:"publish_date,omitempty"`
	EndDate           string           `json:"end_date,omitempty"`
	UpdateDate        string           `json:"update_date,omitempty"`
	Status            string           `json:"status"`
	URL               string           `json:"url"`
	ProcedureID       string           `json:"procedure_id,omitempty"`
	ProcedureType     string           `json:"procedure_type,omitempty"`
	Law               string           `json:"law,omitempty"`
	Timezone          string           `json:"timezone,omitempty"`
	ObjectDescription string           `json:"object_description,omitempty"`
	Region            string           `json:"region,omitempty"`
	NMCK              float64          `json:"nmck,omitempty"`
	NMCKString        string           `json:"nmck_str,omitempty"`
	CustomerINN       string           `json:"customer_inn,omitempty"`
	CustomerKPP       string           `json:"customer_kpp,omitempty"`
	ContactInfo       string           `json:"contact_info,omitempty"`
	Documents         []Document       `json:"documents,omitempty"`
	ETPList           []string         `json:"etp_list,omitempty"`
	RevisionHistory   []Revision       `json:"revision_history,omitempty"`
	RawData           string           `json:"raw_data,omitempty"`
	PageNumber        int              `json:"page_number,omitempty"`
	CreatedAt         string           `json:"created_at,omitempty"`
}
type Filters struct {
	View                    string
	Sort                    string
	ProfileID               int64
	Limit, Offset           int
	Status, Customer, Query string
	MinPrice, MaxPrice      *float64
}
type Summary struct {
	FutureDocuments struct {
		Total       int `json:"total"`
		Complete    int `json:"complete"`
		Partial     int `json:"partial"`
		Unavailable int `json:"unavailable"`
	} `json:"future_documents"`
	Total           int     `json:"total"`
	TotalPrice      float64 `json:"total_price"`
	LastPublishDate string  `json:"last_publish_date"`
	Today           int     `json:"today"`
}
type Store struct {
	db            *sql.DB
	documentLocks *sql.DB
}

func Open(databaseURL string) (*Store, error) {
	db, e := sql.Open("pgx", databaseURL)
	if e != nil {
		return nil, fmt.Errorf("open postgres: %w", e)
	}
	db.SetMaxOpenConns(12)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(30 * time.Minute)
	locks, e := sql.Open("pgx", databaseURL)
	if e != nil {
		db.Close()
		return nil, e
	}
	locks.SetMaxOpenConns(12)
	locks.SetMaxIdleConns(2)
	locks.SetConnMaxLifetime(30 * time.Minute)
	return &Store{db: db, documentLocks: locks}, nil
}
func (s *Store) Close() error                   { return errors.Join(s.documentLocks.Close(), s.db.Close()) }
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }
func (s *Store) Init(ctx context.Context) error {
	// Serialize schema changes when the CLI and web server start together.
	return s.WithDocumentLock(ctx, "schema-init", s.initSchema)
}

func (s *Store) initSchema(ctx context.Context) error {
	const schema = `CREATE TABLE IF NOT EXISTS tenders (
id BIGSERIAL PRIMARY KEY, purchase_number TEXT NOT NULL UNIQUE, title TEXT NOT NULL, customer TEXT NOT NULL DEFAULT '', price DOUBLE PRECISION NOT NULL DEFAULT 0, price_str TEXT, publish_date TEXT, end_date TEXT, update_date TEXT, status TEXT DEFAULT 'unknown', url TEXT NOT NULL,
procedure_id TEXT, procedure_type TEXT, law TEXT, timezone TEXT, object_description TEXT, region TEXT, nmck DOUBLE PRECISION, nmck_str TEXT, customer_inn TEXT, customer_kpp TEXT, contact_info TEXT, documents JSONB, etp_list JSONB, revision_history JSONB, raw_data TEXT, page_number INTEGER, created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_tenders_customer ON tenders(customer); CREATE INDEX IF NOT EXISTS idx_tenders_status ON tenders(status); CREATE INDEX IF NOT EXISTS idx_tenders_created_at ON tenders(created_at); CREATE INDEX IF NOT EXISTS idx_tenders_law ON tenders(law); CREATE INDEX IF NOT EXISTS idx_tenders_title_search ON tenders USING gin (to_tsvector('russian', title));
UPDATE tenders SET url = replace(url, '/printForm/listModal.html', '/printForm/view.html') WHERE url LIKE '%/printForm/listModal.html?regNumber=%';
UPDATE tenders SET documents = NULL WHERE jsonb_typeof(documents) <> 'array';`
	const monitoringSchema = `CREATE TABLE IF NOT EXISTS search_profiles (
id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL, keywords JSONB NOT NULL, depth INTEGER NOT NULL CHECK (depth > 0), stages JSONB NOT NULL,
publish_date_from TEXT, publish_date_to TEXT, full_cards BOOLEAN NOT NULL DEFAULT false, documents BOOLEAN NOT NULL DEFAULT false,
interval_minutes INTEGER NOT NULL CHECK (interval_minutes IN (60,360,720,1440)), active BOOLEAN NOT NULL DEFAULT true,
notification_mode TEXT NOT NULL DEFAULT 'digest' CHECK (notification_mode IN ('digest','per_item')),
webhook_url TEXT, telegram_token BYTEA, telegram_nonce BYTEA, telegram_chat_id TEXT,
last_run_at TIMESTAMPTZ, next_run_at TIMESTAMPTZ, last_error TEXT, last_new_count INTEGER NOT NULL DEFAULT 0,
created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS search_runs (
id BIGSERIAL PRIMARY KEY, profile_id BIGINT REFERENCES search_profiles(id) ON DELETE SET NULL, kind TEXT NOT NULL,
status TEXT NOT NULL DEFAULT 'queued', request JSONB NOT NULL, stats JSONB, error TEXT,
started_at TIMESTAMPTZ, finished_at TIMESTAMPTZ, created_at TIMESTAMPTZ NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS idx_search_runs_status ON search_runs(status, created_at);
CREATE TABLE IF NOT EXISTS profile_tenders (
profile_id BIGINT NOT NULL REFERENCES search_profiles(id) ON DELETE CASCADE, tender_id BIGINT NOT NULL REFERENCES tenders(id) ON DELETE CASCADE,
first_seen_run_id BIGINT REFERENCES search_runs(id) ON DELETE SET NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), PRIMARY KEY(profile_id,tender_id));
CREATE TABLE IF NOT EXISTS notification_deliveries (
id BIGSERIAL PRIMARY KEY, profile_id BIGINT NOT NULL REFERENCES search_profiles(id) ON DELETE CASCADE, run_id BIGINT REFERENCES search_runs(id) ON DELETE CASCADE,
channel TEXT NOT NULL CHECK (channel IN ('webhook','telegram')), payload JSONB NOT NULL, status TEXT NOT NULL DEFAULT 'pending',
attempts INTEGER NOT NULL DEFAULT 0, next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(), error TEXT, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), sent_at TIMESTAMPTZ);`
	const authSchema = `CREATE TABLE IF NOT EXISTS users (
id BIGSERIAL PRIMARY KEY, email TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL, active BOOLEAN NOT NULL DEFAULT true,
created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), last_login_at TIMESTAMPTZ);
CREATE TABLE IF NOT EXISTS auth_sessions (
id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE, token_hash BYTEA NOT NULL UNIQUE,
expires_at TIMESTAMPTZ NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires_at ON auth_sessions(expires_at);`
	const apiKeySchema = `CREATE TABLE IF NOT EXISTS api_keys (
id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
name TEXT NOT NULL, prefix TEXT NOT NULL, token_hash BYTEA NOT NULL UNIQUE,
created_at TIMESTAMPTZ NOT NULL DEFAULT now(), last_used_at TIMESTAMPTZ, revoked_at TIMESTAMPTZ);
CREATE INDEX IF NOT EXISTS idx_api_keys_user ON api_keys(user_id,created_at DESC);`
	if _, e := s.db.ExecContext(ctx, schema); e != nil {
		return fmt.Errorf("initialize postgres: %w", e)
	}
	if _, e := s.db.ExecContext(ctx, monitoringSchema); e != nil {
		return fmt.Errorf("initialize monitoring postgres: %w", e)
	}
	if _, e := s.db.ExecContext(ctx, authSchema); e != nil {
		return fmt.Errorf("initialize auth postgres: %w", e)
	}
	if _, e := s.db.ExecContext(ctx, apiKeySchema); e != nil {
		return fmt.Errorf("initialize API keys postgres: %w", e)
	}
	if err := s.initIdentity(ctx); err != nil {
		return err
	}
	if err := s.initDocumentRetention(ctx); err != nil {
		return err
	}
	if err := s.initDocumentJobs(ctx); err != nil {
		return err
	}
	if err := s.initEligibility(ctx); err != nil {
		return err
	}
	if err := s.initEIS(ctx); err != nil {
		return fmt.Errorf("initialize EIS feed: %w", err)
	}
	if err := s.initPlans(ctx); err != nil {
		return fmt.Errorf("initialize procurement plans: %w", err)
	}
	return s.repairRunHealth(ctx)
}

func NormalizePrice(v any) (float64, error) {
	switch n := v.(type) {
	case float64:
		return n, nil
	case float32:
		return float64(n), nil
	case int:
		return float64(n), nil
	case int64:
		return float64(n), nil
	}
	s, ok := v.(string)
	if !ok {
		return 0, fmt.Errorf("cannot convert price %v", v)
	}
	for _, c := range []string{"руб.", "руб", "RUB", "RUR", "₽"} {
		s = strings.ReplaceAll(s, c, "")
	}
	s = strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(s, "\u00a0", ""), " ", ""), ",", ".")
	s = strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) || r == '.' || r == '-' {
			return r
		}
		return -1
	}, s)
	if s == "" {
		return 0, errors.New("cannot convert price")
	}
	n, e := strconv.ParseFloat(s, 64)
	if e != nil {
		return 0, e
	}
	return n, nil
}
func Validate(t Tender) error {
	if strings.TrimSpace(t.PurchaseNumber) == "" {
		return errors.New("purchase_number cannot be empty")
	}
	if strings.TrimSpace(t.Title) == "" {
		return errors.New("title cannot be empty")
	}
	if strings.TrimSpace(t.URL) == "" {
		return errors.New("url cannot be empty")
	}
	if t.Price < 0 {
		return errors.New("price cannot be negative")
	}
	return nil
}
func normalize(t *Tender) error {
	t.PurchaseNumber = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t.PurchaseNumber), "№"))
	t.Title = strings.TrimSpace(t.Title)
	t.Customer = strings.TrimSpace(t.Customer)
	t.URL = strings.TrimSpace(t.URL)
	if t.Status == "" {
		t.Status = "unknown"
	}
	if t.CreatedAt == "" {
		t.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return Validate(*t)
}
func jsonText(v any) any {
	b, e := json.Marshal(v)
	if e != nil || string(b) == "[]" || string(b) == "null" {
		return nil
	}
	return string(b)
}

const insertSQL = `INSERT INTO tenders (purchase_number,title,customer,price,price_str,publish_date,end_date,update_date,status,url,procedure_id,procedure_type,law,timezone,object_description,region,nmck,nmck_str,customer_inn,customer_kpp,contact_info,documents,etp_list,revision_history,raw_data,page_number,created_at,source_stage,source_deadline_at,source_deadline_date,source_deadline_precision,source_published_date,source_checked_at,source_normalized,ikz) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,now(),true,NULLIF($33,'')) ON CONFLICT (purchase_number) DO NOTHING RETURNING id`

func insertArgs(t Tender) []any {
	d := source.ParseDeadline(t.EndDate, t.Timezone)
	return []any{t.PurchaseNumber, t.Title, t.Customer, t.Price, t.PriceString, t.PublishDate, t.EndDate, t.UpdateDate, t.Status, t.URL, t.ProcedureID, t.ProcedureType, t.Law, t.Timezone, t.ObjectDescription, t.Region, t.NMCK, t.NMCKString, t.CustomerINN, t.CustomerKPP, t.ContactInfo, jsonText(t.Documents), jsonText(t.ETPList), jsonText(t.RevisionHistory), t.RawData, t.PageNumber, t.CreatedAt, source.Stage(t.Status), d.At, d.Date, d.Precision, source.Date(t.PublishDate), t.IKZ}
}
func (s *Store) Insert(ctx context.Context, t Tender) (int64, error) {
	if e := normalize(&t); e != nil {
		return 0, e
	}
	var id int64
	e := s.db.QueryRowContext(ctx, insertSQL, insertArgs(t)...).Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		return 0, nil
	}
	if e != nil {
		return 0, fmt.Errorf("insert tender: %w", e)
	}
	return id, nil
}
func (s *Store) InsertBatch(ctx context.Context, items []Tender) (int, error) {
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	n := 0
	for _, t := range items {
		if normalize(&t) != nil {
			continue
		}
		var id int64
		e = tx.QueryRowContext(ctx, insertSQL, insertArgs(t)...).Scan(&id)
		if errors.Is(e, sql.ErrNoRows) {
			continue
		}
		if e != nil {
			return 0, e
		}
		n++
	}
	if e = tx.Commit(); e != nil {
		return 0, e
	}
	return n, nil
}
func (s *Store) Exists(ctx context.Context, n string) (bool, error) {
	n = strings.Join(strings.Fields(strings.TrimPrefix(strings.TrimSpace(n), "№")), "")
	var ok bool
	e := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tenders WHERE purchase_number=$1)", n).Scan(&ok)
	return ok, e
}

// UpdateDocuments persists the current download state for both new and
// previously known tenders. The documents column is JSONB, so adding download
// metadata does not require a schema migration.
func (s *Store) UpdateDocuments(ctx context.Context, purchaseNumber string, documents []Document) error {
	purchaseNumber = strings.Join(strings.Fields(strings.TrimPrefix(strings.TrimSpace(purchaseNumber), "№")), "")
	if documents == nil {
		documents = []Document{} // JSON null breaks jsonb_array_elements in queries
	}
	b, err := json.Marshal(documents)
	if err != nil {
		return fmt.Errorf("encode documents: %w", err)
	}
	if _, err = s.db.ExecContext(ctx, `UPDATE tenders t SET documents=CASE WHEN eis_kind IS NULL THEN $1::jsonb
 ELSE eis_documents($1::jsonb,(SELECT data->'documents' FROM eis_notices WHERE number=t.purchase_number)) END WHERE purchase_number=$2`, string(b), purchaseNumber); err != nil {
		return fmt.Errorf("update documents: %w", err)
	}
	return nil
}

// PromoteCanonicalURL replaces a fallback URL only with a validated canonical
// zakupki.gov.ru common-info URL for the same purchase number.
func (s *Store) PromoteCanonicalURL(ctx context.Context, purchaseNumber, candidate string) (bool, error) {
	number := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(purchaseNumber), "№"))
	u, err := url.Parse(candidate)
	if err != nil || !strings.EqualFold(u.Hostname(), "zakupki.gov.ru") || !strings.Contains(strings.ToLower(u.Path), "/view/common-info.html") || u.Query().Get("regNumber") != number {
		return false, nil
	}
	result, err := s.db.ExecContext(ctx, `UPDATE tenders SET url=$1 WHERE purchase_number=$2 AND url NOT LIKE '%/view/common-info.html%'`, u.String(), number)
	if err != nil {
		return false, fmt.Errorf("promote canonical URL: %w", err)
	}
	updated, err := result.RowsAffected()
	return updated > 0, err
}
func (s *Store) Count(ctx context.Context, status string) (int, error) {
	q := "SELECT COUNT(*) FROM tenders"
	a := []any{}
	if status != "" {
		q += " WHERE status=$1"
		a = append(a, status)
	}
	var n int
	e := s.db.QueryRowContext(ctx, q, a...).Scan(&n)
	return n, e
}
func (s *Store) UpdateStatus(ctx context.Context, id int64, status string) (bool, error) {
	r, e := s.db.ExecContext(ctx, "UPDATE tenders SET status=$1 WHERE id=$2", status, id)
	if e != nil {
		return false, e
	}
	n, e := r.RowsAffected()
	return n > 0, e
}
func (s *Store) Delete(ctx context.Context, id int64) (bool, error) {
	r, e := s.db.ExecContext(ctx, "DELETE FROM tenders WHERE id=$1", id)
	if e != nil {
		return false, e
	}
	n, e := r.RowsAffected()
	return n > 0, e
}

const columns = `id,purchase_number,title,customer,price,price_str,publish_date,end_date,update_date,status,url,procedure_id,procedure_type,law,timezone,object_description,region,nmck,nmck_str,customer_inn,customer_kpp,contact_info,documents::text,etp_list::text,revision_history::text,raw_data,page_number,created_at,source_deadline_at,eis_kind`

func scanTender(scan func(...any) error) (Tender, error) {
	var t Tender
	var ps, pd, ed, ud, st, pr, pt, law, tz, od, reg, nmcks, inn, kpp, ci, docs, etps, revs, raw sql.NullString
	var nmck sql.NullFloat64
	var pn sql.NullInt64
	var kind sql.NullString
	e := scan(&t.ID, &t.PurchaseNumber, &t.Title, &t.Customer, &t.Price, &ps, &pd, &ed, &ud, &st, &t.URL, &pr, &pt, &law, &tz, &od, &reg, &nmck, &nmcks, &inn, &kpp, &ci, &docs, &etps, &revs, &raw, &pn, &t.CreatedAt, &t.DeadlineMSK, &kind)
	if e != nil {
		return t, e
	}
	t.PriceString = ps.String
	t.PublishDate = pd.String
	t.EndDate = ed.String
	t.UpdateDate = ud.String
	t.Status = st.String
	if t.Status == "active" {
		t.Status = "unknown"
	}
	t.ProcedureID = pr.String
	t.ProcedureType = pt.String
	if t.DeadlineMSK != nil {
		stamp := t.DeadlineMSK.In(moscow)
		t.DeadlineMSK = &stamp
	}
	if strings.HasSuffix(kind.String, "SMBO") || strings.Contains(strings.ToLower(t.ProcedureType), "только субъекты малого и среднего предпринимательства") {
		t.MSPOnly = true
	}
	t.Law = law.String
	t.Timezone = tz.String
	t.ObjectDescription = od.String
	t.Region = reg.String
	t.NMCK = nmck.Float64
	t.NMCKString = nmcks.String
	t.CustomerINN = inn.String
	t.CustomerKPP = kpp.String
	t.ContactInfo = ci.String
	t.RawData = raw.String
	t.PageNumber = int(pn.Int64)
	if docs.Valid {
		_ = json.Unmarshal([]byte(docs.String), &t.Documents)
	}
	if etps.Valid {
		_ = json.Unmarshal([]byte(etps.String), &t.ETPList)
	}
	if revs.Valid {
		_ = json.Unmarshal([]byte(revs.String), &t.RevisionHistory)
	}
	t.Relevance = relevance.Evaluate(t.Title, t.ObjectDescription, t.PublishDate, t.EndDate)
	return t, nil
}
func (s *Store) ByID(ctx context.Context, id int64) (Tender, error) {
	return scanTender(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM tenders WHERE id=$1", id).Scan)
}
func (s *Store) ByPurchaseNumber(ctx context.Context, n string) (Tender, error) {
	n = strings.Join(strings.Fields(strings.TrimPrefix(strings.TrimSpace(n), "№")), "")
	return scanTender(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM tenders WHERE purchase_number=$1", n).Scan)
}
func (s *Store) List(ctx context.Context, f Filters) ([]Tender, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	where, a := tenderWhere(f)
	q := "SELECT " + columns + " FROM tenders" + where
	add := func(v any) string { a = append(a, v); return fmt.Sprintf("$%d", len(a)) }
	q += " ORDER BY "
	if f.Sort != "date" {
		q += relevance.SQL("title", "object_description", "publish_date", "end_date") + " DESC, "
	}
	q += "source_published_date DESC NULLS LAST, id DESC LIMIT " + add(f.Limit) + " OFFSET " + add(f.Offset)
	rows, e := s.db.QueryContext(ctx, q, a...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Tender{}
	for rows.Next() {
		t, e := scanTender(rows.Scan)
		if e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CountFiltered(ctx context.Context, f Filters) (int, error) {
	where, a := tenderWhere(f)
	q := "SELECT COUNT(*) FROM tenders" + where
	var total int
	err := s.db.QueryRowContext(ctx, q, a...).Scan(&total)
	return total, err
}

func (s *Store) TendersWithDocuments(ctx context.Context) ([]Tender, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+" FROM tenders WHERE documents IS NOT NULL AND documents <> '[]'::jsonb")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Tender
	for rows.Next() {
		t, err := scanTender(rows.Scan)
		if err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

// TendersWithLocalDocuments returns id and purchase number of tenders whose
// downloaded files still have a local copy.
func (s *Store) TendersWithLocalDocuments(ctx context.Context) ([]Tender, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,purchase_number FROM tenders WHERE EXISTS (SELECT 1 FROM jsonb_array_elements(documents) d
 WHERE d->>'status'='downloaded' AND COALESCE(d->>'path','')<>'')`)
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
func (s *Store) Summary(ctx context.Context) (Summary, error) {
	var v Summary
	e := s.db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(price),0),COALESCE(MAX(CASE WHEN publish_date ~ '^\d{2}\.\d{2}\.\d{4}$' THEN to_date(publish_date,'DD.MM.YYYY') END)::text,''),COUNT(*) FILTER (WHERE CASE WHEN publish_date ~ '^\d{2}\.\d{2}\.\d{4}$' THEN to_date(publish_date,'DD.MM.YYYY') END=CURRENT_DATE) FROM tenders`).Scan(&v.Total, &v.TotalPrice, &v.LastPublishDate, &v.Today)
	return v, e
}
