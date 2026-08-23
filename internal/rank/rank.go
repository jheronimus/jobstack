package rank

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"jobstack/internal/db"
)

// Classifier evaluates normalized jobs against target user preferences and rubric.
type Classifier struct {
	st *db.Store
}

// New creates a new Classifier instance.
func New(st *db.Store) *Classifier {
	return &Classifier{st: st}
}

// RankJobs evaluates a slice of normalized vacancies, returning matching scored jobs.
func (c *Classifier) RankJobs(ctx context.Context, jobs []db.Job) ([]ScoredJob, error) {
	if len(jobs) == 0 {
		return nil, nil
	}

	providers, err := c.st.GetActiveProviders(ctx)
	if err != nil || len(providers) == 0 {
		return nil, fmt.Errorf("no active AI providers configured: %w", err)
	}

	criteria := c.loadUserCriteria(ctx)

	systemPrompt := criteria.SystemPrompt
	if systemPrompt == "" {
		systemPrompt, _ = c.st.GetSetting(ctx, "rank_prompt")
	}
	if systemPrompt == "" {
		systemPrompt, _ = c.st.GetSetting(ctx, "classification_prompt")
	}
	if systemPrompt == "" {
		systemPrompt = defaultRankPrompt
	}

	jobsMap := make(map[string]db.Job)
	for _, j := range jobs {
		jobsMap[j.AdsID] = j
	}

	// Chunk jobs into micro-batches of up to 5 for fast LLM throughput
	chunkSize := 5
	var allScored []ScoredJob

	type inputJobItem struct {
		Fingerprint      string `json:"fingerprint"`
		AdsID            string `json:"ads_id"`
		Title            string `json:"title"`
		Employer         string `json:"employer"`
		Company          string `json:"company"`
		Location         string `json:"location"`
		WorkMode         string `json:"work_mode"`
		Salary           string `json:"salary"`
		Responsibilities string `json:"responsibilities"`
		Body             string `json:"body"`
	}

	for i := 0; i < len(jobs); i += chunkSize {
		end := i + chunkSize
		if end > len(jobs) {
			end = len(jobs)
		}
		chunk := jobs[i:end]

		var inputJobs []inputJobItem
		for _, j := range chunk {
			inputJobs = append(inputJobs, inputJobItem{
				Fingerprint:      j.AdsID,
				AdsID:            j.AdsID,
				Title:            j.Title,
				Employer:         j.Employer,
				Company:          j.Employer,
				Location:         j.Location,
				WorkMode:         j.WorkMode,
				Salary:           j.Salary,
				Responsibilities: j.Body,
				Body:             j.Body,
			})
		}

		payloadMap := map[string]any{
			"user_criteria": criteria,
			"jobs":          inputJobs,
		}
		userPromptBytes, err := json.Marshal(payloadMap)
		if err != nil {
			slog.Error("failed to marshal rank prompt payload", "error", err)
			continue
		}

		if ctx.Err() != nil {
			slog.Warn("ranking cancelled or timed out, returning collected scored jobs", "scored_so_far", len(allScored), "error", ctx.Err())
			break
		}

		evalResp, err := CallRankLLMWithFailover(ctx, providers, systemPrompt, string(userPromptBytes))
		if err != nil {
			if ctx.Err() != nil {
				slog.Warn("ranking cancelled or timed out, returning collected scored jobs", "scored_so_far", len(allScored), "error", ctx.Err())
				break
			}
			slog.Error("rank LLM chunk failed", "error", err)
			continue
		}


		for _, item := range evalResp.AllItems() {
			tier := item.NormalizedTier()
			if tier == TierReject || item.Score < 40 {
				continue
			}

			id := item.ID()
			origJob, exists := jobsMap[id]
			if !exists && len(chunk) == 1 {
				origJob = chunk[0]
			}
			if origJob.AdsID == "" {
				continue
			}

			originURL := buildOriginURL(origJob.AdsID)

			allScored = append(allScored, ScoredJob{
				Job:       origJob,
				Score:     item.Score,
				Tier:      tier,
				FitReason: strings.TrimSpace(item.Rationale()),
				Concerns:  strings.TrimSpace(item.RiskSummary()),
				OriginURL: originURL,
			})
		}
	}

	// Sort by Score descending
	sort.Slice(allScored, func(i, j int) bool {
		return allScored[i].Score > allScored[j].Score
	})

	return allScored, nil
}

// ClassifyJobs is an alias for RankJobs.
func (c *Classifier) ClassifyJobs(ctx context.Context, jobs []db.Job) ([]ScoredJob, error) {
	return c.RankJobs(ctx, jobs)
}

func (c *Classifier) loadUserCriteria(ctx context.Context) UserCriteria {
	targetRoles, _ := c.st.GetSetting(ctx, "target_roles")
	targetDomains, _ := c.st.GetSetting(ctx, "target_domains")
	minSalary, _ := c.st.GetSetting(ctx, "min_salary")
	workMode, _ := c.st.GetSetting(ctx, "work_mode")
	scoringRubric, _ := c.st.GetSetting(ctx, "scoring_rubric")
	systemPrompt, _ := c.st.GetSetting(ctx, "system_prompt")

	return UserCriteria{
		TargetRoles:   targetRoles,
		TargetDomains: targetDomains,
		MinSalary:     minSalary,
		WorkMode:      workMode,
		ScoringRubric: scoringRubric,
		SystemPrompt:  systemPrompt,
	}
}

func buildOriginURL(adsID string) string {
	if strings.HasPrefix(adsID, "hh:") {
		vid := strings.TrimPrefix(adsID, "hh:")
		return fmt.Sprintf("https://hh.ru/vacancy/%s", vid)
	}
	if strings.HasPrefix(adsID, "tg:") {
		parts := strings.Split(strings.TrimPrefix(adsID, "tg:"), ":")
		if len(parts) == 2 {
			return fmt.Sprintf("https://t.me/c/%s/%s", parts[0], parts[1])
		}
	}
	return ""
}

const defaultRankPrompt = `Ты персональный ассистент по подбору вакансий.
Оцени каждую вакансию по соответствию критериям пользователя (target_roles, target_domains, min_salary, work_mode, scoring_rubric).

Присвой:
- score: оценка 1-100
- tier: "recommended" (сильный матч), "consider" (хороший матч с нюансами), "fallback" (на всякий случай), "reject" (не подходит)
- fit_reason: 1-2 предложения, почему вакансия подходит

Верни JSON формата:
{
  "items": [
    {
      "fingerprint": "...",
      "score": 85,
      "tier": "recommended",
      "fit_reason": "..."
    }
  ]
}
`
