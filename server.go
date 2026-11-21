package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed server/templates/*.html server/static/*
var serverEmbeddedFS embed.FS

// DefaultAISystemPrompt is the fallback prompt description.
const DefaultAISystemPrompt = "Ты строгий оценщик вакансий для кандидата."

// TaskDispatcher coordinates background and on-demand asynchronous tasks.
type TaskDispatcher interface {
	Trigger(taskName string) error
	Run(ctx context.Context, taskName string) error
	RunHHRaise(ctx context.Context) (*RaiseResult, error)
	IsRunning(taskName string) bool
}

// ServerConfig holds runtime server configuration.
type ServerConfig struct {
	ConfigDir  string
	Dispatcher TaskDispatcher
}

// StatusSnapshot represents cached health checks for external services.
type StatusSnapshot struct {
	CheckedAt       time.Time
	HHCookies       string
	TGSessionActive bool
	HHSessionActive bool
	HHBadgeClass    string
	HHBadgeText     string
	HHStatusMessage string
	AIHealthy       bool
	AIBadgeClass    string
	AIBadgeText     string
	AIStatusMessage string
	TGProxyHealthy  bool
	TGProxyBadge    string
	TGProxyText     string
	TGProxyMessage  string
}

// Server implements the WebUI and API HTTP endpoints.
type Server struct {
	st     *Store
	cfg    ServerConfig
	mux    *http.ServeMux
	tmpl   *template.Template
	static http.Handler
	disp   TaskDispatcher

	statusMu       sync.RWMutex
	cachedStatus   StatusSnapshot
	statusUpdating atomic.Bool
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

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pendingCount, err := s.st.CountPendingRawAds(ctx)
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

func (s *Server) handleHHRaise(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, TaskHHRaise, "Поднятие резюме на HeadHunter запущено в фоне!", "Поднятие резюме на HeadHunter уже выполняется!")
}

func (s *Server) handleTelegram(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, TaskTelegram, "Сбор и ранжирование из Telegram запущены в фоне!", "Обработка Telegram уже выполняется!")
}

func (s *Server) handleHeadHunter(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, TaskHeadHunter, "Сбор и ранжирование с HeadHunter запущены в фоне!", "Обработка HeadHunter уже выполняется!")
}

func (s *Server) handleTriggerDigest(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, TaskDigest, "Формирование и отправка дайджеста запущены в фоне!", "Формирование дайджеста уже выполняется!")
}

func (s *Server) triggerTask(w http.ResponseWriter, taskName, successMsg, alreadyRunningMsg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if s.disp == nil {
		fmt.Fprint(w, `<div class="status-banner error-banner">Диспетчер задач не инициализирован</div>`)
		return
	}
	if err := s.disp.Trigger(taskName); err != nil {
		if errors.Is(err, ErrTaskAlreadyRunning) {
			fmt.Fprintf(w, `<div class="status-banner warning-banner">%s</div>`, template.HTMLEscapeString(alreadyRunningMsg))
			fmt.Fprintf(w, `<span id="badge-%s" hx-swap-oob="outerHTML" class="status-badge checking" hx-get="api/tasks/%s/badge" hx-trigger="every 1s" hx-swap="outerHTML"><span class="spinner"></span> выполняется...</span>`, taskName, taskName)
			return
		}
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка запуска: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}
	fmt.Fprintf(w, `<div class="status-banner success-banner">%s</div>`, template.HTMLEscapeString(successMsg))
	fmt.Fprintf(w, `<span id="badge-%s" hx-swap-oob="outerHTML" class="status-badge checking" hx-get="api/tasks/%s/badge" hx-trigger="every 1s" hx-swap="outerHTML"><span class="spinner"></span> выполняется...</span>`, taskName, taskName)
}

func (s *Server) handleTaskBadge(w http.ResponseWriter, r *http.Request) {
	taskName := r.PathValue("task")
	switch taskName {
	case TaskTelegram, TaskHeadHunter, TaskDigest, TaskHHRaise:
	default:
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	item := s.getTaskStatus(r.Context(), taskName, time.Now().In(AppLocation))
	if item.IsRunning {
		fmt.Fprintf(w, `<span id="badge-%s" class="status-badge checking" hx-get="api/tasks/%s/badge" hx-trigger="every 1s" hx-swap="outerHTML"><span class="spinner"></span> выполняется...</span>`, taskName, taskName)
		return
	}
	if item.NeverRan {
		fmt.Fprintf(w, `<span id="badge-%s" class="status-badge error">еще не запускался</span>`, taskName)
		return
	}
	fmt.Fprintf(w, `<span id="badge-%s" class="status-badge %s">%s: %s</span>`,
		taskName,
		template.HTMLEscapeString(item.BadgeClass),
		template.HTMLEscapeString(item.LastRunAgo),
		template.HTMLEscapeString(item.LastResult),
	)
}

func (s *Server) handleAIStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := GetLLMConfig(ctx, s.st)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	checkCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	status := CheckLLMHealth(checkCtx, cfg.Endpoint, cfg.System1Model, cfg.System2Model)
	if status.IsHealthy {
		fmt.Fprintf(w, `<p><span class="status-badge ok">Доступен</span> %s (сервис: <code>%s</code>).</p>`,
			template.HTMLEscapeString(status.Message),
			template.HTMLEscapeString(cfg.Endpoint))
		return
	}

	fmt.Fprintf(w, `<p><span class="status-badge error">Недоступен</span> %s (сервис: <code>%s</code>).</p>`,
		template.HTMLEscapeString(status.Message),
		template.HTMLEscapeString(cfg.Endpoint))
}

func (s *Server) handleHeadHunterAuthStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	cookies = strings.TrimSpace(cookies)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if cookies == "" {
		fmt.Fprint(w, `<p><span class="status-badge warn">Без куки</span> Куки HeadHunter не настроены. Укажите куки в форме ниже.</p>`)
		return
	}

	checkCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	if err := NewHHClient(cookies).Auth(checkCtx); err != nil {
		fmt.Fprintf(w, `<p><span class="status-badge error">Ошибка авторизации</span> %s</p>`, template.HTMLEscapeString(err.Error()))
		return
	}
	fmt.Fprintf(w, `<p><span class="status-badge ok">Авторизован</span> Сессия HeadHunter активна и авторизована</p>`)
}

func (s *Server) handleTelegramAuthStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sessionPath := FindSession(s.cfg.ConfigDir)
	isAuthorized := false
	if sessionPath != "" {
		client := &TGClient{SessionPath: sessionPath}
		isAuthorized = client.Auth(ctx) == nil
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if isAuthorized {
		fmt.Fprintf(w, `
		<p><span class="status-badge ok">Авторизован</span> Сессия Telegram активна (файл: <code>%s</code>).</p>
		<button type="button" class="btn btn-secondary btn-sm" hx-get="/api/telegram/auth/qr" hx-target="#tg-auth-status" style="margin-top: 0.5rem;">Переавторизоваться через QR</button>
		`, template.HTMLEscapeString(sessionPath))
		return
	}

	fmt.Fprint(w, `
	<p><span class="status-badge warn">Не авторизован</span> Сессия Telegram отсутствует.</p>
	<div class="btn-group" style="margin: 0.5rem 0;">
		<button type="button" class="btn btn-secondary btn-sm" hx-get="/api/telegram/auth/qr" hx-target="#tg-auth-status">Войти через QR-код</button>
	</div>
	<div style="margin-top: 0.75rem;">
		<form hx-post="/api/telegram/auth/phone" hx-target="#tg-auth-status" style="display: flex; gap: 0.5rem; align-items: center;">
			<input type="text" name="phone" placeholder="+79991234567" style="max-width: 200px;">
			<button type="submit" class="btn btn-sm">Отправить код</button>
		</form>
	</div>
	`)
}

func (s *Server) tgClient(ctx context.Context) *TGClient {
	storedID, _ := s.st.GetSetting(ctx, "tg_api_id")
	storedHash, _ := s.st.GetSetting(ctx, "tg_api_hash")
	appID, appHash := Credentials(storedID, storedHash)

	sessionPath := FindSession(s.cfg.ConfigDir)
	if sessionPath == "" {
		sessionPath = filepath.Join(s.cfg.ConfigDir, "telegram.session")
	}
	return &TGClient{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}
}

func (s *Server) handleTelegramAuthQR(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	client := s.tgClient(ctx)

	qrSession, err := client.StartQRAuth(ctx)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка запуска QR-авторизации: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}

	if qrSession.IsComplete {
		fmt.Fprint(w, `<div class="status-banner success-banner">Успешно авторизовано! Сессия Telegram сохранена.</div>`)
		return
	}

	qrImageURL := fmt.Sprintf("https://api.qrserver.com/v1/create-qr-code/?size=200x200&data=%s", template.URLQueryEscaper(qrSession.URL))

	fmt.Fprintf(w, `
	<div style="text-align: center; margin: 1rem 0;">
		<p>Отсканируйте QR-код в мобильном приложении Telegram:<br><em>Настройки → Устройства → Подключить устройство</em></p>
		<img src="%s" alt="QR-код для входа в Telegram" style="border: 1px solid #333; padding: 0.5rem; border-radius: 8px; margin: 0.5rem 0;">
		<p><a href="%s" style="color: var(--accent-purple);">Открыть ссылку tg://login напрямую</a></p>
		<div hx-get="/api/telegram/auth/qr" hx-trigger="every 3s" hx-target="#tg-auth-status">
			<small style="color: var(--text-secondary);">Ожидание сканирования QR-кода...</small>
		</div>
	</div>
	`, qrImageURL, qrSession.URL)
}

func (s *Server) handleTelegramAuthPhone(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	phone := r.FormValue("phone")
	client := s.tgClient(ctx)

	phoneCodeHash, err := client.StartPhoneAuth(ctx, phone)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка отправки кода на %s: %s</div>`,
			template.HTMLEscapeString(phone), template.HTMLEscapeString(err.Error()))
		return
	}

	fmt.Fprintf(w, `
	<div style="margin: 1rem 0;">
		<p>Код подтверждения отправлен на номер <strong>%s</strong>.</p>
		<form hx-post="/api/telegram/auth/code" hx-target="#tg-auth-status">
			<input type="hidden" name="phone" value="%s">
			<input type="hidden" name="phone_code_hash" value="%s">
			<div class="form-row">
				<label>Код из Telegram / SMS</label>
				<input type="text" name="code" placeholder="12345" required style="max-width: 150px;">
			</div>
			<div class="form-row">
				<label>2FA-пароль (если включен)</label>
				<input type="password" name="password" placeholder="Облачный пароль" style="max-width: 250px;">
			</div>
			<button type="submit" class="btn btn-sm">Подтвердить вход</button>
		</form>
	</div>
	`, template.HTMLEscapeString(phone), template.HTMLEscapeString(phone), template.HTMLEscapeString(phoneCodeHash))
}

func (s *Server) handleTelegramAuthCode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	phone := r.FormValue("phone")
	code := r.FormValue("code")
	phoneCodeHash := r.FormValue("phone_code_hash")
	password := r.FormValue("password")

	client := s.tgClient(ctx)

	err := client.CompletePhoneAuth(ctx, phone, code, phoneCodeHash, password)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка входа: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}

	fmt.Fprint(w, `<div class="status-banner success-banner">Успешно авторизовано! Сессия Telegram создана и сохранена.</div>`)
}

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid Form", http.StatusBadRequest)
		return
	}

	updatedCount := 0
	for key, values := range r.PostForm {
		if len(values) > 0 {
			val := strings.TrimSpace(values[0])
			_ = s.st.SetSetting(ctx, key, val)
			updatedCount++
		}
	}

	if r.PostFormValue("hh_raise_enabled") == "" && strings.Contains(r.URL.RawQuery, "hh") {
		_ = s.st.SetSetting(ctx, "hh_raise_enabled", "false")
	}

	s.statusMu.Lock()
	s.cachedStatus = StatusSnapshot{}
	s.statusMu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<div class="status-banner success-banner">Сохранено настроек: %d. Изменения успешно применены.</div>`, updatedCount)
}

// TaskStatusItem represents execution state for a scheduled task row.
type TaskStatusItem struct {
	NeverRan        bool
	IsOverdueOrZero bool
	BadgeClass      string
	LastRunAgo      string
	LastResult      string
	IsRunning       bool
}

// PendingAdView represents an unprocessed ad waiting in the ingestion queue.
type PendingAdView struct {
	ID          string
	SourceLabel string
	URL         string
	PublishedAt string
	AgeAgo      string
	Snippet     string
}

// ReportViewData holds view models for the tabbed WebUI and settings forms.
type ReportViewData struct {
	ActiveTab   string
	CurrentDate string

	// Dashboard Component Status
	AIActive                bool
	AIHealthy               bool
	AIStatusBadgeClass      string
	AIStatusBadgeText       string
	AIStatusMessage         string
	AIModel                 string
	TelegramProxyActive     bool
	TelegramProxyBadgeClass string
	TelegramProxyBadgeText  string
	TelegramProxyMessage    string
	TelegramSessionActive   bool
	TelegramSessionPath     string
	TelegramChannelsCount   int
	TelegramFoldersCount    int
	HHCookiesSet            bool
	HHSessionActive         bool
	HHStatusBadgeClass      string
	HHStatusBadgeText       string
	HHStatusMessage         string
	HHRaiseEnabled          bool
	PendingAdsCount         int
	PendingAds              []PendingAdView
	TotalJobsCount          int
	UnrankedJobsCount       int
	ScheduleTime            string
	NextDigestInHours       int

	// Task Statuses
	TaskTelegram   TaskStatusItem
	TaskHeadhunter TaskStatusItem
	TaskDigest     TaskStatusItem
	TaskHHRaise    TaskStatusItem

	// Digest Tab
	HasDigest                  bool
	LastDigestTime             string
	LastDigestAgo              string
	LastDigestStatus           string
	LastDigestStatusBadgeClass string
	TotalDigestJobs            int
	DigestJobs                 []DigestItem
	RawDigestText              string

	// Telegram Tab
	TgChannelsRaw string
	TgBotToken    string
	TgChatID      string
	TgAppID       string
	TgAppHash     string

	// HeadHunter Tab
	HHCookies string
	HHQueries string

	// AI Settings Tab
	AILookFor      string
	AIAvoid        string
	AIMinScore     string
	AISystemPrompt string
	Endpoint       string
	System1Model   string
	System2Model   string

	// Legacy compat
	LastDigestReviewed   int
	LastDigestSelected   int
	TelegramLastFetchAgo string
	TelegramPostsCount   int
	HHQueriesCount       int
	HHLastFetchAgo       string
	HHPostsCount         int
	NormalizedJobsCount  int
	LastSortTime         string
	NextSortTime         string
}

func (s *Server) buildReportData(ctx context.Context, activeTab string) ReportViewData {
	now := time.Now().In(AppLocation)
	russianDate := formatRussianDate(now)

	pendingCount, _ := s.st.CountPendingRawAds(ctx)
	pendingAds, _ := s.st.GetPendingRawAds(ctx, 50)

	var pendingView []PendingAdView
	for _, ad := range pendingAds {
		label := ad.ID
		url := ""
		snippet := ""

		if ad.Source == "telegram" {
			var post struct {
				Channel string `json:"channel"`
				URL     string `json:"url"`
				Text    string `json:"text"`
			}
			if err := json.Unmarshal([]byte(ad.Payload), &post); err == nil {
				if post.Channel != "" {
					label = "@" + post.Channel
				}
				url = post.URL
				snippet = post.Text
			}
		} else if ad.Source == "headhunter" {
			var hh struct {
				Name string `json:"name"`
				URL  string `json:"alternate_url"`
			}
			if err := json.Unmarshal([]byte(ad.Payload), &hh); err == nil {
				if hh.Name != "" {
					label = "HH: " + hh.Name
				} else if ad.HHID != "" {
					label = "HH: " + ad.HHID
				}
				url = hh.URL
				snippet = hh.Name
			}
		}
		if snippet == "" {
			snippet = ad.Payload
		}
		snippet = strings.Join(strings.Fields(snippet), " ")
		runes := []rune(snippet)
		if len(runes) > 140 {
			snippet = string(runes[:140]) + "…"
		}

		pubTime := ad.PublishedAt.In(AppLocation)
		diff := now.Sub(pubTime)
		var ageAgo string
		if hours := int(diff.Hours()); hours >= 24 {
			ageAgo = fmt.Sprintf("%d дн. назад", hours/24)
		} else if hours > 0 {
			ageAgo = fmt.Sprintf("%d ч. назад", hours)
		} else if mins := int(diff.Minutes()); mins > 0 {
			ageAgo = fmt.Sprintf("%d мин. назад", mins)
		} else {
			ageAgo = "только что"
		}

		pendingView = append(pendingView, PendingAdView{
			ID:          ad.ID,
			SourceLabel: label,
			URL:         url,
			PublishedAt: pubTime.Format("15:04 02.01.2006"),
			AgeAgo:      ageAgo,
			Snippet:     snippet,
		})
	}
	if len(pendingView) > 50 {
		pendingView = pendingView[:50]
	}

	totalJobs, _ := s.st.CountJobs(ctx)
	unrankedJobs, _ := s.st.CountUnevaluatedJobs(ctx)

	var (
		lastDigestCreated          *time.Time
		lastDigestTime             = "еще не отправлялся"
		lastDigestAgo              = "еще не отправлялся"
		lastDigestStatus           = "delivered"
		lastDigestStatusBadgeClass = "ok"
		hasDigest                  = false
		rawDigestText              = ""
		lastDigestJobsCount        = 0
	)

	if lastDigest, err := s.st.GetLastDigest(ctx); err == nil && lastDigest != nil {
		hasDigest = true
		lastDigestCreated = &lastDigest.CreatedAt
		lastDigestTime = formatRussianDate(lastDigest.CreatedAt)
		diff := now.Sub(lastDigest.CreatedAt.In(AppLocation))
		if hours := int(diff.Hours()); hours > 0 {
			lastDigestAgo = fmt.Sprintf("%d ч. назад", hours)
		} else if mins := int(diff.Minutes()); mins > 0 {
			lastDigestAgo = fmt.Sprintf("%d мин. назад", mins)
		} else {
			lastDigestAgo = "только что"
		}
		rawDigestText = lastDigest.DigestText
		lastDigestJobsCount = strings.Count(rawDigestText, "<b><a href=\"")

		switch lastDigest.Status {
		case "delivered":
			lastDigestStatus = "Доставлен"
			lastDigestStatusBadgeClass = "ok"
		case "failed":
			lastDigestStatus = "Ошибка отправки"
			lastDigestStatusBadgeClass = "error"
		case "pending_delivery":
			lastDigestStatus = "Ожидает отправки"
			lastDigestStatusBadgeClass = "warn"
		default:
			lastDigestStatus = lastDigest.Status
			lastDigestStatusBadgeClass = "warn"
		}
	}

	eligibleJobs, _ := s.st.GetEligibleJobs(ctx, 100)
	digestVM := BuildViewModel(eligibleJobs)

	totalDigestJobs := lastDigestJobsCount
	if !hasDigest || totalDigestJobs == 0 {
		totalDigestJobs = len(digestVM.Items)
	}

	dbTGChannels, _ := s.st.CountDistinctTelegramChannels(ctx)
	dbTGFolders, _ := s.st.CountDistinctTelegramFolders(ctx)
	tgChannelsCount := dbTGChannels
	tgFoldersCount := dbTGFolders
	tgChannelsRaw, _ := s.st.GetSetting(ctx, "telegram_channels")
	if tgChannelsCount == 0 && tgChannelsRaw != "" {
		var chList []any
		if err := json.Unmarshal([]byte(tgChannelsRaw), &chList); err == nil && len(chList) > 0 {
			tgChannelsCount = len(chList)
		}
	}
	if tgChannelsCount == 0 {
		tgChannelsCount = 14
	}

	sessionPath := FindSession(s.cfg.ConfigDir)

	hhCookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	hhQueries, _ := s.st.GetSetting(ctx, "hh_queries")
	hhRaiseEnabled, _ := s.st.GetSetting(ctx, "hh_raise_enabled")
	hhCookiesSet := strings.TrimSpace(hhCookies) != ""

	llmCfg := GetLLMConfig(ctx, s.st)
	modelName := fmt.Sprintf("%s + %s", llmCfg.System1Model, llmCfg.System2Model)

	statusSnap := s.getServiceStatus(ctx)

	tgAppID, _ := s.st.GetSetting(ctx, "tg_api_id")
	tgAppHash, _ := s.st.GetSetting(ctx, "tg_api_hash")
	tgBotToken, _ := s.st.GetSetting(ctx, "telegram_token")
	tgChatID, _ := s.st.GetSetting(ctx, "telegram_chat_id")
	schedule, _ := s.st.GetSetting(ctx, "schedule")
	if schedule == "" {
		schedule = "11:00"
	}
	aiLookFor, _ := s.st.GetSetting(ctx, "ai_look_for")
	if aiLookFor == "" {
		aiLookFor = "Product Management, Marketing, Content, Growth, Tech/Digital roles"
	}
	aiAvoid, _ := s.st.GetSetting(ctx, "ai_avoid")
	if aiAvoid == "" {
		aiAvoid = "Software Engineering, DevOps, MLM, crypto scams, cold outreach sales"
	}
	aiMinScore, _ := s.st.GetSetting(ctx, "ai_min_score")
	if aiMinScore == "" {
		aiMinScore = "70"
	}
	aiSystemPrompt, _ := s.st.GetSetting(ctx, "ai_system_prompt")
	if strings.TrimSpace(aiSystemPrompt) == "" {
		aiSystemPrompt = DefaultAISystemPrompt
	}

	nextHours := calculateHoursUntil(now, schedule)

	tgCount, _ := s.st.CountAdsBySourceSince(ctx, "telegram", lastDigestCreated)
	hhCount, _ := s.st.CountAdsBySourceSince(ctx, "headhunter", lastDigestCreated)
	jobsCount, _ := s.st.CountJobsSince(ctx, lastDigestCreated)

	taskTG := s.getTaskStatus(ctx, TaskTelegram, now)
	taskHH := s.getTaskStatus(ctx, TaskHeadHunter, now)
	taskDigest := s.getTaskStatus(ctx, TaskDigest, now)
	taskHHRaise := s.getTaskStatus(ctx, TaskHHRaise, now)

	return ReportViewData{
		ActiveTab:               activeTab,
		CurrentDate:             russianDate,
		AIActive:                statusSnap.AIHealthy,
		AIHealthy:               statusSnap.AIHealthy,
		AIStatusBadgeClass:      statusSnap.AIBadgeClass,
		AIStatusBadgeText:       statusSnap.AIBadgeText,
		AIStatusMessage:         statusSnap.AIStatusMessage,
		AIModel:                 modelName,
		TelegramProxyActive:     statusSnap.TGProxyHealthy,
		TelegramProxyBadgeClass: statusSnap.TGProxyBadge,
		TelegramProxyBadgeText:  statusSnap.TGProxyText,
		TelegramProxyMessage:    statusSnap.TGProxyMessage,
		TelegramSessionActive:   statusSnap.TGSessionActive,
		TelegramSessionPath:     sessionPath,
		TelegramChannelsCount:   tgChannelsCount,
		TelegramFoldersCount:    tgFoldersCount,
		HHCookiesSet:            hhCookiesSet,
		HHSessionActive:         statusSnap.HHSessionActive,
		HHStatusBadgeClass:      statusSnap.HHBadgeClass,
		HHStatusBadgeText:       statusSnap.HHBadgeText,
		HHStatusMessage:         statusSnap.HHStatusMessage,
		HHRaiseEnabled:          hhRaiseEnabled == "true" || hhRaiseEnabled == "1" || hhRaiseEnabled == "",
		PendingAdsCount:         pendingCount,
		PendingAds:              pendingView,
		TotalJobsCount:          totalJobs,
		UnrankedJobsCount:       unrankedJobs,
		ScheduleTime:            schedule,
		NextDigestInHours:       nextHours,

		TaskTelegram:   taskTG,
		TaskHeadhunter: taskHH,
		TaskDigest:     taskDigest,
		TaskHHRaise:    taskHHRaise,

		HasDigest:                  hasDigest || totalDigestJobs > 0,
		LastDigestTime:             lastDigestTime,
		LastDigestAgo:              lastDigestAgo,
		LastDigestStatus:           lastDigestStatus,
		LastDigestStatusBadgeClass: lastDigestStatusBadgeClass,
		TotalDigestJobs:            totalDigestJobs,
		DigestJobs:                 digestVM.Items,
		RawDigestText:              rawDigestText,

		TgChannelsRaw: tgChannelsRaw,
		TgBotToken:    tgBotToken,
		TgChatID:      tgChatID,
		TgAppID:       tgAppID,
		TgAppHash:     tgAppHash,

		HHCookies: hhCookies,
		HHQueries: hhQueries,

		AILookFor:      aiLookFor,
		AIAvoid:        aiAvoid,
		AIMinScore:     aiMinScore,
		AISystemPrompt: aiSystemPrompt,
		Endpoint:       llmCfg.Endpoint,
		System1Model:   llmCfg.System1Model,
		System2Model:   llmCfg.System2Model,

		LastDigestReviewed:   totalJobs,
		LastDigestSelected:   totalDigestJobs,
		TelegramLastFetchAgo: "недавно",
		TelegramPostsCount:   tgCount,
		HHQueriesCount:       5,
		HHLastFetchAgo:       "недавно",
		HHPostsCount:         hhCount,
		NormalizedJobsCount:  jobsCount,
		LastSortTime:         "недавно",
		NextSortTime:         "30 минут",
	}
}

func calculateHoursUntil(now time.Time, scheduleHHMM string) int {
	parts := strings.Split(scheduleHHMM, ":")
	if len(parts) != 2 {
		return 4
	}
	targetHour, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	targetMin, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil {
		return 4
	}

	nowLocal := now.In(AppLocation)
	target := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), targetHour, targetMin, 0, 0, AppLocation)
	if !target.After(nowLocal) {
		target = target.Add(24 * time.Hour)
	}

	diff := target.Sub(nowLocal)
	hours := int(diff.Hours())
	if hours <= 0 {
		hours = 1
	}
	return hours
}

func formatRussianDate(t time.Time) string {
	tLocal := t.In(AppLocation)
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
	return fmt.Sprintf("%s, %d %s", weekdays[tLocal.Weekday()], tLocal.Day(), months[tLocal.Month()])
}

func (s *Server) getTaskStatus(ctx context.Context, taskName string, now time.Time) TaskStatusItem {
	if s.disp != nil && s.disp.IsRunning(taskName) {
		return TaskStatusItem{
			IsRunning:  true,
			BadgeClass: "checking",
		}
	}

	var sched ScheduleItem
	if sItem, err := s.st.GetScheduleTask(ctx, taskName); err == nil && sItem != nil {
		sched = *sItem
	}

	var lastDigestCreated *time.Time
	var totalDigestJobs int
	var lastDigestStatus string
	if lastDigest, err := s.st.GetLastDigest(ctx); err == nil && lastDigest != nil {
		lastDigestCreated = &lastDigest.CreatedAt
		totalDigestJobs = strings.Count(lastDigest.DigestText, "<b><a href=\"")
		lastDigestStatus = lastDigest.Status
	}

	switch taskName {
	case TaskTelegram:
		tgCount, _ := s.st.CountAdsBySourceSince(ctx, "telegram", lastDigestCreated)
		return buildTaskStatus(sched, nil, fmt.Sprintf("+%d постов", tgCount), "", 2*time.Hour+15*time.Minute, now)

	case TaskHeadHunter:
		hhCount, _ := s.st.CountAdsBySourceSince(ctx, "headhunter", lastDigestCreated)
		return buildTaskStatus(sched, nil, fmt.Sprintf("+%d вакансий", hhCount), "", 2*time.Hour+15*time.Minute, now)

	case TaskDigest:
		var lastDigestCreatedPtr *time.Time
		var digestFallbackResult string
		var digestFallbackStatus string
		if lastDigestCreated != nil {
			lastDigestCreatedPtr = lastDigestCreated
			switch lastDigestStatus {
			case "delivered":
				digestFallbackStatus = "success"
				digestFallbackResult = fmt.Sprintf("отправлено %d вакансий", totalDigestJobs)
			case "pending_delivery":
				digestFallbackStatus = "warning"
				digestFallbackResult = fmt.Sprintf("ожидает отправки (%d вакансий)", totalDigestJobs)
			case "failed":
				digestFallbackStatus = "error"
				digestFallbackResult = fmt.Sprintf("ошибка отправки (%d вакансий)", totalDigestJobs)
			default:
				digestFallbackStatus = "warning"
				digestFallbackResult = fmt.Sprintf("статус: %s (%d вакансий)", lastDigestStatus, totalDigestJobs)
			}
		}
		return buildTaskStatus(sched, lastDigestCreatedPtr, digestFallbackResult, digestFallbackStatus, 26*time.Hour, now)

	case TaskHHRaise:
		return buildTaskStatus(sched, nil, "поднято резюме", "", 5*time.Hour, now)

	default:
		return buildTaskStatus(sched, nil, "", "", 0, now)
	}
}

func buildTaskStatus(
	sched ScheduleItem,
	fallbackTime *time.Time,
	fallbackResult string,
	fallbackStatus string,
	maxInterval time.Duration,
	now time.Time,
) TaskStatusItem {
	var (
		lastRun *time.Time
		result  string
		status  string
	)

	if sched.LastRunAt != nil {
		lastRun = sched.LastRunAt
		result = sched.LastResult
		status = sched.LastStatus
	}

	if fallbackTime != nil && (lastRun == nil || fallbackTime.After(*lastRun)) {
		lastRun = fallbackTime
		result = fallbackResult
		if fallbackStatus != "" {
			status = fallbackStatus
		} else {
			status = "success"
		}
	}

	if lastRun == nil {
		return TaskStatusItem{
			NeverRan:        true,
			IsOverdueOrZero: true,
			BadgeClass:      "error",
			LastRunAgo:      "еще не запускался",
			LastResult:      "",
		}
	}

	diff := now.Sub(lastRun.In(AppLocation))
	var ago string
	if hours := int(diff.Hours()); hours > 0 {
		if days := hours / 24; days > 0 {
			ago = fmt.Sprintf("%d дн. назад", days)
		} else {
			ago = fmt.Sprintf("%d ч. назад", hours)
		}
	} else if mins := int(diff.Minutes()); mins > 0 {
		ago = fmt.Sprintf("%d мин. назад", mins)
	} else {
		ago = "только что"
	}

	if result == "" {
		result = fallbackResult
	}

	isOverdue := maxInterval > 0 && diff > maxInterval
	isFailed := status == "error" || status == "failed"
	isWarning := status == "warning" || status == "warn"

	badgeClass := "ok"
	if isFailed || isOverdue {
		badgeClass = "error"
	} else if isWarning {
		badgeClass = "warn"
	}

	return TaskStatusItem{
		NeverRan:        false,
		IsOverdueOrZero: isOverdue || isFailed || isWarning,
		BadgeClass:      badgeClass,
		LastRunAgo:      ago,
		LastResult:      result,
	}
}

func (s *Server) getServiceStatus(ctx context.Context) StatusSnapshot {
	hhCookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	hhCookies = strings.TrimSpace(hhCookies)

	s.statusMu.RLock()
	cached := s.cachedStatus
	hasValidCache := !cached.CheckedAt.IsZero() && cached.HHCookies == hhCookies
	isFresh := hasValidCache && time.Since(cached.CheckedAt) < 60*time.Second
	s.statusMu.RUnlock()

	if isFresh {
		return cached
	}

	if hasValidCache && s.statusUpdating.CompareAndSwap(false, true) {
		go func() {
			defer s.statusUpdating.Store(false)
			s.fetchServiceStatus(context.Background())
		}()
		return cached
	}

	return s.fetchServiceStatus(ctx)
}

func (s *Server) fetchServiceStatus(ctx context.Context) StatusSnapshot {
	hhCookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	hhCookies = strings.TrimSpace(hhCookies)
	sessionPath := FindSession(s.cfg.ConfigDir)
	llmCfg := GetLLMConfig(ctx, s.st)

	snap := StatusSnapshot{
		CheckedAt:       time.Now(),
		HHCookies:       hhCookies,
		HHBadgeClass:    "warn",
		HHBadgeText:     "Без куки",
		HHStatusMessage: "Куки HeadHunter не настроены",
		AIBadgeClass:    "error",
		AIBadgeText:     "Недоступен",
		AIStatusMessage: "LLM недоступен",
		TGProxyBadge:    "error",
		TGProxyText:     "Недоступен",
		TGProxyMessage:  "Telegram API недоступен",
	}

	var mu sync.Mutex
	var wg sync.WaitGroup

	if hhCookies != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hhCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if err := NewHHClient(hhCookies).Auth(hhCtx); err == nil {
				mu.Lock()
				snap.HHSessionActive = true
				snap.HHBadgeClass = "ok"
				snap.HHBadgeText = "ОК"
				snap.HHStatusMessage = "Сессия активна"
				mu.Unlock()
			} else {
				mu.Lock()
				snap.HHSessionActive = false
				snap.HHBadgeClass = "error"
				snap.HHBadgeText = "Требует вход"
				snap.HHStatusMessage = err.Error()
				mu.Unlock()
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		aiCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		aiHealth := CheckLLMHealth(aiCtx, llmCfg.Endpoint, llmCfg.System1Model, llmCfg.System2Model)
		mu.Lock()
		snap.AIHealthy = aiHealth.IsHealthy
		snap.AIStatusMessage = aiHealth.Message
		if aiHealth.IsHealthy {
			snap.AIBadgeClass = "ok"
			snap.AIBadgeText = "ОК"
		}
		mu.Unlock()
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		tgCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		tgProxyClient := NewTGClient("", 0)
		tgProxyHealth, _ := tgProxyClient.CheckHealth(tgCtx)
		mu.Lock()
		snap.TGProxyHealthy = tgProxyHealth.IsHealthy
		snap.TGProxyMessage = tgProxyHealth.Message
		if tgProxyHealth.IsHealthy {
			snap.TGProxyBadge = "ok"
			snap.TGProxyText = "ОК"
		}
		mu.Unlock()
	}()

	if sessionPath != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tgAuthCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			client := &TGClient{SessionPath: sessionPath}
			active := client.Auth(tgAuthCtx) == nil
			mu.Lock()
			snap.TGSessionActive = active
			mu.Unlock()
		}()
	}

	wg.Wait()

	s.statusMu.Lock()
	s.cachedStatus = snap
	s.statusMu.Unlock()

	return snap
}
