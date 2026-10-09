package clean

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jheronimus/llmd"

	"jobstack/internal/db"
	"jobstack/internal/fetch/hh"
	"jobstack/internal/llm"
)

// Engine orchestrates the deterministic filtering and LLM extraction stage.
type Engine struct {
	st *db.Store
}

// New creates a new Clean Engine instance.
func New(st *db.Store) *Engine {
	return &Engine{st: st}
}

// ProcessAllPending continuously processes batches of pending ads until the queue is drained or context is cancelled.
func (e *Engine) ProcessAllPending(ctx context.Context, batchSize int) (int, int, error) {
	if batchSize <= 0 {
		batchSize = 50
	}
	totalProcessed := 0
	totalJobs := 0

	for {
		select {
		case <-ctx.Done():
			return totalProcessed, totalJobs, ctx.Err()
		default:
		}

		processed, jobs, err := e.ProcessPendingAds(ctx, batchSize)
		if err != nil {
			return totalProcessed, totalJobs, err
		}
		if processed == 0 {
			break
		}
		totalProcessed += processed
		totalJobs += jobs
	}
	return totalProcessed, totalJobs, nil
}

// ProcessPendingAds retrieves unnormalized raw ads, filters spam, extracts valid jobs via LLM, and persists them into the jobs table.
func (e *Engine) ProcessPendingAds(ctx context.Context, batchSize int) (int, int, error) {
	if batchSize <= 0 {
		batchSize = 20
	}

	pendingAds, err := e.st.GetPendingRawAds(ctx, batchSize)
	if err != nil {
		return 0, 0, fmt.Errorf("get pending ads: %w", err)
	}

	if len(pendingAds) == 0 {
		return 0, 0, nil
	}

	slog.Info("processing pending raw ads batch", "batch_size", len(pendingAds))

	client := llm.NewClient(ctx, e.st)
	defer func() { _ = client.Close() }()

	var (
		toDropIDs      []string
		totalSavedJobs = 0
	)

	for _, ad := range pendingAds {
		rawText := extractRawText(ad)

		// 1. Direct HeadHunter raw ad from search parser (already structured)
		if ad.Source == "headhunter" {
			var posting hh.JobPosting
			if err := json.Unmarshal([]byte(ad.Payload), &posting); err == nil && posting.Title != "" {
				job := hh.JobPostingToJob(&posting)
				if len(job.Body) > 500 {
					if bullets := hh.ExtractBulletPoints(job.Body); bullets != "" {
						job.Body = bullets
					}
				}
				if err := e.st.SaveJob(ctx, job); err == nil {
					totalSavedJobs++
				}
				toDropIDs = append(toDropIDs, ad.ID)
				_ = e.st.MarkAdsProcessed(ctx, []string{ad.ID})
				continue
			}
		}

		// 2. Deterministic filter check
		if drop, reason := ShouldDrop(rawText); drop {
			slog.Debug("deterministic filter dropped ad", "id", ad.ID, "reason", reason)
			toDropIDs = append(toDropIDs, ad.ID)
			_ = e.st.MarkAdsProcessed(ctx, []string{ad.ID})
			continue
		}

		// 4. System 1 (Laya NLI): Fast zero-shot triage (<15ms)
		decideText := rawText
		if runes := []rune(decideText); len(runes) > 2500 {
			decideText = string(runes[:2500])
		}
		decideCtx, cancelDecide := context.WithTimeout(ctx, 20*time.Second)
		decideAnswers, err := client.Decide(decideCtx, decideText, map[string]llmd.DecideQuestion{
			"is_job": {
				Type:         "noul",
				Instructions: "Является ли этот текст вакансией о найме или работе?",
			},
		})
		cancelDecide()

		if err == nil {
			if ans, ok := decideAnswers["is_job"]; ok {
				if isJob, ok := ans.Answer.(bool); ok && !isJob {
					slog.Debug("system 1 rejected ad as non-job", "id", ad.ID, "confidence", ans.Confidence)
					toDropIDs = append(toDropIDs, ad.ID)
					_ = e.st.MarkAdsProcessed(ctx, []string{ad.ID})
					continue
				}
			}
		}

		// 5. System 2 (Qwen3.5 0.8B): Schema Normalization (title, company, work_mode, bulleted summary)
		promptText := rawText
		if runes := []rune(promptText); len(runes) > 2500 {
			promptText = string(runes[:2500])
		}
		genCtx, cancelGen := context.WithTimeout(ctx, 90*time.Second)
		prompt := fmt.Sprintf("Extract job fields from this vacancy:\n\n%s", promptText)
		systemPrompt := "You are an expert job information extractor.\n" +
			"Extract title, company, work_mode (remote/hybrid/office), and short clean bulleted summary of key responsibilities and requirements.\n" +
			"Output strictly JSON: {\"title\": string, \"company\": string, \"work_mode\": string, \"summary\": string}"
		jsonSchema := `{"type":"object","properties":{"title":{"type":"string"},"company":{"type":"string"},"work_mode":{"type":"string"},"summary":{"type":"string"}},"required":["title","company"]}`

		resp, err := client.Generate(genCtx, llmd.Request{
			System:      systemPrompt,
			Prompt:      prompt,
			JSONSchema:  jsonSchema,
			Temperature: 0.1,
		})
		cancelGen()

		if err != nil {
			slog.Warn("system 2 generation failed for ad", "id", ad.ID, "error", err)
			toDropIDs = append(toDropIDs, ad.ID)
			_ = e.st.MarkAdsProcessed(ctx, []string{ad.ID})
			continue
		}

		extracted, err := parseExtractedJSON(resp.Text)
		if err != nil || extracted.Title == "" {
			slog.Warn("unmarshal normalized job failed", "id", ad.ID, "error", err, "raw", resp.Text)
			toDropIDs = append(toDropIDs, ad.ID)
			_ = e.st.MarkAdsProcessed(ctx, []string{ad.ID})
			continue
		}

		salaryStr := ExtractSalaryHeuristic(rawText)
		workMode := extracted.WorkMode
		if workMode == "" || workMode == "unclear" {
			workMode = ExtractWorkModeHeuristic(rawText)
		}
		body := strings.TrimSpace(extracted.Summary)
		if body == "" {
			body = ExtractFallbackBody(rawText)
		}

		job := db.Job{
			AdsID:    ad.ID,
			Title:    strings.TrimSpace(extracted.Title),
			Employer: strings.TrimSpace(extracted.Company),
			WorkMode: strings.TrimSpace(workMode),
			Salary:   strings.TrimSpace(salaryStr),
			Body:     body,
		}

		if err := e.st.SaveJob(ctx, job); err == nil {
			totalSavedJobs++
		}
		toDropIDs = append(toDropIDs, ad.ID)
		_ = e.st.MarkAdsProcessed(ctx, []string{ad.ID})
	}

	// Clean duplicates across channels
	if totalSavedJobs > 0 {
		_, _ = e.st.DeduplicateJobs(ctx, 14)
	}

	return len(toDropIDs), totalSavedJobs, nil
}

func extractRawText(ad db.RawAd) string {
	var payloadMap map[string]any
	if err := json.Unmarshal([]byte(ad.Payload), &payloadMap); err == nil {
		if text, ok := payloadMap["text"].(string); ok && text != "" {
			return text
		}
		if desc, ok := payloadMap["description"].(string); ok && desc != "" {
			return desc
		}
	}
	return ad.Payload
}

// ExtractFallbackBody extracts a 2-3 sentence excerpt when no structured responsibilities are provided.
func ExtractFallbackBody(text string) string {
	lines := strings.Split(text, "\n")
	var kept []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) > 20 && !strings.HasPrefix(trimmed, "http") {
			kept = append(kept, trimmed)
			if len(kept) >= 3 {
				break
			}
		}
	}
	return strings.Join(kept, "\n")
}

type extractedJobFields struct {
	Title    string `json:"title"`
	Company  string `json:"company"`
	WorkMode string `json:"work_mode"`
	Summary  string `json:"summary"`
}

func parseExtractedJSON(raw string) (extractedJobFields, error) {
	var res extractedJobFields
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &res); err != nil {
		return extractedJobFields{}, err
	}
	return res, nil
}
