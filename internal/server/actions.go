package server

import (
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/fetch"
	"jobstack/internal/fetch/web"
	"jobstack/internal/filter"
	"jobstack/internal/hh"
	"jobstack/internal/pipeline"
	"jobstack/internal/rank"
)

func (s *Server) handleHHRaise(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	automator := hh.New(s.st)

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
	automator := hh.New(s.st)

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

		ing := fetch.New(s.st, fetch.Config{ConfigDir: s.cfg.ConfigDir})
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

		ing := fetch.New(s.st, fetch.Config{ConfigDir: s.cfg.ConfigDir})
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
			_ = s.st.RecordTaskRun(context.Background(), "digest", now, status, fmt.Sprintf("отправлено %d вакансий", res.ScoredJobs), res.ScoredJobs)
		}
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Формирование и отправка дайджеста запущены в фоне!</div>`)
}

func (s *Server) handleFetchWeb(w http.ResponseWriter, r *http.Request) {
	go func() {
		fetchCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		ing := fetch.New(s.st, fetch.Config{ConfigDir: s.cfg.ConfigDir})
		count, err := ing.FetchCompanySites(fetchCtx)
		now := time.Now().UTC()
		if err != nil {
			slog.Warn("company sites on-demand fetch error", "error", err)
			_ = s.st.RecordTaskRun(context.Background(), "fetch_web", now, "error", err.Error(), 0)
		} else {
			status := "success"
			if count == 0 {
				status = "warning"
			}
			_ = s.st.RecordTaskRun(context.Background(), "fetch_web", now, status, fmt.Sprintf("+%d вакансий", count), count)
		}
	}()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<div class="status-banner success-banner">Сбор с сайтов компаний запущен в фоне!</div>`)
}

func (s *Server) handleCompanySiteToggle(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	siteID := strings.TrimSpace(r.FormValue("id"))
	if siteID == "" {
		http.Error(w, "site id required", http.StatusBadRequest)
		return
	}

	enabled := r.FormValue("enabled") == "1" || r.FormValue("enabled") == "true"
	if err := s.st.SetCompanySiteEnabled(r.Context(), siteID, enabled); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка обновления статуса сайта: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	statusStr := "отключен"
	if enabled {
		statusStr = "включен"
	}
	fmt.Fprintf(w, `<div class="status-banner success-banner">Сайт %s %s</div>`, template.HTMLEscapeString(siteID), statusStr)
}

func (s *Server) handleCompanySiteAdd(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	rawURL := strings.TrimSpace(r.FormValue("url"))
	name := strings.TrimSpace(r.FormValue("name"))

	if rawURL == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<div class="status-banner error-banner">Укажите URL карьерного сайта</div>`)
		return
	}

	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		rawURL = "https://" + rawURL
	}

	// Probe site endpoint
	probeCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	probe, err := web.DetectEndpoint(probeCtx, rawURL)
	cancel()

	parserType := "html"
	apiURL := ""
	if err == nil && probe != nil {
		parserType = probe.ParserType
		apiURL = probe.APIURL
	}

	siteID := strings.ToLower(name)
	siteID = strings.ReplaceAll(siteID, " ", "_")
	siteID = strings.ReplaceAll(siteID, ".", "_")
	if siteID == "" {
		siteID = fmt.Sprintf("site_%d", time.Now().Unix())
	}

	cs := db.CompanySite{
		ID:         siteID,
		Name:       name,
		URL:        rawURL,
		APIURL:     apiURL,
		ParserType: parserType,
		IsEnabled:  true,
	}
	if cs.Name == "" {
		cs.Name = rawURL
	}

	if err := s.st.SaveCompanySite(r.Context(), cs); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<div class="status-banner error-banner">Ошибка добавления сайта: %s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<div class="status-banner success-banner">Сайт "%s" добавлен (тип: %s)! Обновите страницу для просмотра.</div>`, template.HTMLEscapeString(cs.Name), template.HTMLEscapeString(parserType))
}


