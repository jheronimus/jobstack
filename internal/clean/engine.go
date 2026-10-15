package clean

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/hh"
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

	var (
		toDropIDs      []string
		totalSavedJobs = 0
	)

	for _, ad := range pendingAds {
		rawText := extractRawText(ad)

		// 1. Direct HeadHunter raw ad from search parser (already structured)
		if ad.Source == "headhunter" {
			var hJob hh.Job
			if err := json.Unmarshal([]byte(ad.Payload), &hJob); err == nil && hJob.Title != "" {
				salStr := ""
				if hJob.SalaryMin > 0 && hJob.SalaryMax > 0 {
					salStr = fmt.Sprintf("%d – %d %s", hJob.SalaryMin, hJob.SalaryMax, hJob.SalaryCurrency)
				} else if hJob.SalaryMin > 0 {
					salStr = fmt.Sprintf("от %d %s", hJob.SalaryMin, hJob.SalaryCurrency)
				} else if hJob.SalaryMax > 0 {
					salStr = fmt.Sprintf("до %d %s", hJob.SalaryMax, hJob.SalaryCurrency)
				}

				dbJob := db.Job{
					AdsID:    ad.ID,
					Title:    hJob.Title,
					Employer: hJob.Employer,
					Location: hJob.Location,
					WorkMode: "",
					Salary:   salStr,
					Body:     hJob.Description,
					HHID:     hJob.ID,
					Source:   "headhunter",
				}
				if err := e.st.SaveJob(ctx, dbJob); err == nil {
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

		// 3. System 1 (Decision Model Triage) with escalation
		isJob, err := isJobAd(ctx, e.st, rawText)
		if err != nil {
			slog.Warn("triage check failed for ad", "id", ad.ID, "error", err)
			toDropIDs = append(toDropIDs, ad.ID)
			_ = e.st.MarkAdsProcessed(ctx, []string{ad.ID})
			continue
		}
		if !isJob {
			slog.Debug("system 1 rejected ad as non-job", "id", ad.ID)
			toDropIDs = append(toDropIDs, ad.ID)
			_ = e.st.MarkAdsProcessed(ctx, []string{ad.ID})
			continue
		}

		// 4. System 2 (Schema Normalization): title, company, work_mode, bulleted summary
		genCtx, cancelGen := context.WithTimeout(ctx, 90*time.Second)
		prompt := fmt.Sprintf("Extract job fields from this vacancy:\n\n%s", rawText)
		systemPrompt := "You are an expert job information extractor.\n" +
			"Extract title, company, work_mode (remote/hybrid/office), and short clean bulleted summary of key responsibilities and requirements.\n" +
			"Output strictly JSON: {\"title\": string, \"company\": string, \"work_mode\": string, \"summary\": string}"
		jsonSchema := `{"type":"object","properties":{"title":{"type":"string"},"company":{"type":"string"},"work_mode":{"type":"string"},"summary":{"type":"string"}},"required":["title","company"]}`

		resp, err := llm.Prompt(genCtx, e.st, llm.Request{
			Type:        llm.TypeJSON,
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
	clean := strings.TrimSpace(raw)
	if strings.HasPrefix(clean, "```") {
		clean = strings.TrimPrefix(clean, "```json")
		clean = strings.TrimPrefix(clean, "```")
		clean = strings.TrimSuffix(clean, "```")
		clean = strings.TrimSpace(clean)
	}
	var res extractedJobFields
	if err := json.Unmarshal([]byte(clean), &res); err != nil {
		return extractedJobFields{}, err
	}
	return res, nil
}

// isJobAd executes a 2-step triage check:
// 1. System 1 (decision model) evaluates probability of being a job vacancy.
//    - If probability < 0.30: drop.
//    - If probability >= 0.70: keep.
// 2. Ambiguous probability (0.30 <= p < 0.70): escalate to System 2 verification.
func isJobAd(ctx context.Context, st *db.Store, rawText string) (bool, error) {
	decideCtx, cancelDecide := context.WithTimeout(ctx, 35*time.Second)
	defer cancelDecide()

	resp, err := llm.Prompt(decideCtx, st, llm.Request{
		Type:   llm.TypeDecision,
		Prompt: rawText,
		System: "Является ли этот текст вакансией о найме или работе?",
	})
	if err != nil {
		return false, fmt.Errorf("system 1 triage: %w", err)
	}

	if resp.Probability < 0.30 {
		return false, nil
	}
	if resp.Probability >= 0.70 {
		return true, nil
	}

	// Escalate ambiguous ad to System 2
	escCtx, cancelEsc := context.WithTimeout(ctx, 30*time.Second)
	defer cancelEsc()

	escResp, err := llm.Prompt(escCtx, st, llm.Request{
		Type:        llm.TypeJSON,
		System:      "You are a strict vacancy validator. Return JSON indicating if this text is a job vacancy or hiring offer: {\"is_job\": boolean}",
		Prompt:      fmt.Sprintf("Is this a job vacancy or hiring ad?\n\n%s", rawText),
		JSONSchema:  `{"type":"object","properties":{"is_job":{"type":"boolean"}},"required":["is_job"]}`,
		Temperature: 0.1,
	})
	if err != nil {
		return false, fmt.Errorf("system 2 escalation: %w", err)
	}

	var check struct {
		IsJob bool `json:"is_job"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(escResp.Text)), &check); err != nil {
		return false, fmt.Errorf("parse escalation response: %w", err)
	}
	return check.IsJob, nil
}

