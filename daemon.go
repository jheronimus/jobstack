package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed server/templates/*.html server/static/*
var serverEmbeddedFS embed.FS

// TaskDispatcher coordinates background and on-demand asynchronous tasks.
type TaskDispatcher interface {
	Trigger(ctx context.Context, taskName string) error
	Run(ctx context.Context, taskName string) error
	RunHHRaise(ctx context.Context) (*RaiseResult, error)
	IsRunning(taskName string) bool
}

// ServerConfig holds runtime server configuration.
type ServerConfig struct {
	ConfigDir  string
	Dispatcher TaskDispatcher
}

type Server struct {
	st     *Store
	cfg    ServerConfig
	mux    *http.ServeMux
	tmpl   *template.Template
	static http.Handler
	disp   TaskDispatcher

	bgMu  sync.RWMutex
	bgCtx context.Context
	bgWG  sync.WaitGroup

	statusMu       sync.RWMutex
	cachedStatus   StatusSnapshot
	statusUpdating atomic.Bool
}

func (s *Server) backgroundCtx() context.Context {
	s.bgMu.RLock()
	ctx := s.bgCtx
	s.bgMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// NewServer creates and initializes a new WebUI Server.
func NewServer(st *Store, cfg ServerConfig) *Server {
	tmpl := template.Must(template.ParseFS(serverEmbeddedFS, "server/templates/*.html"))

	staticSub, err := fs.Sub(serverEmbeddedFS, "server/static")
	if err != nil {
		slog.Error("failed to create static sub fs", "error", err)
	}

	s := &Server{
		st:     st,
		cfg:    cfg,
		mux:    http.NewServeMux(),
		tmpl:   tmpl,
		static: http.FileServer(http.FS(staticSub)),
		disp:   cfg.Dispatcher,
	}

	s.registerRoutes()
	return s
}

// Run starts the background scheduler and HTTP server, blocking until ctx is cancelled.
func (s *Server) Run(ctx context.Context, host, port string) error {
	s.bgMu.Lock()
	s.bgCtx = ctx
	s.bgMu.Unlock()
	defer s.bgWG.Wait()

	if s.disp == nil {
		sched := NewScheduler(s.st, CronConfig{
			ConfigDir: s.cfg.ConfigDir,
		})
		s.disp = sched.Dispatcher()
		s.cfg.Dispatcher = sched.Dispatcher()

		go sched.Start(ctx)
		defer func() {
			sched.Stop()
			sched.Dispatcher().Wait()
		}()
	}

	serverAddr := fmt.Sprintf("%s:%s", host, port)
	httpServer := &http.Server{
		Addr:              serverAddr,
		Handler:           s,
		ReadHeaderTimeout: 60 * time.Second,
		WriteTimeout:      30 * time.Minute,
		IdleTimeout:       15 * time.Minute,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("starting WebUI server", "addr", serverAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		slog.Info("shutdown signal received")
	case err := <-errCh:
		slog.Error("HTTP server failed", "error", err)
		return err
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Error("server shutdown error", "error", err)
		return err
	}

	slog.Info("jobstack daemon stopped cleanly")
	return nil
}

// RunDaemon initializes the database store and executes the WebUI server and background scheduler.
func RunDaemon(ctx context.Context, dataDir, configDir, host, port string) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return fmt.Errorf("create data dir %q: %w", dataDir, err)
	}

	dbPath := filepath.Join(dataDir, "jobstack.db")
	slog.Info("opening database store", "path", dbPath)
	st, err := Open(ctx, dbPath)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("open database store: %w", err)
	}
	defer st.Close()

	if err := st.InitSchema(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("initialize database schema: %w", err)
	}

	srv := NewServer(st, ServerConfig{
		ConfigDir: configDir,
	})

	return srv.Run(ctx, host, port)
}

func (s *Server) registerRoutes() {
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", s.static))
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /status", s.handleStatus)
	s.mux.HandleFunc("GET /", s.handleDashboard)
	s.mux.HandleFunc("POST /settings/save", s.handleSettingsSave)
	s.mux.HandleFunc("POST /api/tg", s.handleTelegram)
	s.mux.HandleFunc("POST /api/hh", s.handleHeadHunter)
	s.mux.HandleFunc("POST /api/trigger-digest", s.handleTriggerDigest)
	s.mux.HandleFunc("POST /api/hh/raise", s.handleHHRaise)
	s.mux.HandleFunc("GET /api/tasks/{task}/badge", s.handleTaskBadge)
	s.mux.HandleFunc("GET /api/hh/auth/status", s.handleHeadHunterAuthStatus)
	s.mux.HandleFunc("GET /api/ai/status", s.handleAIStatus)
	s.mux.HandleFunc("GET /api/telegram/auth/status", s.handleTelegramAuthStatus)
	s.mux.HandleFunc("GET /api/telegram/auth/qr", s.handleTelegramAuthQR)
	s.mux.HandleFunc("POST /api/telegram/auth/phone", s.handleTelegramAuthPhone)
	s.mux.HandleFunc("POST /api/telegram/auth/code", s.handleTelegramAuthCode)
}

// ServeHTTP implements http.Handler with optional subpath routing.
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
