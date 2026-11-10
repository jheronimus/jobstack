package hh

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/llm"
	"jobstack/internal/model"
)

const defaultHHQueries = "product manager, маркетолог, руководитель проектов"

// Engine orchestrates the full HeadHunter vacancy lifecycle:
// search -> raw ads -> duplicate detection -> HTML cleaning -> LLM rank -> jobs.
type Engine struct {
	st *db.Store
}

// NewEngine creates a new HeadHunter processing engine.
func NewEngine(st *db.Store) *Engine {
	return &Engine{st: st}
}

// Run executes the search, normalization, deduplication, and ranking cycle for configured queries.
func (e *Engine) Run(ctx context.Context, limitPerQuery int) (int, error) {
	if limitPerQuery <= 0 {
		limitPerQuery = 20
	}

	queriesSetting, _ := e.st.GetSetting(ctx, "hh_queries")
	queryList := ParseQueries(queriesSetting)
	if len(queryList) == 0 {
		queryList = ParseQueries(defaultHHQueries)
	}

	client := New("")
	savedCount := 0

	for _, query := range queryList {
		if ctx.Err() != nil {
			return savedCount, ctx.Err()
		}

		vacancies, err := client.Search(ctx, query, limitPerQuery)
		if err != nil {
			slog.Warn("headhunter search query failed", "query", query, "error", err)
			continue
		}

		for _, v := range vacancies {
			if ctx.Err() != nil {
				return savedCount, ctx.Err()
			}

			n, err := e.processVacancy(ctx, v, query)
			if err != nil {
				slog.Warn("process headhunter vacancy failed", "id", v.ID, "error", err)
				continue
			}
			savedCount += n
		}
	}

	return savedCount, nil
}

func (e *Engine) processVacancy(ctx context.Context, v Job, query string) (int, error) {
	adID := "hh:" + v.ID

	// Pre-LLM check: if raw ad was already processed, skip immediately.
	existingAd, _ := e.st.GetRawAd(ctx, adID)
	if existingAd != nil && existingAd.ProcessedAt != nil {
		return 0, nil
	}
	if existingAd != nil && existingAd.ProcessedAt == nil {
		// Interrupted in a previous run: purge raw ad to restart clean
		_ = e.st.PurgeAd(ctx, adID)
	}

	payloadBytes, _ := json.Marshal(v)
	rawAd := model.RawAd{
		ID:          adID,
		Source:      "headhunter",
		HHID:        v.ID,
		Category:    query,
		Payload:     string(payloadBytes),
		PublishedAt: v.PublishedAt,
	}
	if _, err := e.st.SaveRawAds(ctx, []model.RawAd{rawAd}); err != nil {
		return 0, fmt.Errorf("save raw ad: %w", err)
	}

	// Check duplicate against recent jobs before calling LLM
	dup, _ := e.st.FindDuplicateJob(ctx, v.Title, v.Employer, 14)
	if dup != nil {
		_ = e.st.AttachDuplicateURL(ctx, dup.AdsID, v.URL)
		_ = e.st.MarkAdProcessed(ctx, adID)
		return 0, nil
	}

	salary := formatSalary(v.SalaryMin, v.SalaryMax, v.SalaryCurrency)
	body := CleanHTML(v.Description)

	// Extract work_mode and a clean 5-bullet summary using unified LLM extraction
	workMode := ""
	extracted, err := llm.ExtractJob(ctx, e.st, body, v.Title, v.Employer)
	if err == nil && extracted != nil {
		if strings.TrimSpace(extracted.Summary) != "" {
			body = extracted.Summary
		}
		workMode = extracted.WorkMode
	}

	job := model.Job{
		AdsID:    adID,
		Title:    v.Title,
		Employer: v.Employer,
		Location: v.Location,
		WorkMode: workMode,
		Salary:   salary,
		Body:     body,
		HHID:     v.ID,
		Source:   "headhunter",
	}

	ranking, err := llm.RankJob(ctx, e.st, job)
	if err != nil || ranking == nil || ranking.Score <= 0 {
		_ = e.st.MarkAdProcessed(ctx, adID)
		return 0, nil
	}

	job.Score = &ranking.Score
	job.FitReason = ranking.FitReason
	job.Concerns = ranking.Concerns
	job.RankedAt = &ranking.RankedAt

	if err := e.st.SaveRankedJob(ctx, job); err != nil {
		return 0, fmt.Errorf("save ranked job: %w", err)
	}

	_ = e.st.MarkAdProcessed(ctx, adID)
	return 1, nil
}

// ParseQueries parses a raw query configuration string, supporting either a JSON array
// (e.g. `["product manager", "маркетолог"]`) or comma-separated tokens.
func ParseQueries(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var jsonList []string
	if err := json.Unmarshal([]byte(raw), &jsonList); err == nil {
		var res []string
		for _, q := range jsonList {
			q = strings.TrimSpace(q)
			if q != "" {
				res = append(res, q)
			}
		}
		if len(res) > 0 {
			return res
		}
	}

	var res []string
	for _, q := range strings.Split(raw, ",") {
		q = strings.Trim(strings.TrimSpace(q), `"'[]`)
		if q != "" {
			res = append(res, q)
		}
	}
	return res
}

func formatSalary(min, max int, currency string) string {
	if min == 0 && max == 0 {
		return ""
	}
	curr := currency
	if curr == "" || curr == "RUR" {
		curr = "₽"
	}
	if min > 0 && max > 0 {
		return fmt.Sprintf("%d – %d %s", min, max, curr)
	}
	if min > 0 {
		return fmt.Sprintf("от %d %s", min, curr)
	}
	return fmt.Sprintf("до %d %s", max, curr)
}

// ReprocessBetween re-evaluates all raw HeadHunter ads published between since and until.
func (e *Engine) ReprocessBetween(ctx context.Context, since, until time.Time) (int, error) {
	ads, err := e.st.GetRawAdsBetween(ctx, since, until, "headhunter")
	if err != nil {
		return 0, fmt.Errorf("get raw ads between: %w", err)
	}
	if len(ads) == 0 {
		return 0, nil
	}

	if err := e.st.ResetRawAdsBetween(ctx, since, until, "headhunter"); err != nil {
		return 0, fmt.Errorf("reset ads between: %w", err)
	}

	saved := 0
	for idx, ad := range ads {
		if ctx.Err() != nil {
			break
		}
		var v Job
		if err := json.Unmarshal([]byte(ad.Payload), &v); err != nil {
			slog.Warn("unmarshal raw hh ad payload failed", "ad_id", ad.ID, "error", err)
			continue
		}
		slog.Info("reprocessing hh vacancy", "index", idx+1, "total", len(ads), "id", v.ID, "title", v.Title)
		n, err := e.processVacancy(ctx, v, ad.Category)
		if err != nil {
			slog.Warn("reprocess hh vacancy failed", "ad_id", ad.ID, "error", err)
			continue
		}
		saved += n
	}
	return saved, nil
}
