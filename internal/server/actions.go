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

func (s *Server) handleFetchTelegram(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, cron.TaskFetchTelegram, "Сбор постов из Telegram запущен в фоне!", "Сбор постов из Telegram уже выполняется!")
}

func (s *Server) handleFetchHeadhunter(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, cron.TaskFetchHeadHunter, "Сбор вакансий с HeadHunter запущен в фоне!", "Сбор вакансий с HeadHunter уже выполняется!")
}

func (s *Server) handleFilter(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, cron.TaskFilter, "Фильтрация и нормализация объявлений запущены в фоне!", "Фильтрация объявлений уже выполняется!")
}

func (s *Server) handleRank(w http.ResponseWriter, r *http.Request) {
	s.triggerTask(w, cron.TaskRank, "Ранжирование вакансий запущено в фоне!", "Ранжирование вакансий уже выполняется!")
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
			fmt.Fprintf(w, `<span id="badge-%s" hx-swap-oob="outerHTML" class="status-badge checking" hx-get="/api/tasks/%s/badge" hx-trigger="every 1s" hx-swap="outerHTML"><span class="spinner"></span> выполняется...</span>`, taskName, taskName)
			return
		}
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка запуска: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}
	fmt.Fprintf(w, `<div class="status-banner success-banner">%s</div>`, template.HTMLEscapeString(successMsg))
	fmt.Fprintf(w, `<span id="badge-%s" hx-swap-oob="outerHTML" class="status-badge checking" hx-get="/api/tasks/%s/badge" hx-trigger="every 1s" hx-swap="outerHTML"><span class="spinner"></span> выполняется...</span>`, taskName, taskName)
}

func (s *Server) handleTaskBadge(w http.ResponseWriter, r *http.Request) {
	taskName := r.PathValue("task")
	switch taskName {
	case cron.TaskFetchTelegram, cron.TaskFetchHeadHunter, cron.TaskFilter, cron.TaskRank, cron.TaskDigest, cron.TaskHHRaise:
	default:
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	item := s.getTaskStatus(r.Context(), taskName, time.Now().In(AppLocation))
	if item.IsRunning {
		fmt.Fprintf(w, `<span id="badge-%s" class="status-badge checking" hx-get="/api/tasks/%s/badge" hx-trigger="every 1s" hx-swap="outerHTML"><span class="spinner"></span> выполняется...</span>`, taskName, taskName)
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
