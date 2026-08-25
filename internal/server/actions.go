package server

import (
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"time"

	"jobstack/internal/filter"
	"jobstack/internal/hhauto"
	"jobstack/internal/ingest"
	"jobstack/internal/pipeline"
	"jobstack/internal/rank"
)

func (s *Server) handleHHRaise(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	automator := hhauto.New(s.st)

	res, err := automator.Raise(ctx)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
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

func (s *Server) handleHHRefresh(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	automator := hhauto.New(s.st)

	res, err := automator.Refresh(ctx, 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка прокачки активности: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}
	if res == nil {
		fmt.Fprint(w, `<div class="status-banner error-banner">Куки HeadHunter не настроены. Заполните поле hh_cookies в настройках.</div>`)
		return
	}

	fmt.Fprintf(w, `<div class="status-banner success-banner">Результат прокачки активности: %s</div>`, template.HTMLEscapeString(res.Message))
}

func (s *Server) handleFetchTelegram(w http.ResponseWriter, r *http.Request) {
	go func() {
		fetchCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		ing := ingest.New(s.st, ingest.Config{ConfigDir: s.cfg.ConfigDir})
		if _, err := ing.FetchTelegram(fetchCtx, 50); err != nil {
			slog.Warn("telegram on-demand fetch error", "error", err)
		}
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Сбор постов из Telegram запущен в фоне!</div>`)
}

func (s *Server) handleFetchHeadhunter(w http.ResponseWriter, r *http.Request) {
	go func() {
		fetchCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()

		ing := ingest.New(s.st, ingest.Config{ConfigDir: s.cfg.ConfigDir})
		if _, err := ing.FetchHeadhunter(fetchCtx, 20); err != nil {
			slog.Warn("headhunter on-demand fetch error", "error", err)
		}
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
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()

		p := pipeline.New(s.st, pipeline.Config{})
		if _, err := p.Run(bgCtx); err != nil {
			slog.Error("background digest pipeline failed", "error", err)
		}
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Формирование и отправка дайджеста запущены в фоне!</div>`)
}
