package server

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"jobstack/internal/cron"
)

func (s *Server) handleHHRaise(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, cron.TaskHHRaise, "Поднятие резюме на HeadHunter запущено в фоне!", "Поднятие резюме на HeadHunter уже выполняется!")
}

func (s *Server) handleTelegram(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, cron.TaskTelegram, "Сбор и ранжирование из Telegram запущены в фоне!", "Обработка Telegram уже выполняется!")
}

func (s *Server) handleHeadHunter(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, cron.TaskHeadHunter, "Сбор и ранжирование с HeadHunter запущены в фоне!", "Обработка HeadHunter уже выполняется!")
}

func (s *Server) handleFetchTelegram(w http.ResponseWriter, r *http.Request) {
	s.handleTelegram(w, r)
}

func (s *Server) handleFetchHeadhunter(w http.ResponseWriter, r *http.Request) {
	s.handleHeadHunter(w, r)
}

func (s *Server) handleFilter(w http.ResponseWriter, r *http.Request) {
	s.handleTelegram(w, r)
}

func (s *Server) handleRank(w http.ResponseWriter, r *http.Request) {
	s.handleTelegram(w, r)
}

func (s *Server) handleTriggerDigest(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, cron.TaskDigest, "Формирование и отправка дайджеста запущены в фоне!", "Формирование дайджеста уже выполняется!")
}

func (s *Server) triggerTask(w http.ResponseWriter, taskName, successMsg, alreadyRunningMsg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if s.disp == nil {
		fmt.Fprint(w, `<div class="status-banner error-banner">Диспетчер задач не инициализирован</div>`)
		return
	}
	if err := s.disp.Trigger(taskName); err != nil {
		if errors.Is(err, cron.ErrTaskAlreadyRunning) {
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
	case cron.TaskTelegram, cron.TaskHeadHunter, cron.TaskDigest, cron.TaskHHRaise, cron.TaskFetchTelegram, cron.TaskFetchHeadHunter, cron.TaskFilter, cron.TaskRank:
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
