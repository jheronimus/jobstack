package server

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/classifier"
	"jobstack/internal/digest"
	"jobstack/internal/fetch/headhunter"
	tgfetch "jobstack/internal/fetch/telegram"
	"jobstack/internal/normalizer"
	"jobstack/internal/store"
	tgbot "jobstack/internal/telegram"
)

//go:embed static/* templates/*
var embeddedFS embed.FS

// Config holds runtime server configuration.
type Config struct {
	ConfigDir string
}

// Server implements the WebUI and API HTTP endpoints.
type Server struct {
	st     *store.Store
	cfg    Config
	mux    *http.ServeMux
	tmpl   *template.Template
	static http.Handler
}

// ReportViewData holds view models for the conversational narrative status report.
type ReportViewData struct {
	CurrentDate         string
	LastDigestTime      string
	LastDigestReviewed  int
	LastDigestSelected  int
	TelegramPostsCount  int
	HHPostsCount        int
	NormalizedJobsCount int
	NextDigestInHours   int
	AIModel             string
	AIProvider          string
	LastSortTime        string
	NextSortTime        string
}

// New creates and initializes a new WebUI Server.
func New(st *store.Store, cfg Config) *Server {
	tmpl := template.Must(template.ParseFS(embeddedFS, "templates/*.html"))

	staticSub, err := fs.Sub(embeddedFS, "static")
	if err != nil {
		slog.Error("failed to create static sub fs", "error", err)
	}

	s := &Server{
		st:     st,
		cfg:    cfg,
		mux:    http.NewServeMux(),
		tmpl:   tmpl,
		static: http.FileServer(http.FS(staticSub)),
	}

	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", s.static))
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /status", s.handleStatus)
	s.mux.HandleFunc("GET /{$}", s.handleDashboard)
	s.mux.HandleFunc("GET /settings/prompt", s.handleGetPrompt)
	s.mux.HandleFunc("POST /settings/prompt", s.handlePostPrompt)
	s.mux.HandleFunc("POST /api/fetch-telegram", s.handleFetchTelegram)
	s.mux.HandleFunc("POST /api/fetch-hh", s.handleFetchHeadhunter)
	s.mux.HandleFunc("POST /api/normalize", s.handleNormalize)
	s.mux.HandleFunc("POST /api/trigger-digest", s.handleTriggerDigest)
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	ctx := r.Context()
	data := s.buildReportData(ctx)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		slog.Error("failed to execute template", "error", err)
		http.Error(w, "Template Error", http.StatusInternalServerError)
	}
}

func (s *Server) handleGetPrompt(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := r.URL.Query().Get("key")
	if key == "" {
		key = "normalization_prompt"
	}

	val, _ := s.st.GetSetting(ctx, key)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `
	<div class="editor-box" id="editor-%s">
		<form hx-post="/settings/prompt" hx-target="#editor-%s" hx-swap="outerHTML">
			<input type="hidden" name="key" value="%s">
			<label><strong>Редактирование: %s</strong></label>
			<textarea name="value" rows="6">%s</textarea>
			<div class="btn-group">
				<button type="submit">Сохранить</button>
				<button type="button" onclick="this.closest('.editor-box').remove()">Закрыть</button>
			</div>
		</form>
	</div>
	`, key, key, key, key, template.HTMLEscapeString(val))
}

func (s *Server) handlePostPrompt(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid Form", http.StatusBadRequest)
		return
	}

	key := r.FormValue("key")
	val := r.FormValue("value")

	if key != "" {
		if err := s.st.SetSetting(ctx, key, val); err != nil {
			slog.Error("failed to save setting", "key", key, "error", err)
			http.Error(w, "Save Failed", http.StatusInternalServerError)
			return
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<div class="editor-box" style="border-color: #4caf50;">Настройки <strong>%s</strong> сохранены!</div>`, template.HTMLEscapeString(key))
}

func (s *Server) handleFetchTelegram(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	go func() {
		fetchCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		sessionPath := findSessionFile(s.cfg.ConfigDir)
		if sessionPath == "" {
			return
		}

		appID, _ := strconv.Atoi(getEnv("TG_API_ID", "0"))
		appHash := getEnv("TG_API_HASH", "")
		if appID == 0 || appHash == "" {
			return
		}

		fetcher := tgfetch.NewFetcher(tgfetch.ClientConfig{
			AppID:       appID,
			AppHash:     appHash,
			SessionPath: sessionPath,
		})

		_, _ = fetcher.FetchAllFolders(fetchCtx, s.st, 50)
	}()

	data := s.buildReportData(ctx)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		slog.Error("failed to re-render template", "error", err)
	}
}

func (s *Server) handleFetchHeadhunter(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	go func() {
		fetchCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()

		queriesRaw, _ := s.st.GetSetting(fetchCtx, "hh_queries")
		var queries []string
		if queriesRaw != "" {
			if strings.HasPrefix(queriesRaw, "[") {
				_ = json.Unmarshal([]byte(queriesRaw), &queries)
			} else {
				for _, q := range strings.Split(queriesRaw, "\n") {
					q = strings.TrimSpace(q)
					if q != "" {
						queries = append(queries, q)
					}
				}
			}
		}
		if len(queries) == 0 {
			queries = []string{"product manager", "маркетолог", "руководитель проектов"}
		}

		fetcher := headhunter.NewFetcher(headhunter.Config{})
		_, _ = fetcher.FetchAllQueries(fetchCtx, s.st, queries, 20)
	}()

	data := s.buildReportData(ctx)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		slog.Error("failed to re-render template", "error", err)
	}
}

func (s *Server) handleNormalize(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	go func() {
		norm := normalizer.New(s.st)
		normCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_, _, _ = norm.ProcessPendingAds(normCtx, 50)
	}()

	data := s.buildReportData(ctx)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		slog.Error("failed to re-render template", "error", err)
	}
}

func (s *Server) handleTriggerDigest(w http.ResponseWriter, r *http.Request) {
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		jobs, err := s.st.GetJobs(bgCtx, 50)
		if err != nil || len(jobs) == 0 {
			return
		}

		cls := classifier.New(s.st)
		scoredJobs, err := cls.ClassifyJobs(bgCtx, jobs)
		if err != nil {
			slog.Error("background digest classification failed", "error", err)
			return
		}

		tmpl, _ := s.st.GetSetting(bgCtx, "digest_template")
		digestText := digest.Format(scoredJobs, tmpl)

		token, _ := s.st.GetSetting(bgCtx, "telegram_token")
		if token == "" {
			token = getEnv("TELEGRAM_BOT_TOKEN", "")
		}
		chatIDStr, _ := s.st.GetSetting(bgCtx, "telegram_chat_id")
		if chatIDStr == "" {
			chatIDStr = getEnv("TELEGRAM_RECIPIENT", "")
		}
		chatID, _ := strconv.ParseInt(chatIDStr, 10, 64)

		if token != "" && chatID != 0 {
			bot := tgbot.NewBot(tgbot.BotConfig{Token: token})
			_ = bot.DeliverDigest(bgCtx, s.st, chatID, digestText)
		} else {
			_, _ = s.st.SaveDigest(bgCtx, digestText, "delivered")
		}
	}()

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("Digest generation triggered"))
}

func (s *Server) buildReportData(ctx context.Context) ReportViewData {
	now := time.Now()
	russianDate := formatRussianDate(now)

	// Query pending raw ads counts
	pending, _ := s.st.GetPendingRawAds(ctx, 5000)
	tgCount := 0
	hhCount := 0
	for _, ad := range pending {
		if strings.HasPrefix(ad.ID, "tg:") {
			tgCount++
		} else if strings.HasPrefix(ad.ID, "hh:") {
			hhCount++
		}
	}

	jobsCount, _ := s.st.CountJobs(ctx)

	// Query last digest
	lastDigestTime := "еще не отправлялся"
	lastReviewed := 0
	lastSelected := 0
	if lastDigest, err := s.st.GetLastDigest(ctx); err == nil && lastDigest != nil {
		lastDigestTime = formatRussianDate(lastDigest.CreatedAt)
		lastReviewed = jobsCount
		lastSelected = strings.Count(lastDigest.DigestText, " в ")
	}

	// Query active AI provider
	providers, _ := s.st.GetActiveProviders(ctx)
	providerName := "OpenAI"
	modelName := "gpt-4o-mini"
	if len(providers) > 0 {
		providerName = providers[0].Name
		modelName = providers[0].Model
	}

	return ReportViewData{
		CurrentDate:         russianDate,
		LastDigestTime:      lastDigestTime,
		LastDigestReviewed:  lastReviewed,
		LastDigestSelected:  lastSelected,
		TelegramPostsCount:  tgCount,
		HHPostsCount:        hhCount,
		NormalizedJobsCount: jobsCount,
		NextDigestInHours:   4,
		AIModel:             modelName,
		AIProvider:          providerName,
		LastSortTime:        "еще не проводилась",
		NextSortTime:        "30 минут",
	}
}

func formatRussianDate(t time.Time) string {
	weekdays := map[time.Weekday]string{
		time.Sunday:    "воскресенье",
		time.Monday:    "понедельник",
		time.Tuesday:   "вторник",
		time.Wednesday: "среда",
		time.Thursday:  "четверг",
		time.Friday:    "пятница",
		time.Saturday:  "суббота",
	}
	months := map[time.Month]string{
		time.January:   "января",
		time.February:  "февраля",
		time.March:     "марта",
		time.April:     "апреля",
		time.May:       "мая",
		time.June:      "июня",
		time.July:      "июля",
		time.August:    "августа",
		time.September: "сентября",
		time.October:   "октября",
		time.November:  "ноября",
		time.December:  "декабря",
	}
	return fmt.Sprintf("%s, %d %s", weekdays[t.Weekday()], t.Day(), months[t.Month()])
}

func findSessionFile(configDir string) string {
	candidates := []string{
		configDir + "/telegram.session",
		configDir + "/session.session",
		configDir + "/anon.session",
	}
	for _, c := range candidates {
		if c != "" {
			return c
		}
	}
	return ""
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}
