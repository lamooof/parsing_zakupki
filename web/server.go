package web

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"zakupki-parser/config"
	"zakupki-parser/database"
	"zakupki-parser/parser"
	"zakupki-parser/storage"
)

//go:embed static/*
var assets embed.FS

type Job struct {
	Running    bool         `json:"running"`
	Query      string       `json:"query,omitempty"`
	StartedAt  string       `json:"started_at,omitempty"`
	FinishedAt string       `json:"finished_at,omitempty"`
	Stats      parser.Stats `json:"stats"`
	Error      string       `json:"error,omitempty"`
}
type Server struct {
	notifyMu  sync.Mutex
	cfg       config.Config
	store     *database.Store
	log       *slog.Logger
	mux       *http.ServeMux
	mu        sync.RWMutex
	job       Job
	eisErr    error
	root      context.Context
	queue     chan int64
	attempts  attemptLimiter
	oauth     *oauthService
	mcpMember http.Handler
	mcpAdmin  http.Handler
	http      *http.Client
	s3        *storage.S3
}

func New(ctx context.Context, cfg config.Config, store *database.Store, log *slog.Logger) *Server {
	parser.ConfigureEISPool(&cfg, log)
	s3, err := storage.New(cfg.Storage)
	if err != nil {
		log.Error("не удалось настроить S3", "error", err)
	}
	s := &Server{cfg: cfg, store: store, log: log, mux: http.NewServeMux(), root: ctx, queue: make(chan int64, 128), http: &http.Client{Timeout: 10 * time.Second}, s3: s3}
	s.setupIntegrations()
	s.routes()
	if cfg.EIS.Token != "" {
		go s.syncEIS()
	}
	go s.syncDocuments()
	go s.scheduleDocumentRetention()
	go s.runDocumentQueue()
	go s.runQueue()
	go s.scheduleMonitors()
	if ids, err := store.RecoverPendingRuns(ctx); err != nil {
		log.Error("не удалось восстановить очередь", "error", err)
	} else {
		go func() {
			for _, id := range ids {
				s.enqueue(id)
			}
		}()
	}
	return s
}
func (s *Server) Handler() http.Handler { return logging(s.log, s.requireAuth(s.mux)) }
func (s *Server) routes() {
	sub, _ := fs.Sub(assets, "static")
	s.mux.Handle("GET /", http.FileServer(http.FS(sub)))
	s.mux.HandleFunc("GET /api/eis/status", s.eisStatus)
	s.mux.HandleFunc("GET /api/me", s.me)
	s.mux.HandleFunc("GET /api/users", s.listUsers)
	s.mux.HandleFunc("PATCH /api/users/{id}", s.updateUser)
	s.mux.HandleFunc("GET /api/invitations", s.listInvitations)
	s.mux.HandleFunc("POST /api/invitations", s.createInvitation)
	s.mux.HandleFunc("DELETE /api/invitations/{id}", s.revokeInvitation)
	s.mux.HandleFunc("GET /invite", s.invitePage)
	s.mux.HandleFunc("POST /invite", s.acceptInvitation)
	s.oauthRoutes()
	s.mux.HandleFunc("GET /login", s.loginPage)
	s.mux.HandleFunc("POST /login", s.login)
	s.mux.HandleFunc("POST /logout", s.logout)
	s.mux.HandleFunc("GET /healthz", s.health)
	s.mux.HandleFunc("GET /api/tenders", s.tenders)
	s.mux.HandleFunc("GET /api/plan-positions", s.planPositions)
	s.mux.HandleFunc("GET /api/tenders/{id}", s.tenderDetails)
	s.mux.HandleFunc("GET /api/runs/{id}", s.runDetails)
	s.mux.HandleFunc("GET /api/summary", s.summary)
	s.mux.HandleFunc("GET /api/jobs/current", s.jobStatus)
	s.mux.HandleFunc("POST /api/scrape", s.requireEIS(s.startScrape))
	s.mux.HandleFunc("POST /api/searches", s.requireEIS(s.startSearch))
	s.mux.HandleFunc("GET /api/runs", s.listRuns)
	s.mux.HandleFunc("GET /api/monitors", s.listMonitors)
	s.mux.HandleFunc("POST /api/monitors", s.requireEIS(s.createMonitor))
	s.mux.HandleFunc("PUT /api/monitors/{id}", s.updateMonitor)
	s.mux.HandleFunc("PATCH /api/monitors/{id}", s.toggleMonitor)
	s.mux.HandleFunc("DELETE /api/monitors/{id}", s.deleteMonitor)
	s.mux.HandleFunc("POST /api/monitors/{id}/run", s.requireEIS(s.runMonitorNow))
	s.mux.HandleFunc("POST /api/notifications/test", s.testNotification)
	s.mux.HandleFunc("GET /api/keys", s.listAPIKeys)
	s.mux.HandleFunc("POST /api/keys", s.createAPIKey)
	s.mux.HandleFunc("DELETE /api/keys/{id}", s.revokeAPIKey)
	s.mux.HandleFunc("GET /api/tenders/{id}/documents/{index}", s.downloadDocument)
	s.mux.HandleFunc("POST /api/documents/purge", s.purgeDocuments)
	s.mux.HandleFunc("GET /api/documents/retention", s.documentRetention)
	s.mux.HandleFunc("PUT /api/documents/retention", s.documentRetention)
	s.mux.HandleFunc("POST /api/documents/prepare", s.requireEIS(s.prepareAllDocuments))
	s.mux.HandleFunc("POST /api/tenders/{id}/documents/refresh", s.requireEIS(s.prepareTenderDocuments))
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if e := s.store.Ping(r.Context()); e != nil {
		writeJSON(w, 503, map[string]string{"status": "error"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}
func (s *Server) tenders(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	profileID, _ := strconv.ParseInt(r.URL.Query().Get("profile_id"), 10, 64)
	filters := database.Filters{View: r.URL.Query().Get("view"), Limit: limit, Offset: offset, Query: r.URL.Query().Get("q"), ProfileID: profileID, Sort: r.URL.Query().Get("sort")}
	items, e := s.store.List(r.Context(), filters)
	if e != nil {
		writeJSON(w, 500, map[string]string{"error": e.Error()})
		return
	}
	total, e := s.store.CountFiltered(r.Context(), filters)
	if e != nil {
		writeJSON(w, 500, map[string]string{"error": e.Error()})
		return
	}
	if err := s.store.AttachEligibility(r.Context(), items, profileID); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := s.store.AttachDocumentJobs(r.Context(), items); err != nil {
		writeJSON(w, 500, map[string]string{"error": "Не удалось прочитать состояние документов"})
		return
	}
	for i := range items {
		for j := range items[i].Documents {
			items[i].Documents[j].Path = ""
			items[i].Documents[j].ObjectKey = ""
		}
	}
	writeJSON(w, 200, map[string]any{"items": items, "count": len(items), "total": total})
}
func (s *Server) summary(w http.ResponseWriter, r *http.Request) {
	profileID, _ := strconv.ParseInt(r.URL.Query().Get("profile_id"), 10, 64)
	v, e := s.store.SummaryFiltered(r.Context(), database.Filters{View: r.URL.Query().Get("view"), ProfileID: profileID, Query: r.URL.Query().Get("q")})
	if e != nil {
		writeJSON(w, 500, map[string]string{"error": e.Error()})
		return
	}
	writeJSON(w, 200, v)
}
func (s *Server) jobStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	writeJSON(w, 200, s.job)
}
func (s *Server) startScrape(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query     string `json:"query"`
		Pages     int    `json:"pages"`
		Full      bool   `json:"full"`
		Documents bool   `json:"documents"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.Query == "" {
		writeJSON(w, 400, map[string]string{"error": "Укажите поисковый запрос"})
		return
	}
	if req.Pages < 1 {
		req.Pages = 1
	}
	spec := SearchSpec{Keywords: []string{req.Query}, Depth: req.Pages, Stages: []string{"af", "ca", "pc", "pa"}, FullCards: req.Full, Documents: req.Documents}
	id, err := s.createQueuedRun(r.Context(), nil, "legacy", spec)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 202, map[string]any{"status": "queued", "run_id": id})
}
func logging(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Debug("http", "method", r.Method, "path", r.URL.Path, "duration", time.Since(start))
	})
}
