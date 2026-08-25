package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	tgfetch "jobstack/internal/fetch/telegram"
)

// BrowserViewModel provides data to the tg_browser.html template.
type BrowserViewModel struct {
	Folders    []tgfetch.FolderInfo
	Unassigned []tgfetch.ChannelDetail
	Error      string
}

func (s *Server) handleTelegramBrowser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	status := tgfetch.CheckSessionStatus(s.cfg.ConfigDir)
	if !status.IsAuthorized {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `
		<div class="empty-state" style="padding: 2rem;">
			<h3>Сессия Telegram не активна</h3>
			<p>Чтобы просматривать папки и управлять каналами, выполните вход в аккаунт в блоке авторизации выше.</p>
		</div>`)
		return
	}

	cfg := s.tgClientConfig(ctx)
	fetcher := tgfetch.NewFetcher(cfg)

	data, err := fetcher.GetBrowserData(ctx)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		_ = s.tmpl.ExecuteTemplate(w, "tg_browser.html", BrowserViewModel{
			Error: err.Error(),
		})
		return
	}

	_ = s.tmpl.ExecuteTemplate(w, "tg_browser.html", BrowserViewModel{
		Folders:    data.Folders,
		Unassigned: data.Unassigned,
	})
}

func (s *Server) handleTelegramAddChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	folderID, _ := strconv.Atoi(r.FormValue("folder_id"))
	rawChannel := r.FormValue("channel")

	cfg := s.tgClientConfig(ctx)
	fetcher := tgfetch.NewFetcher(cfg)

	_, err := fetcher.AddChannelToFolder(ctx, folderID, rawChannel)
	data, fetchErr := fetcher.GetBrowserData(ctx)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var vm BrowserViewModel
	if data != nil {
		vm.Folders = data.Folders
		vm.Unassigned = data.Unassigned
	}
	if err != nil {
		vm.Error = err.Error()
	} else if fetchErr != nil {
		vm.Error = fetchErr.Error()
	}

	_ = s.tmpl.ExecuteTemplate(w, "tg_browser.html", vm)
}

func (s *Server) handleTelegramMoveChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	folderID, _ := strconv.Atoi(r.FormValue("folder_id"))
	channelID, _ := strconv.ParseInt(r.FormValue("channel_id"), 10, 64)
	accessHash, _ := strconv.ParseInt(r.FormValue("access_hash"), 10, 64)

	cfg := s.tgClientConfig(ctx)
	fetcher := tgfetch.NewFetcher(cfg)

	err := fetcher.MoveChannelToFolder(ctx, folderID, channelID, accessHash)
	data, fetchErr := fetcher.GetBrowserData(ctx)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var vm BrowserViewModel
	if data != nil {
		vm.Folders = data.Folders
		vm.Unassigned = data.Unassigned
	}
	if err != nil {
		vm.Error = err.Error()
	} else if fetchErr != nil {
		vm.Error = fetchErr.Error()
	}

	_ = s.tmpl.ExecuteTemplate(w, "tg_browser.html", vm)
}

func (s *Server) handleTelegramLeaveChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	channelID, _ := strconv.ParseInt(r.FormValue("channel_id"), 10, 64)
	accessHash, _ := strconv.ParseInt(r.FormValue("access_hash"), 10, 64)

	cfg := s.tgClientConfig(ctx)
	fetcher := tgfetch.NewFetcher(cfg)

	err := fetcher.LeaveChannel(ctx, channelID, accessHash)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		slog.Error("failed to leave telegram channel", "channel_id", channelID, "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	slog.Info("successfully left telegram channel", "channel_id", channelID)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<!-- left channel -->`))
}

func (s *Server) handleTelegramExportChannels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	status := tgfetch.CheckSessionStatus(s.cfg.ConfigDir)
	if !status.IsAuthorized {
		http.Error(w, "сессия Telegram не активна", http.StatusUnauthorized)
		return
	}

	cfg := s.tgClientConfig(ctx)
	fetcher := tgfetch.NewFetcher(cfg)

	data, err := fetcher.GetBrowserData(ctx)
	if err != nil {
		http.Error(w, "ошибка загрузки каналов: "+err.Error(), http.StatusInternalServerError)
		return
	}

	var sb strings.Builder
	nowStr := time.Now().In(AppLocation).Format("02.01.2006, 15:04")
	sb.WriteString(fmt.Sprintf("# Telegram-каналы (Jobstack)\n\n*Экспортировано: %s*\n\n", nowStr))

	totalChannels := 0
	for _, folder := range data.Folders {
		sb.WriteString(fmt.Sprintf("## 📁 %s (%d)\n\n", folder.Title, len(folder.Channels)))
		for _, ch := range folder.Channels {
			totalChannels++
			link := ch.Link
			if link == "" {
				link = fmt.Sprintf("https://t.me/c/%d/1", ch.ID)
			}
			if ch.Username != "" {
				sb.WriteString(fmt.Sprintf("- [%s](%s) (`@%s`)\n", ch.Title, link, ch.Username))
			} else {
				sb.WriteString(fmt.Sprintf("- [%s](%s)\n", ch.Title, link))
			}
		}
		sb.WriteString("\n")
	}

	if len(data.Unassigned) > 0 {
		sb.WriteString(fmt.Sprintf("## 📂 Без папки / Не распределённые (%d)\n\n", len(data.Unassigned)))
		for _, ch := range data.Unassigned {
			totalChannels++
			link := ch.Link
			if link == "" {
				link = fmt.Sprintf("https://t.me/c/%d/1", ch.ID)
			}
			if ch.Username != "" {
				sb.WriteString(fmt.Sprintf("- [%s](%s) (`@%s`)\n", ch.Title, link, ch.Username))
			} else {
				sb.WriteString(fmt.Sprintf("- [%s](%s)\n", ch.Title, link))
			}
		}
		sb.WriteString("\n")
	}

	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"telegram_channels.md\"")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(sb.String()))
}

