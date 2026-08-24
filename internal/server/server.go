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
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/browse"
	"jobstack/internal/db"
	"jobstack/internal/digest"
	"jobstack/internal/fetch/headhunter"
	tgfetch "jobstack/internal/fetch/telegram"
	"jobstack/internal/filter"
	"jobstack/internal/rank"
	tgbot "jobstack/internal/telegram"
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

// ReportViewData holds view models for the tabbed WebUI and settings forms.
type ReportViewData struct {
	ActiveTab              string
	CurrentDate            string

	// Dashboard Component Status
	AIActive               bool
	AIModel                string
	AIProvider             string
	AIEndpoint             string
	AIAPIKey               string
	TelegramSessionActive  bool
	TelegramSessionPath    string
	TelegramChannelsCount  int
	TelegramFoldersCount   int
	HHCookiesSet           bool
	HHRaiseEnabled         bool
	HHRefreshEnabled       bool
	HHRefreshTargetPercent int
	PendingAdsCount        int
	TotalJobsCount         int
	UnrankedJobsCount      int
	ScheduleTime           string
	NextDigestInHours      int

	// Digest Tab
	HasDigest              bool
	LastDigestTime         string
	LastDigestAgo          string
	LastDigestStatus       string
	TotalDigestJobs        int
	RecommendedJobs        []digest.DigestItem
	ConsiderJobs           []digest.DigestItem
	FallbackJobs           []digest.DigestItem
	RawDigestText          string

	// Telegram Tab
	TgChannelsRaw          string
	TgBotToken             string
	TgChatID               string
	TgAppID                string
	TgAppHash              string

	// HeadHunter Tab
	HHCookies              string
	HHQueries              string

	// AI Settings Tab
	TargetRoles            string
	TargetDomains          string
	MinSalary              string
	WorkMode               string
	ScoringRubric          string
	FilterPrompt           string
	RankPrompt             string
	DigestTemplate         string

	// Legacy fields for backward compatibility
	LastDigestReviewed     int
	LastDigestSelected     int
	TelegramLastFetchAgo   string
	TelegramPostsCount     int
	HHQueriesCount         int
	HHLastFetchAgo         string
	HHPostsCount           int
	NormalizedJobsCount    int
	LastSortTime           string
	NextSortTime           string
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
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /status", s.handleStatus)
	s.mux.HandleFunc("GET /", s.handleDashboard)
	s.mux.HandleFunc("GET /settings/editor", s.handleGetEditor)
	s.mux.HandleFunc("GET /settings/prompt", s.handleGetPrompt)
	s.mux.HandleFunc("POST /settings/prompt", s.handlePostPrompt)
	s.mux.HandleFunc("POST /settings/save", s.handleSettingsSave)
	s.mux.HandleFunc("POST /api/providers/save", s.handleProviderSave)
	s.mux.HandleFunc("POST /api/fetch-telegram", s.handleFetchTelegram)
	s.mux.HandleFunc("POST /api/fetch-hh", s.handleFetchHeadhunter)
	s.mux.HandleFunc("POST /api/filter", s.handleFilter)
	s.mux.HandleFunc("POST /api/normalize", s.handleFilter)
	s.mux.HandleFunc("POST /api/rank", s.handleRank)
	s.mux.HandleFunc("POST /api/trigger-digest", s.handleTriggerDigest)
	s.mux.HandleFunc("POST /api/hh/raise", s.handleHHRaise)
	s.mux.HandleFunc("POST /api/hh/refresh", s.handleHHRefresh)
	s.mux.HandleFunc("GET /api/telegram/auth/status", s.handleTelegramAuthStatus)
	s.mux.HandleFunc("GET /api/telegram/auth/qr", s.handleTelegramAuthQR)
	s.mux.HandleFunc("POST /api/telegram/auth/phone", s.handleTelegramAuthPhone)
	s.mux.HandleFunc("POST /api/telegram/auth/code", s.handleTelegramAuthCode)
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

func (s *Server) handleGetEditor(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	section := r.URL.Query().Get("section")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	switch section {
	case "tg-channels":
		val, _ := s.st.GetSetting(ctx, "telegram_channels")
		foldersCount, _ := s.st.CountDistinctTelegramFolders(ctx)
		channelsCount, _ := s.st.CountDistinctTelegramChannels(ctx)

		fmt.Fprintf(w, `
		<div class="editor-box" id="editor-tg-channels">
			<h4>Источники Telegram</h4>
			<p style="margin-bottom: 0.75rem; font-size: 0.9rem;">
				В вашей сессии отслеживается: <strong>%d каналов</strong> в <strong>%d папках</strong>.
				Здесь также можно вручную переопределить список каналов (JSON массив юзернеймов).
			</p>
			<form hx-post="settings/save" hx-target="#action-banner">
				<label><strong>Каналы Telegram (JSON или список юзернеймов)</strong></label>
				<textarea name="telegram_channels" rows="5" placeholder='["channel1", "channel2"]'>%s</textarea>
				<div class="btn-group">
					<button type="submit" class="btn">Сохранить</button>
					<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
				</div>
			</form>
		</div>
		`, channelsCount, foldersCount, template.HTMLEscapeString(val))

	case "tg-auth":
		status := tgfetch.CheckSessionStatus(s.cfg.ConfigDir)

		fmt.Fprintf(w, `
		<div class="editor-box" id="editor-tg-auth">
			<h4>Авторизация клиента Telegram (MTProto)</h4>
			<div id="tg-auth-status" hx-get="api/telegram/auth/status" hx-trigger="load">
				%s
			</div>
			<div class="btn-group">
				<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
			</div>
		</div>
		`, func() string {
			if status.IsAuthorized {
				return fmt.Sprintf(`<span class="status-badge ok">Авторизован</span> Сессия активна (<code>%s</code>).`, template.HTMLEscapeString(status.SessionPath))
			}
			return `<span class="status-badge warn">Не авторизован</span> Нажмите кнопку ниже для входа.`
		}())

	case "tg-bot":
		token, _ := s.st.GetSetting(ctx, "telegram_token")
		chatID, _ := s.st.GetSetting(ctx, "telegram_chat_id")
		appID, _ := s.st.GetSetting(ctx, "tg_api_id")
		appHash, _ := s.st.GetSetting(ctx, "tg_api_hash")

		fmt.Fprintf(w, `
		<div class="editor-box" id="editor-tg-bot">
			<form hx-post="settings/save" hx-target="#action-banner">
				<h4>Настройки Telegram бота и API</h4>
				<div class="form-row">
					<label>Telegram Bot Token (от @BotFather)</label>
					<input type="password" name="telegram_token" value="%s" placeholder="123456:ABC-DEF...">
				</div>
				<div class="form-row">
					<label>Telegram Chat ID (куда слать дайджест)</label>
					<input type="text" name="telegram_chat_id" value="%s" placeholder="123456789">
				</div>
				<div class="form-row">
					<label>App API ID (my.telegram.org)</label>
					<input type="text" name="tg_api_id" value="%s" placeholder="1234567">
				</div>
				<div class="form-row">
					<label>App API Hash</label>
					<input type="password" name="tg_api_hash" value="%s" placeholder="0123456789abcdef0123456789abcdef">
				</div>
				<div class="btn-group">
					<button type="submit" class="btn">Сохранить</button>
					<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
				</div>
			</form>
		</div>
		`, template.HTMLEscapeString(token), template.HTMLEscapeString(chatID), template.HTMLEscapeString(appID), template.HTMLEscapeString(appHash))

	case "hh-queries":
		queries, _ := s.st.GetSetting(ctx, "hh_queries")
		fmt.Fprintf(w, `
		<div class="editor-box" id="editor-hh-queries">
			<form hx-post="settings/save" hx-target="#action-banner">
				<label><strong>Поисковые фразы HeadHunter (через запятую или JSON)</strong></label>
				<textarea name="hh_queries" rows="4" placeholder="product manager, маркетолог, CPO">%s</textarea>
				<div class="btn-group">
					<button type="submit" class="btn">Сохранить</button>
					<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
				</div>
			</form>
		</div>
		`, template.HTMLEscapeString(queries))

	case "hh-cookies":
		cookies, _ := s.st.GetSetting(ctx, "hh_cookies")
		fmt.Fprintf(w, `
		<div class="editor-box" id="editor-hh-cookies">
			<form hx-post="settings/save" hx-target="#action-banner">
				<label><strong>Куки авторизации HeadHunter (JSON массив или строка hhtoken=...; hhuid=...)</strong></label>
				<textarea name="hh_cookies" rows="6" placeholder="hhtoken=...; hhuid=...">%s</textarea>
				<div class="btn-group">
					<button type="submit" class="btn">Сохранить</button>
					<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
				</div>
			</form>
		</div>
		`, template.HTMLEscapeString(cookies))

	case "hh-automation":
		raise, _ := s.st.GetSetting(ctx, "hh_raise_enabled")
		refresh, _ := s.st.GetSetting(ctx, "hh_refresh_enabled")
		percent, _ := s.st.GetSetting(ctx, "hh_refresh_target_percent")
		if percent == "" {
			percent = "97"
		}
		raiseChecked := ""
		if raise == "true" || raise == "1" || raise == "" {
			raiseChecked = "checked"
		}
		refreshChecked := ""
		if refresh == "true" || refresh == "1" {
			refreshChecked = "checked"
		}

		fmt.Fprintf(w, `
		<div class="editor-box" id="editor-hh-automation">
			<form hx-post="settings/save" hx-target="#action-banner">
				<h4>Автоматизация HeadHunter</h4>
				<div class="form-row">
					<label>
						<input type="checkbox" name="hh_raise_enabled" value="true" %s>
						Включить авто-поднятие резюме (~раз в 4 часа)
					</label>
				</div>
				<div class="form-row">
					<label>
						<input type="checkbox" name="hh_refresh_enabled" value="true" %s>
						Включить прокачку активности (~раз в 6 часов)
					</label>
				</div>
				<div class="form-row">
					<label>Целевой процент активности (%%)</label>
					<input type="number" name="hh_refresh_target_percent" value="%s" min="50" max="100">
				</div>
				<div class="btn-group">
					<button type="submit" class="btn">Сохранить</button>
					<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
				</div>
			</form>
		</div>
		`, raiseChecked, refreshChecked, template.HTMLEscapeString(percent))

	case "ai":
		providers, _ := s.st.GetActiveProviders(ctx)
		pName := "OpenCode Go"
		pModel := "ox-alpha-free"
		pEndpoint := "https://opencode.ai/zen/go/v1"
		pKey := ""
		if len(providers) > 0 {
			pName = providers[0].Name
			pModel = providers[0].Model
			pEndpoint = providers[0].Endpoint
			pKey = providers[0].APIKey
		}

		fmt.Fprintf(w, `
		<div class="editor-box" id="editor-ai">
			<form hx-post="api/providers/save" hx-target="#action-banner">
				<h4>Настройки AI Провайдера</h4>
				<div class="form-row">
					<label>Имя провайдера</label>
					<input type="text" name="name" value="%s" placeholder="OpenCode Go">
				</div>
				<div class="form-row">
					<label>API Endpoint</label>
					<input type="text" name="endpoint" value="%s" placeholder="https://opencode.ai/zen/go/v1">
				</div>
				<div class="form-row">
					<label>Модель</label>
					<input type="text" name="model" value="%s" placeholder="ox-alpha-free">
				</div>
				<div class="form-row">
					<label>API Ключ</label>
					<input type="password" name="api_key" value="%s" placeholder="sk-...">
				</div>
				<div class="btn-group">
					<button type="submit" class="btn">Сохранить</button>
					<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
				</div>
			</form>
		</div>
		`, template.HTMLEscapeString(pName), template.HTMLEscapeString(pEndpoint), template.HTMLEscapeString(pModel), template.HTMLEscapeString(pKey))

	case "schedule":
		sched, _ := s.st.GetSetting(ctx, "schedule")
		if sched == "" {
			sched = "11:00"
		}
		fmt.Fprintf(w, `
		<div class="editor-box" id="editor-schedule">
			<form hx-post="settings/save" hx-target="#action-banner">
				<div class="form-row">
					<label><strong>Время ежедневной отправки дайджеста (HH:MM по GMT+3)</strong></label>
					<input type="text" name="schedule" value="%s" placeholder="11:00" style="max-width: 150px;">
				</div>
				<div class="btn-group">
					<button type="submit" class="btn">Сохранить</button>
					<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
				</div>
			</form>
		</div>
		`, template.HTMLEscapeString(sched))

	default:
		http.Error(w, "Unknown section", http.StatusBadRequest)
	}
}

func (s *Server) handleGetPrompt(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := r.URL.Query().Get("key")
	if key == "" {
		key = "filter_prompt"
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
				<button type="submit" class="btn">Сохранить</button>
				<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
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
	fmt.Fprintf(w, `<div class="status-banner success-banner">Настройки <strong>%s</strong> сохранены!</div>`, template.HTMLEscapeString(key))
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

	// Handle checkboxes when unchecked
	if r.PostFormValue("hh_raise_enabled") == "" && strings.Contains(r.URL.RawQuery, "hh") {
		_ = s.st.SetSetting(ctx, "hh_raise_enabled", "false")
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<div class="status-banner success-banner">Сохранено настроек: %d. Изменения успешно применены.</div>`, updatedCount)
}

func (s *Server) handleProviderSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid Form", http.StatusBadRequest)
		return
	}

	name := r.FormValue("name")
	endpoint := r.FormValue("endpoint")
	model := r.FormValue("model")
	apiKey := r.FormValue("api_key")

	if name == "" || endpoint == "" || model == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<div class="status-banner error-banner">Имя, Endpoint и Модель обязательны!</div>`)
		return
	}

	p := db.Provider{
		Name:     name,
		Endpoint: endpoint,
		Model:    model,
		APIKey:   apiKey,
		Priority: 1,
		IsActive: true,
	}

	err := s.st.SaveProvider(ctx, p)
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка сохранения провайдера: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<div class="status-banner success-banner">AI Провайдер <strong>%s (%s)</strong> сохранен как активный!</div>`,
		template.HTMLEscapeString(name), template.HTMLEscapeString(model))
}

func (s *Server) handleHHRaise(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<div class="status-banner error-banner">Куки HeadHunter не настроены. Заполните поле hh_cookies в настройках.</div>`)
		return
	}

	session := browse.NewHumanSession(browse.SessionConfig{
		Cookies: cookies,
	})

	res, err := session.RaiseResumes(ctx)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка поднятия резюме: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}

	fmt.Fprintf(w, `<div class="status-banner success-banner">Результат поднятия резюме: %s</div>`, template.HTMLEscapeString(res.Message))
}

func (s *Server) handleHHRefresh(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<div class="status-banner error-banner">Куки HeadHunter не настроены. Заполните поле hh_cookies в настройках.</div>`)
		return
	}

	targetPercentStr, _ := s.st.GetSetting(ctx, "hh_refresh_target_percent")
	targetPercent, _ := strconv.Atoi(targetPercentStr)
	if targetPercent <= 0 {
		targetPercent = 100
	}

	queriesRaw, _ := s.st.GetSetting(ctx, "hh_queries")
	var queries []string
	if queriesRaw != "" {
		_ = json.Unmarshal([]byte(queriesRaw), &queries)
	}

	session := browse.NewHumanSession(browse.SessionConfig{
		Cookies: cookies,
	})

	res, err := session.RefreshActivity(ctx, s.st, targetPercent, 1, queries)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка прокачки активности: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}

	fmt.Fprintf(w, `<div class="status-banner success-banner">Результат прокачки активности: %s</div>`, template.HTMLEscapeString(res.Message))
}

func (s *Server) handleTelegramAuthStatus(w http.ResponseWriter, r *http.Request) {
	status := tgfetch.CheckSessionStatus(s.cfg.ConfigDir)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status.IsAuthorized {
		fmt.Fprintf(w, `
		<p><span class="status-badge ok">Авторизован</span> Сессия Telegram активна (файл: <code>%s</code>).</p>
		<button type="button" class="btn btn-secondary btn-sm" hx-get="/api/telegram/auth/qr" hx-target="#tg-auth-status" style="margin-top: 0.5rem;">Переавторизоваться через QR</button>
		`, template.HTMLEscapeString(status.SessionPath))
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

func (s *Server) handleTelegramAuthQR(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	appID, _ := strconv.Atoi(getEnv("TG_API_ID", "0"))
	appHash := getEnv("TG_API_HASH", "")
	if appID == 0 {
		val, _ := s.st.GetSetting(ctx, "tg_api_id")
		appID, _ = strconv.Atoi(val)
	}
	if appHash == "" {
		appHash, _ = s.st.GetSetting(ctx, "tg_api_hash")
	}

	sessionPath := findSessionFile(s.cfg.ConfigDir)
	if sessionPath == "" {
		sessionPath = s.cfg.ConfigDir + "/telegram.session"
	}

	cfg := tgfetch.ClientConfig{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}

	qrSession, err := s.authMgr.GetQRAuth(ctx, cfg)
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
		<img src="%s" alt="Telegram Login QR Code" style="border: 1px solid #333; padding: 0.5rem; border-radius: 8px; margin: 0.5rem 0;">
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

	appID, _ := strconv.Atoi(getEnv("TG_API_ID", "0"))
	appHash := getEnv("TG_API_HASH", "")
	if appID == 0 {
		val, _ := s.st.GetSetting(ctx, "tg_api_id")
		appID, _ = strconv.Atoi(val)
	}
	if appHash == "" {
		appHash, _ = s.st.GetSetting(ctx, "tg_api_hash")
	}

	sessionPath := findSessionFile(s.cfg.ConfigDir)
	if sessionPath == "" {
		sessionPath = s.cfg.ConfigDir + "/telegram.session"
	}

	cfg := tgfetch.ClientConfig{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}

	_, err := s.authMgr.StartPhoneAuth(ctx, cfg, phone)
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
			<div class="form-row">
				<label>Код из Telegram / SMS</label>
				<input type="text" name="code" placeholder="12345" required style="max-width: 150px;">
			</div>
			<div class="form-row">
				<label>2FA Пароль (если включен)</label>
				<input type="password" name="password" placeholder="Облачный пароль" style="max-width: 250px;">
			</div>
			<button type="submit" class="btn btn-sm">Подтвердить вход</button>
		</form>
	</div>
	`, template.HTMLEscapeString(phone), template.HTMLEscapeString(phone))
}

func (s *Server) handleTelegramAuthCode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	phone := r.FormValue("phone")
	code := r.FormValue("code")
	password := r.FormValue("password")

	appID, _ := strconv.Atoi(getEnv("TG_API_ID", "0"))
	appHash := getEnv("TG_API_HASH", "")
	if appID == 0 {
		val, _ := s.st.GetSetting(ctx, "tg_api_id")
		appID, _ = strconv.Atoi(val)
	}
	if appHash == "" {
		appHash, _ = s.st.GetSetting(ctx, "tg_api_hash")
	}

	sessionPath := findSessionFile(s.cfg.ConfigDir)
	if sessionPath == "" {
		sessionPath = s.cfg.ConfigDir + "/telegram.session"
	}

	cfg := tgfetch.ClientConfig{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}

	err := s.authMgr.SubmitPhoneCode(ctx, cfg, phone, code, password)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка входа: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}

	fmt.Fprint(w, `<div class="status-banner success-banner">Успешно авторизовано! Сессия Telegram создана и сохранена.</div>`)
}

func (s *Server) handleFetchTelegram(w http.ResponseWriter, r *http.Request) {
	go func() {
		fetchCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		sessionPath := findSessionFile(s.cfg.ConfigDir)
		if sessionPath == "" {
			return
		}

		appID, _ := strconv.Atoi(getEnv("TG_API_ID", "0"))
		appHash := getEnv("TG_API_HASH", "")
		if appID == 0 {
			if val, err := s.st.GetSetting(fetchCtx, "tg_api_id"); err == nil && val != "" {
				appID, _ = strconv.Atoi(val)
			}
		}
		if appHash == "" {
			if val, err := s.st.GetSetting(fetchCtx, "tg_api_hash"); err == nil {
				appHash = val
			}
		}

		fetcher := tgfetch.NewFetcher(tgfetch.ClientConfig{
			AppID:       appID,
			AppHash:     appHash,
			SessionPath: sessionPath,
		})

		count, err := fetcher.FetchAllFolders(fetchCtx, s.st, 50)
		if err != nil {
			slog.Warn("telegram on-demand fetch error", "error", err)
		} else {
			slog.Info("telegram on-demand fetch completed", "new_messages", count)
		}
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Сбор постов из Telegram запущен в фоне!</div>`)
}

func (s *Server) handleFetchHeadhunter(w http.ResponseWriter, r *http.Request) {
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

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Сбор вакансий с HeadHunter запущен в фоне!</div>`)
}

func (s *Server) handleFilter(w http.ResponseWriter, r *http.Request) {
	go func() {
		filt := filter.New(s.st)
		normCtx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		_, _, _ = filt.ProcessAllPending(normCtx, 100)
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Фильтрация и нормализация объявлений запущены в фоне!</div>`)
}

func (s *Server) handleRank(w http.ResponseWriter, r *http.Request) {
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()

		cls := rank.New(s.st)
		proc, scored, err := cls.BackfillUnrankedJobs(bgCtx, 50)
		if err != nil {
			slog.Error("ranking backfill failed", "error", err)
		} else {
			slog.Info("ranking backfill completed", "processed", proc, "scored", scored)
		}
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Ранжирование вакансий запущено в фоне!</div>`)
}

func (s *Server) handleTriggerDigest(w http.ResponseWriter, r *http.Request) {
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		jobs, err := s.st.GetJobs(bgCtx, 50)
		if err != nil || len(jobs) == 0 {
			return
		}

		cls := rank.New(s.st)
		scoredJobs, err := cls.RankJobs(bgCtx, jobs)
		if err != nil {
			slog.Error("background digest classification failed", "error", err)
			return
		}

		tmpl, _ := s.st.GetSetting(bgCtx, "digest_template")
		fullDigestText := digest.FormatFull(scoredJobs, tmpl)
		tgDigestText := digest.Format(scoredJobs, tmpl)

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
			_ = bot.SendMessage(bgCtx, chatID, tgDigestText, "HTML")
		}
		_, _ = s.st.SaveDigest(bgCtx, fullDigestText, "delivered")
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Формирование и отправка дайджеста запущены в фоне!</div>`)
}

func (s *Server) buildReportData(ctx context.Context, activeTab string) ReportViewData {
	now := time.Now().In(AppLocation)
	russianDate := formatRussianDate(now)

	// Ingestion counts
	pendingAds, _ := s.st.GetPendingRawAds(ctx, 10000)
	pendingCount := len(pendingAds)
	totalJobs, _ := s.st.CountJobs(ctx)
	unrankedJobs, _ := s.st.CountUnrankedJobs(ctx)

	// Last digest
	var (
		lastDigestCreated *time.Time
		lastDigestTime    = "еще не отправлялся"
		lastDigestAgo     = "еще не отправлялся"
		lastDigestStatus  = "delivered"
		hasDigest         = false
		rawDigestText     = ""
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
		lastDigestStatus = lastDigest.Status
		rawDigestText = lastDigest.DigestText
	}

	// Ranked jobs for Digest view
	rankedJobs, _ := s.st.GetRankedJobs(ctx, 100)
	scored := digest.JobsToScoredJobs(rankedJobs)
	digestVM := digest.BuildViewModel(scored)

	totalDigestJobs := len(digestVM.Recommended) + len(digestVM.Consider) + len(digestVM.Fallback)

	// Telegram status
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

	tgStatus := tgfetch.CheckSessionStatus(s.cfg.ConfigDir)

	// HeadHunter status
	hhCookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	hhQueries, _ := s.st.GetSetting(ctx, "hh_queries")
	hhRaiseEnabled, _ := s.st.GetSetting(ctx, "hh_raise_enabled")
	hhRefreshEnabled, _ := s.st.GetSetting(ctx, "hh_refresh_enabled")
	hhRefreshTargetPercentStr, _ := s.st.GetSetting(ctx, "hh_refresh_target_percent")
	hhRefreshTargetPercent, _ := strconv.Atoi(hhRefreshTargetPercentStr)
	if hhRefreshTargetPercent <= 0 {
		hhRefreshTargetPercent = 97
	}

	// AI Provider
	providers, _ := s.st.GetActiveProviders(ctx)
	providerName := "OpenCode Go"
	modelName := "ox-alpha-free"
	endpoint := "https://opencode.ai/zen/go/v1"
	apiKey := ""
	aiActive := false
	if len(providers) > 0 {
		providerName = providers[0].Name
		modelName = providers[0].Model
		endpoint = providers[0].Endpoint
		apiKey = providers[0].APIKey
		aiActive = providers[0].IsActive
	}

	// Settings
	tgAppID, _ := s.st.GetSetting(ctx, "tg_api_id")
	tgAppHash, _ := s.st.GetSetting(ctx, "tg_api_hash")
	tgBotToken, _ := s.st.GetSetting(ctx, "telegram_token")
	tgChatID, _ := s.st.GetSetting(ctx, "telegram_chat_id")
	schedule, _ := s.st.GetSetting(ctx, "schedule")
	if schedule == "" {
		schedule = "11:00"
	}
	targetRoles, _ := s.st.GetSetting(ctx, "target_roles")
	targetDomains, _ := s.st.GetSetting(ctx, "target_domains")
	minSalary, _ := s.st.GetSetting(ctx, "min_salary")
	workMode, _ := s.st.GetSetting(ctx, "work_mode")
	scoringRubric, _ := s.st.GetSetting(ctx, "scoring_rubric")
	filterPrompt, _ := s.st.GetSetting(ctx, "filter_prompt")
	rankPrompt, _ := s.st.GetSetting(ctx, "rank_prompt")
	digestTmpl, _ := s.st.GetSetting(ctx, "digest_template")

	nextHours := calculateHoursUntil(now, schedule)

	tgCount, _ := s.st.CountAdsBySourceSince(ctx, "telegram", lastDigestCreated)
	hhCount, _ := s.st.CountAdsBySourceSince(ctx, "headhunter", lastDigestCreated)
	jobsCount, _ := s.st.CountJobsSince(ctx, lastDigestCreated)

	return ReportViewData{
		ActiveTab:              activeTab,
		CurrentDate:            russianDate,
		AIActive:               aiActive,
		AIModel:                modelName,
		AIProvider:             providerName,
		AIEndpoint:             endpoint,
		AIAPIKey:               apiKey,
		TelegramSessionActive:  tgStatus.IsAuthorized,
		TelegramSessionPath:    tgStatus.SessionPath,
		TelegramChannelsCount:  tgChannelsCount,
		TelegramFoldersCount:   tgFoldersCount,
		HHCookiesSet:           len(strings.TrimSpace(hhCookies)) > 0,
		HHRaiseEnabled:         hhRaiseEnabled == "true" || hhRaiseEnabled == "1" || hhRaiseEnabled == "",
		HHRefreshEnabled:       hhRefreshEnabled == "true" || hhRefreshEnabled == "1",
		HHRefreshTargetPercent: hhRefreshTargetPercent,
		PendingAdsCount:        pendingCount,
		TotalJobsCount:         totalJobs,
		UnrankedJobsCount:      unrankedJobs,
		ScheduleTime:           schedule,
		NextDigestInHours:      nextHours,

		HasDigest:              hasDigest || totalDigestJobs > 0,
		LastDigestTime:         lastDigestTime,
		LastDigestAgo:          lastDigestAgo,
		LastDigestStatus:       lastDigestStatus,
		TotalDigestJobs:        totalDigestJobs,
		RecommendedJobs:        digestVM.Recommended,
		ConsiderJobs:           digestVM.Consider,
		FallbackJobs:           digestVM.Fallback,
		RawDigestText:          rawDigestText,

		TgChannelsRaw:          tgChannelsRaw,
		TgBotToken:             tgBotToken,
		TgChatID:               tgChatID,
		TgAppID:                tgAppID,
		TgAppHash:              tgAppHash,

		HHCookies:              hhCookies,
		HHQueries:              hhQueries,

		TargetRoles:            targetRoles,
		TargetDomains:          targetDomains,
		MinSalary:              minSalary,
		WorkMode:               workMode,
		ScoringRubric:          scoringRubric,
		FilterPrompt:           filterPrompt,
		RankPrompt:             rankPrompt,
		DigestTemplate:         digestTmpl,

		// Legacy compat
		LastDigestReviewed:     totalJobs,
		LastDigestSelected:     totalDigestJobs,
		TelegramLastFetchAgo:   "недавно",
		TelegramPostsCount:     tgCount,
		HHQueriesCount:         5,
		HHLastFetchAgo:         "недавно",
		HHPostsCount:           hhCount,
		NormalizedJobsCount:    jobsCount,
		LastSortTime:           "недавно",
		NextSortTime:           "30 минут",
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

func findSessionFile(configDir string) string {
	candidates := []string{
		filepath.Join(configDir, "telegram.session"),
		filepath.Join(configDir, "tg_session.session"),
		filepath.Join(configDir, "telethon.session"),
		"/etc/jobstack/telegram.session",
		"/home/user/.config/jobstack/telegram.session",
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() && fi.Size() > 0 {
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
