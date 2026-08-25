package rank

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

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

// RankJobs evaluates a slice of normalized vacancies, returning matching scored jobs and saving rankings to the database.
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
	effectivePrompt := strings.TrimSpace(systemPrompt) + "\n\n" + rankJSONSchema

	jobsMap := make(map[string]db.Job)
	for _, j := range jobs {
		jobsMap[j.AdsID] = j
	}

	// Chunk jobs into micro-batches of up to 5 for fast LLM throughput
	chunkSize := 5
	var chunks [][]db.Job
	for i := 0; i < len(jobs); i += chunkSize {
		end := i + chunkSize
		if end > len(jobs) {
			end = len(jobs)
		}
		chunks = append(chunks, jobs[i:end])
	}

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

	var (
		mu        sync.Mutex
		allScored []ScoredJob
	)

	// Bounded concurrency pool for chunk evaluation
	numWorkers := 4
	if len(chunks) < numWorkers {
		numWorkers = len(chunks)
	}

	chunkChan := make(chan []db.Job, len(chunks))
	for _, ch := range chunks {
		chunkChan <- ch
	}
	close(chunkChan)

	var wg sync.WaitGroup
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for chunk := range chunkChan {
				if ctx.Err() != nil {
					return
				}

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

				evalResp, err := CallRankLLMWithFailover(ctx, providers, effectivePrompt, string(userPromptBytes))
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					slog.Error("rank LLM chunk failed", "error", err)
					continue
				}

				var (
					chunkScored   []ScoredJob
					chunkRankings []db.JobRanking
					now           = time.Now().UTC()
				)

				for _, item := range evalResp.AllItems() {
					tier := item.NormalizedTier()
					id := item.ID()
					origJob, exists := jobsMap[id]
					if !exists && len(chunk) == 1 {
						origJob = chunk[0]
					}
					if origJob.AdsID == "" {
						continue
					}

					chunkRankings = append(chunkRankings, db.JobRanking{
						AdsID:     origJob.AdsID,
						Score:     item.Score,
						Tier:      string(tier),
						FitReason: strings.TrimSpace(item.Rationale()),
						RankedAt:  now,
					})

					if tier == TierReject || item.Score < 40 {
						continue
					}

					originURL := BuildOriginURL(origJob.AdsID)
					chunkScored = append(chunkScored, ScoredJob{
						Job:       origJob,
						Score:     item.Score,
						Tier:      tier,
						FitReason: strings.TrimSpace(item.Rationale()),
						Concerns:  strings.TrimSpace(item.RiskSummary()),
						OriginURL: originURL,
					})
				}

				if len(chunkRankings) > 0 {
					_ = c.st.SaveJobRankings(ctx, chunkRankings)
				}

				mu.Lock()
				allScored = append(allScored, chunkScored...)
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	// Sort by Score descending
	sort.Slice(allScored, func(i, j int) bool {
		return allScored[i].Score > allScored[j].Score
	})

	return allScored, nil
}

// BackfillUnrankedJobs ranks unranked jobs in batches until all are processed or ctx is done.
func (c *Classifier) BackfillUnrankedJobs(ctx context.Context, batchSize int) (int, int, error) {
	if batchSize <= 0 {
		batchSize = 100
	}
	totalProcessed := 0
	totalScored := 0

	for {
		if ctx.Err() != nil {
			return totalProcessed, totalScored, ctx.Err()
		}

		unranked, err := c.st.GetUnrankedJobs(ctx, batchSize)
		if err != nil {
			return totalProcessed, totalScored, fmt.Errorf("get unranked jobs: %w", err)
		}
		if len(unranked) == 0 {
			break
		}

		scored, err := c.RankJobs(ctx, unranked)
		if err != nil {
			return totalProcessed, totalScored, fmt.Errorf("rank unranked batch: %w", err)
		}

		totalProcessed += len(unranked)
		totalScored += len(scored)
		slog.Info("backfilled batch of unranked jobs", "batch_size", len(unranked), "matching_scored", len(scored), "total_processed", totalProcessed)
	}

	return totalProcessed, totalScored, nil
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

// BuildOriginURL constructs the external web URL to the source posting on HH.ru or Telegram.
func BuildOriginURL(adsID string) string {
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
- fit_reason: 1-2 предложения, почему вакансия подходит`

const rankJSONSchema = `Верни результат строго в виде JSON формата:
{
  "items": [
    {
      "fingerprint": "...",
      "score": 85,
      "tier": "recommended",
      "fit_reason": "..."
    }
  ]
}`
