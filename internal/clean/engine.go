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
	"jobstack/internal/scraper"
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

		// 3. Decompose ad: check if multi-vacancy digest or single item
		var items []RawItem
		if IsMultiVacancyDigest(rawText) {
			items = e.splitDigest(ctx, rawText)
		}
		if len(items) == 0 {
			items = []RawItem{{
				SubIndex: 0,
				Text:     rawText,
				URL:      FirstExternalURL(rawText),
			}}
		}

		for _, item := range items {
			// 4. Unified URL resolution (enrichment via scraper)
			e.enrichItem(ctx, &item)

			// 5. System 1 Triage for standalone items
			if len(items) == 1 {
				isJob, err := isJobAd(ctx, e.st, item.Text)
				if err != nil {
					slog.Warn("triage check failed for ad", "id", ad.ID, "error", err)
					break
				}
				if !isJob {
					slog.Debug("system 1 rejected ad as non-job", "id", ad.ID)
					break
				}
			}

			// 6. System 2 Schema Normalization
			extracted, err := e.normalizeJob(ctx, item.Text)
			if err != nil || extracted.Title == "" {
				slog.Warn("normalization failed for item", "id", ad.ID, "sub_index", item.SubIndex, "error", err)
				continue
			}

			salaryStr := ExtractSalaryHeuristic(item.Text)
			workMode := extracted.WorkMode
			if workMode == "" || workMode == "unclear" {
				workMode = ExtractWorkModeHeuristic(item.Text)
			}
			body := strings.TrimSpace(extracted.Summary)
			if body == "" {
				body = ExtractFallbackBody(item.Text)
			}

			targetAdsID := ad.ID
			if item.SubIndex > 0 {
				targetAdsID = fmt.Sprintf("%s#%d", ad.ID, item.SubIndex)
				now := time.Now().UTC()
				subAd := db.RawAd{
					ID:          targetAdsID,
					Fingerprint: fmt.Sprintf("%s#%d", ad.Fingerprint, item.SubIndex),
					Source:      ad.Source,
					TGID:        ad.TGID,
					Category:    ad.Category,
					Payload:     ad.Payload,
					PublishedAt: ad.PublishedAt,
					ProcessedAt: &now,
				}
				_, _ = e.st.SaveRawAds(ctx, []db.RawAd{subAd})
			}

			job := db.Job{
				AdsID:     targetAdsID,
				Title:     strings.TrimSpace(extracted.Title),
				Employer:  strings.TrimSpace(extracted.Company),
				WorkMode:  strings.TrimSpace(workMode),
				Salary:    strings.TrimSpace(salaryStr),
				Body:      body,
				ExtraURLs: item.URL,
			}

			if err := e.st.SaveJob(ctx, job); err == nil {
				totalSavedJobs++
			}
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

	prompt := rawText
	if runes := []rune(prompt); len(runes) > 800 {
		prompt = string(runes[:800])
	}

	resp, err := llm.Prompt(decideCtx, st, llm.Request{
		Type:   llm.TypeDecision,
		Prompt: prompt,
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
		System:      "Ты строгий валидатор вакансий. Определи, является ли этот текст вакансией о найме или работе. Ответ строго в формате JSON: {\"is_job\": boolean}",
		Prompt:      fmt.Sprintf("Является ли этот текст вакансией или предложением о работе?\n\n%s", rawText),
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

func (e *Engine) normalizeJob(ctx context.Context, text string) (extractedJobFields, error) {
	genCtx, cancelGen := context.WithTimeout(ctx, 150*time.Second)
	defer cancelGen()

	prompt := fmt.Sprintf("Извлеки данные о вакансии из этого текста:\n\n%s", text)
	systemPrompt := "Ты эксперт по анализу вакансий.\n" +
		"Извлеки название роли (title), компанию (company), формат работы work_mode (remote/hybrid/office) и краткий маркированный список обязанностей и требований (summary).\n" +
		"Все текстовые поля пиши на русском языке.\n" +
		"Ответ строго в формате JSON: {\"title\": string, \"company\": string, \"work_mode\": string, \"summary\": string}"
	jsonSchema := `{"type":"object","properties":{"title":{"type":"string"},"company":{"type":"string"},"work_mode":{"type":"string"},"summary":{"type":"string"}},"required":["title","company"]}`

	resp, err := llm.Prompt(genCtx, e.st, llm.Request{
		Type:        llm.TypeJSON,
		System:      systemPrompt,
		Prompt:      prompt,
		JSONSchema:  jsonSchema,
		Temperature: 0.1,
	})
	if err != nil {
		return extractedJobFields{}, err
	}

	return parseExtractedJSON(resp.Text)
}

func (e *Engine) enrichItem(ctx context.Context, item *RawItem) {
	if item.URL == "" {
		return
	}
	trimmed := strings.TrimSpace(item.Text)
	if len([]rune(trimmed)) >= 350 {
		return
	}

	fetchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	pageText, err := scraper.GetText(fetchCtx, item.URL)
	if err == nil && len([]rune(pageText)) >= 50 {
		item.Text = trimmed + "\n\n" + pageText
		slog.Info("enriched short item with webpage content", "url", item.URL, "page_chars", len(pageText))
	}
}

type digestSplitResult struct {
	Vacancies []struct {
		Title string `json:"title"`
		Text  string `json:"text"`
		URL   string `json:"url"`
	} `json:"vacancies"`
}

func (e *Engine) splitDigest(ctx context.Context, rawText string) []RawItem {
	splitCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()

	systemPrompt := "Ты эксперт по анализу вакансий. Твоя задача — разделить дайджест или подборку вакансий на отдельные вакансии.\n" +
		"Для каждой вакансии верни название (title), краткий текст описания (text) и соответствующую ссылку на вакансию (url), если она указана.\n" +
		"Ответ строго в формате JSON: {\"vacancies\": [{\"title\": string, \"text\": string, \"url\": string}]}"
	jsonSchema := `{"type":"object","properties":{"vacancies":{"type":"array","items":{"type":"object","properties":{"title":{"type":"string"},"text":{"type":"string"},"url":{"type":"string"}},"required":["title","text"]}}},"required":["vacancies"]}`

	resp, err := llm.Prompt(splitCtx, e.st, llm.Request{
		Type:        llm.TypeJSON,
		System:      systemPrompt,
		Prompt:      fmt.Sprintf("Раздели этот дайджест на отдельные вакансии:\n\n%s", rawText),
		JSONSchema:  jsonSchema,
		Temperature: 0.1,
	})
	if err != nil {
		slog.Warn("split digest llm prompt failed", "error", err)
		return nil
	}

	cleanResp := strings.TrimSpace(resp.Text)
	if strings.HasPrefix(cleanResp, "```") {
		cleanResp = strings.TrimPrefix(cleanResp, "```json")
		cleanResp = strings.TrimPrefix(cleanResp, "```")
		cleanResp = strings.TrimSuffix(cleanResp, "```")
		cleanResp = strings.TrimSpace(cleanResp)
	}

	var parsed digestSplitResult
	if err := json.Unmarshal([]byte(cleanResp), &parsed); err != nil {
		slog.Warn("failed to parse split digest json", "error", err, "raw", resp.Text)
		return nil
	}

	if len(parsed.Vacancies) <= 1 {
		return nil
	}

	extURLs := FindExternalURLs(rawText)
	var items []RawItem
	for i, v := range parsed.Vacancies {
		text := strings.TrimSpace(v.Text)
		if text == "" {
			text = strings.TrimSpace(v.Title)
		}
		if text == "" {
			continue
		}
		targetURL := strings.TrimSpace(v.URL)
		if targetURL == "" {
			targetURL = FirstExternalURL(text)
		}
		if targetURL == "" && i < len(extURLs) {
			targetURL = extURLs[i]
		}
		items = append(items, RawItem{
			SubIndex: i + 1,
			Title:    strings.TrimSpace(v.Title),
			Text:     text,
			URL:      targetURL,
		})
	}
	return items
}


