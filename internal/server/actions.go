package server

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"jobstack/internal/digest"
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
		count, err := ing.FetchTelegram(fetchCtx, 50)
		now := time.Now().UTC()
		if err != nil {
			slog.Warn("telegram on-demand fetch error", "error", err)
			_ = s.st.RecordTaskRun(context.Background(), "fetch_telegram", now, "error", err.Error(), 0)
		} else {
			status := "success"
			if count == 0 {
				status = "warning"
			}
			_ = s.st.RecordTaskRun(context.Background(), "fetch_telegram", now, status, fmt.Sprintf("+%d постов", count), count)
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
		count, err := ing.FetchHeadhunter(fetchCtx, 20)
		now := time.Now().UTC()
		if err != nil {
			slog.Warn("headhunter on-demand fetch error", "error", err)
			_ = s.st.RecordTaskRun(context.Background(), "fetch_headhunter", now, "error", err.Error(), 0)
		} else {
			status := "success"
			if count == 0 {
				status = "warning"
			}
			_ = s.st.RecordTaskRun(context.Background(), "fetch_headhunter", now, status, fmt.Sprintf("+%d вакансий", count), count)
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
		proc, saved, err := filt.ProcessAllPending(normCtx, 100)
		now := time.Now().UTC()
		if err != nil {
			_ = s.st.RecordTaskRun(context.Background(), "filter", now, "error", err.Error(), 0)
		} else {
			status := "success"
			if saved == 0 {
				status = "warning"
			}
			_ = s.st.RecordTaskRun(context.Background(), "filter", now, status, fmt.Sprintf("сохранено %d из %d", saved, proc), saved)
		}
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Фильтрация и нормализация объявлений запущены в фоне!</div>`)
}

func (s *Server) handleRank(w http.ResponseWriter, r *http.Request) {
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()

		cls := rank.New(s.st)
		proc, scored, err := cls.BackfillUnrankedJobs(bgCtx, 50)
		now := time.Now().UTC()
		if err != nil {
			slog.Error("ranking backfill failed", "error", err)
			_ = s.st.RecordTaskRun(context.Background(), "rank", now, "error", err.Error(), 0)
		} else {
			slog.Info("ranking backfill completed", "processed", proc, "scored", scored)
			status := "success"
			if scored == 0 {
				status = "warning"
			}
			_ = s.st.RecordTaskRun(context.Background(), "rank", now, status, fmt.Sprintf("оценено %d из %d", scored, proc), scored)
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
		res, err := p.Run(bgCtx)
		now := time.Now().UTC()
		if err != nil {
			slog.Error("background digest pipeline failed", "error", err)
			_ = s.st.RecordTaskRun(context.Background(), "digest", now, "error", err.Error(), 0)
		} else {
			status := "success"
			if !res.Delivered || res.ScoredJobs == 0 {
				status = "warning"
			}
			_ = s.st.RecordTaskRun(context.Background(), "digest", now, status, fmt.Sprintf("оценено %d вакансий", res.ScoredJobs), res.ScoredJobs)
		}
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Формирование и отправка дайджеста запущены в фоне!</div>`)
}

func (s *Server) handleLastDigest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d, err := s.st.GetLastDigest(ctx)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get last digest: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if d == nil {
		fmt.Fprint(w, digest.FormatHTMLDocument("Jobstack Digest", "<p>Дайджесты пока не сформированы.</p>"))
		return
	}
	title := fmt.Sprintf("Jobstack Digest (%s)", d.CreatedAt.Format("2006-01-02 15:04"))
	fmt.Fprint(w, digest.FormatHTMLDocument(title, d.DigestText))
}

func (s *Server) handleCustomDigest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	var customPrompt string
	days := 7

	var reqObj struct {
		Prompt string `json:"prompt"`
		Days   int    `json:"days"`
	}
	if err := json.Unmarshal(bodyBytes, &reqObj); err == nil && reqObj.Prompt != "" {
		customPrompt = strings.TrimSpace(reqObj.Prompt)
		if reqObj.Days > 0 {
			days = reqObj.Days
		}
	} else {
		customPrompt = strings.TrimSpace(string(bodyBytes))
	}

	if customPrompt == "" {
		http.Error(w, "custom prompt cannot be empty", http.StatusBadRequest)
		return
	}

	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	candidateJobs, err := s.st.GetJobsSince(ctx, &since, 500)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to fetch candidate jobs: %v", err), http.StatusInternalServerError)
		return
	}

	if len(candidateJobs) == 0 {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, digest.FormatHTMLDocument("Jobstack Custom Digest", "<p>За указанный период нет сохранённых вакансий в базе данных.</p>"))
		return
	}

	cls := rank.New(s.st)
	scoredJobs, err := cls.RankJobsWithPrompt(ctx, candidateJobs, customPrompt, false)
	if err != nil {
		http.Error(w, fmt.Sprintf("custom ranking failed: %v", err), http.StatusInternalServerError)
		return
	}

	rawDigestHTML := digest.FormatFull(scoredJobs)
	title := fmt.Sprintf("Jobstack Custom Digest (%s)", time.Now().Format("2006-01-02 15:04"))
	htmlDoc := digest.FormatHTMLDocument(title, rawDigestHTML)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, htmlDoc)
}
