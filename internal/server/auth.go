package server

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"jobstack/internal/hh"
	"jobstack/internal/llm"
	"jobstack/internal/tg"
)

func (s *Server) handleAIStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := llm.GetConfig(ctx, s.st)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	checkCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	status := llm.CheckHealth(checkCtx, cfg.Endpoint, cfg.System1Model, cfg.System2Model)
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

	if err := hh.New(cookies).Auth(checkCtx); err != nil {
		fmt.Fprintf(w, `<p><span class="status-badge error">Ошибка авторизации</span> %s</p>`, template.HTMLEscapeString(err.Error()))
		return
	}
	fmt.Fprintf(w, `<p><span class="status-badge ok">Авторизован</span> Сессия HeadHunter активна и авторизована</p>`)
}

func (s *Server) handleTelegramAuthStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sessionPath := tg.FindSession(s.cfg.ConfigDir)
	isAuthorized := false
	if sessionPath != "" {
		client := &tg.Client{SessionPath: sessionPath}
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

func (s *Server) tgClient(ctx context.Context) *tg.Client {
	storedID, _ := s.st.GetSetting(ctx, "tg_api_id")
	storedHash, _ := s.st.GetSetting(ctx, "tg_api_hash")
	appID, appHash := tg.Credentials(storedID, storedHash)

	sessionPath := tg.FindSession(s.cfg.ConfigDir)
	if sessionPath == "" {
		sessionPath = filepath.Join(s.cfg.ConfigDir, "telegram.session")
	}
	return &tg.Client{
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
