package server

import (
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"jobstack/internal/db"
	tgfetch "jobstack/internal/fetch/telegram"
	"jobstack/internal/filter"
	"jobstack/internal/rank"
)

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
				<h4>Настройки Telegram-бота и API</h4>
				<div class="form-row">
					<label>Токен Telegram-бота (от @BotFather)</label>
					<input type="password" name="telegram_token" value="%s" placeholder="123456:ABC-DEF...">
				</div>
				<div class="form-row">
					<label>ID Telegram-чата (куда слать дайджест)</label>
					<input type="text" name="telegram_chat_id" value="%s" placeholder="123456789">
				</div>
				<div class="form-row">
					<label>App API ID (от my.telegram.org)</label>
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
			percent = "90"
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
		pID := int64(0)
		pName := "OpenCode Go"
		pModel := "ox-alpha-free"
		pEndpoint := "https://opencode.ai/zen/go/v1"
		pKey := ""
		if len(providers) > 0 {
			pID = providers[0].ID
			pName = providers[0].Name
			pModel = providers[0].Model
			pEndpoint = providers[0].Endpoint
			pKey = providers[0].APIKey
		}

		fmt.Fprintf(w, `
		<div class="editor-box" id="editor-ai">
			<form hx-post="api/providers/save" hx-target="#action-banner">
				<input type="hidden" name="id" value="%d">
				<h4>Настройки AI-провайдера</h4>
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
					<input type="text" name="model" value="%s" placeholder="hy3">
				</div>
				<div class="form-row">
					<label>API-ключ</label>
					<input type="password" name="api_key" value="%s" placeholder="sk-...">
				</div>
				<div class="btn-group">
					<button type="submit" class="btn">Сохранить</button>
					<button type="button" class="btn btn-secondary" onclick="this.closest('.editor-box').remove()">Закрыть</button>
				</div>
			</form>
		</div>
		`, pID, template.HTMLEscapeString(pName), template.HTMLEscapeString(pEndpoint), template.HTMLEscapeString(pModel), template.HTMLEscapeString(pKey))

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
	if val == "" {
		if key == "filter_prompt" {
			val = filter.DefaultFilterPrompt
		} else if key == "rank_prompt" {
			val = rank.DefaultRankPrompt
		}
	}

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

	var providerID int64
	if idStr := strings.TrimSpace(r.FormValue("id")); idStr != "" {
		providerID, _ = strconv.ParseInt(idStr, 10, 64)
	}

	p := db.Provider{
		ID:       providerID,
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
	fmt.Fprintf(w, `<div class="status-banner success-banner">AI-провайдер <strong>%s (%s)</strong> сохранен как активный!</div>`,
		template.HTMLEscapeString(name), template.HTMLEscapeString(model))
}
