package server

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"

	"jobstack/internal/cron"
)

func (s *Server) handleHHRaise(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if s.disp == nil {
		fmt.Fprint(w, `<div class="status-banner error-banner">Диспетчер задач не инициализирован</div>`)
		return
	}
	res, err := s.disp.RunHHRaise(r.Context())
	if err != nil {
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка поднятия резюме: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}
	if res == nil {
		fmt.Fprint(w, `<div class="status-banner error-banner">Куки HeadHunter не настроены. Заполните поле hh_cookies в настройках.</div>`)
		return
	}
	fmt.Fprintf(w, `<div class="status-banner success-banner">Результат поднятия резюме: %s</div>`, template.HTMLEscapeString(res.Message))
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
			return
		}
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка запуска: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}
	fmt.Fprintf(w, `<div class="status-banner success-banner">%s</div>`, template.HTMLEscapeString(successMsg))
}
