package normalizer

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"jobstack/internal/store"
)

// Normalizer orchestrates the deterministic filtering and LLM normalization stage.
type Normalizer struct {
	st *store.Store
}

// New creates a new Normalizer instance.
func New(st *store.Store) *Normalizer {
	return &Normalizer{st: st}
}

// ProcessPendingAds retrieves unnormalized raw ads, filters spam, normalizes valid jobs via LLM, and persists them into the jobs table.
func (n *Normalizer) ProcessPendingAds(ctx context.Context, batchSize int) (int, int, error) {
	if batchSize <= 0 {
		batchSize = 20
	}

	pendingAds, err := n.st.GetPendingRawAds(ctx, batchSize)
	if err != nil {
		return 0, 0, fmt.Errorf("get pending ads: %w", err)
	}

	if len(pendingAds) == 0 {
		return 0, 0, nil
	}

	slog.Info("processing pending raw ads batch", "batch_size", len(pendingAds))

	var (
		toDropIDs []string
		validAds  []store.RawAd
		fpToAdID  = make(map[string]string)
	)

	for _, ad := range pendingAds {
		fpToAdID[ad.Fingerprint] = ad.ID

		rawText := extractRawText(ad)
		if drop, reason := ShouldDrop(rawText); drop {
			slog.Debug("deterministic filter dropped ad", "id", ad.ID, "reason", reason)
			toDropIDs = append(toDropIDs, ad.ID)
		} else {
			validAds = append(validAds, ad)
		}
	}

	// Immediately mark dropped ads as processed
	if len(toDropIDs) > 0 {
		if err := n.st.MarkAdsProcessed(ctx, toDropIDs); err != nil {
			slog.Warn("failed to mark dropped ads processed", "error", err)
		}
	}

	if len(validAds) == 0 {
		return len(toDropIDs), 0, nil
	}

	// Prepare payload for LLM Normalization Prompt
	type promptInputItem struct {
		SourceFingerprint string `json:"source_fingerprint"`
		Category          string `json:"category"`
		Text              string `json:"text"`
	}

	var inputItems []promptInputItem
	for _, ad := range validAds {
		inputItems = append(inputItems, promptInputItem{
			SourceFingerprint: ad.Fingerprint,
			Category:          ad.Category,
			Text:              extractRawText(ad),
		})
	}

	userPromptBytes, err := json.Marshal(inputItems)
	if err != nil {
		return len(toDropIDs), 0, fmt.Errorf("marshal user prompt: %w", err)
	}

	systemPrompt, _ := n.st.GetSetting(ctx, "normalization_prompt")
	if systemPrompt == "" {
		systemPrompt = defaultNormalizationPrompt
	}

	providers, err := n.st.GetActiveProviders(ctx)
	if err != nil || len(providers) == 0 {
		return len(toDropIDs), 0, fmt.Errorf("no active AI providers configured: %w", err)
	}

	llmResp, err := CallLLMWithFailover(ctx, providers, systemPrompt, string(userPromptBytes))
	if err != nil {
		return len(toDropIDs), 0, fmt.Errorf("normalization LLM call failed: %w", err)
	}

	var jobsToSave []store.Job
	for _, item := range llmResp.Items {
		adID, ok := fpToAdID[item.SourceFingerprint]
		if !ok && len(validAds) == 1 {
			adID = validAds[0].ID
		}
		if adID == "" {
			continue
		}

		employer := item.Employer
		if employer == "" {
			employer = item.Company
		}

		salaryStr := FormatSalaryString(item.Salary.FromAmount, item.Salary.ToAmount, item.Salary.Currency)
		if salaryStr == "" {
			salaryStr = ExtractSalaryHeuristic(item.Responsibilities)
		}

		workMode := item.WorkMode
		if workMode == "" || workMode == "unclear" {
			workMode = ExtractWorkModeHeuristic(item.Responsibilities)
		}

		jobsToSave = append(jobsToSave, store.Job{
			AdsID:    adID,
			Title:    strings.TrimSpace(item.Title),
			Employer: strings.TrimSpace(employer),
			Location: strings.TrimSpace(item.Location),
			WorkMode: strings.TrimSpace(workMode),
			Salary:   strings.TrimSpace(salaryStr),
			Body:     strings.TrimSpace(item.Responsibilities),
		})
	}

	savedJobsCount, err := n.st.SaveJobs(ctx, jobsToSave)
	if err != nil {
		slog.Error("failed to save normalized jobs", "error", err)
	}

	// Mark all valid ads as processed
	var validIDs []string
	for _, ad := range validAds {
		validIDs = append(validIDs, ad.ID)
	}
	if err := n.st.MarkAdsProcessed(ctx, validIDs); err != nil {
		slog.Warn("failed to mark valid ads processed", "error", err)
	}

	totalProcessed := len(toDropIDs) + len(validAds)
	slog.Info("completed normalization batch", "total_processed", totalProcessed, "jobs_created", savedJobsCount)

	return totalProcessed, savedJobsCount, nil
}

func extractRawText(ad store.RawAd) string {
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

const defaultNormalizationPrompt = `Ты фильтруешь и нормализуешь сырые публикации о вакансиях.
Для каждой реальной вакансии извлеки:
- title: точное название должности
- company: компания работодателя
- responsibilities: список обязанностей и требований
- work_mode: remote, hybrid, office
- salary: from_amount, to_amount, currency

Верни JSON формата:
{
  "items": [
    {
      "source_fingerprint": "...",
      "title": "...",
      "company": "...",
      "responsibilities": "- Обязанность 1\n- Требование 1",
      "work_mode": "remote",
      "salary": {
        "from_amount": 200000,
        "to_amount": 300000,
        "currency": "RUR"
      }
    }
  ]
}
`
