package server

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"jobstack/internal/db"
	tgfetch "jobstack/internal/fetch/telegram"
)

// AppLocation defines the fixed GMT+3 timezone for Jobstack.
var AppLocation = time.FixedZone("GMT+3", 3*60*60)

//go:embed static/* templates/*
var embeddedFS embed.FS

// Config holds runtime server configuration.
type Config struct {
	ConfigDir string
}

// Server implements the WebUI and API HTTP endpoints.
type Server struct {
	st      *db.Store
	cfg     Config
	mux     *http.ServeMux
	tmpl    *template.Template
	static  http.Handler
	authMgr *tgfetch.AuthManager
}

// New creates and initializes a new WebUI Server.
func New(st *db.Store, cfg Config) *Server {
	tmpl := template.Must(template.ParseFS(embeddedFS, "templates/*.html"))

	staticSub, err := fs.Sub(embeddedFS, "static")
	if err != nil {
		slog.Error("failed to create static sub fs", "error", err)
	}

	s := &Server{
		st:      st,
		cfg:     cfg,
		mux:     http.NewServeMux(),
		tmpl:    tmpl,
		static:  http.FileServer(http.FS(staticSub)),
		authMgr: tgfetch.NewAuthManager(),
	}

	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", s.static))
	s.mux.Handle("GET /swiper/static/", http.StripPrefix("/swiper/static/", s.static))
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /status", s.handleStatus)
	s.mux.HandleFunc("GET /", s.handleDashboard)
	s.mux.HandleFunc("GET /settings/editor", s.handleGetEditor)
	s.mux.HandleFunc("GET /settings/prompt", s.handleGetPrompt)
	s.mux.HandleFunc("POST /settings/prompt", s.handlePostPrompt)
	s.mux.HandleFunc("POST /settings/save", s.handleSettingsSave)
	s.mux.HandleFunc("GET /swiper", s.handleSwiper)
	s.mux.HandleFunc("GET /swiper/", s.handleSwiper)
	s.mux.HandleFunc("GET /swiper/api/deck", s.handleSwiperDeck)
	s.mux.HandleFunc("POST /swiper/api/verdict", s.handleSwiperVerdict)
	s.mux.HandleFunc("POST /swiper/api/bug", s.handleSwiperBug)
	s.mux.HandleFunc("POST /swiper/api/undo", s.handleSwiperUndo)
	s.mux.HandleFunc("POST /api/providers/save", s.handleProviderSave)
	s.mux.HandleFunc("POST /api/fetch-telegram", s.handleFetchTelegram)
	s.mux.HandleFunc("POST /api/fetch-hh", s.handleFetchHeadhunter)
	s.mux.HandleFunc("POST /api/fetch-web", s.handleFetchWeb)
	s.mux.HandleFunc("POST /api/company-sites/toggle", s.handleCompanySiteToggle)
	s.mux.HandleFunc("POST /api/company-sites/add", s.handleCompanySiteAdd)
	s.mux.HandleFunc("POST /api/filter", s.handleFilter)
	s.mux.HandleFunc("POST /api/normalize", s.handleFilter)
	s.mux.HandleFunc("POST /api/rank", s.handleRank)
	s.mux.HandleFunc("POST /api/trigger-digest", s.handleTriggerDigest)
	s.mux.HandleFunc("POST /api/hh/raise", s.handleHHRaise)
	s.mux.HandleFunc("POST /api/hh/refresh", s.handleHHRefresh)
	s.mux.HandleFunc("GET /api/hh/auth/status", s.handleHeadHunterAuthStatus)
	s.mux.HandleFunc("GET /api/ai/status", s.handleAIStatus)
	s.mux.HandleFunc("GET /api/telegram/auth/status", s.handleTelegramAuthStatus)
	s.mux.HandleFunc("GET /api/telegram/auth/qr", s.handleTelegramAuthQR)
	s.mux.HandleFunc("POST /api/telegram/auth/phone", s.handleTelegramAuthPhone)
	s.mux.HandleFunc("POST /api/telegram/auth/code", s.handleTelegramAuthCode)
	s.mux.HandleFunc("GET /api/telegram/browser", s.handleTelegramBrowser)
	s.mux.HandleFunc("GET /api/telegram/channels/export", s.handleTelegramExportChannels)
	s.mux.HandleFunc("POST /api/telegram/channels/add", s.handleTelegramAddChannel)
	s.mux.HandleFunc("POST /api/telegram/channels/move", s.handleTelegramMoveChannel)
	s.mux.HandleFunc("POST /api/telegram/channels/leave", s.handleTelegramLeaveChannel)
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path == "/jobstack" {
		http.Redirect(w, r, "/jobstack/", http.StatusPermanentRedirect)
		return
	}
	if strings.HasPrefix(path, "/jobstack/") {
		r2 := r.Clone(r.Context())
		r2.URL.Path = strings.TrimPrefix(path, "/jobstack")
		if r2.URL.RawPath != "" {
			r2.URL.RawPath = strings.TrimPrefix(r2.URL.RawPath, "/jobstack")
		}
		s.mux.ServeHTTP(w, r2)
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok","version":"go-rewrite"}`))
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pending, err := s.st.GetPendingRawAds(ctx, 1000)
	pendingCount := len(pending)
	if err != nil {
		pendingCount = -1
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `{"status":"ok","pending_ads":%d}`, pendingCount)
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	ctx := r.Context()
	activeTab := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("tab")))
	if activeTab == "" {
		activeTab = "dashboard"
	}

	data := s.buildReportData(ctx, activeTab)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		slog.Error("failed to execute template", "error", err)
		http.Error(w, "Template Error", http.StatusInternalServerError)
	}
}
