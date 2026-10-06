package rank

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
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
	return c.RankJobsWithPrompt(ctx, jobs, "", true)
}

// RankJobsWithPrompt evaluates vacancies using an optional custom prompt override, optionally persisting rankings.
func (c *Classifier) RankJobsWithPrompt(ctx context.Context, jobs []db.Job, customPrompt string, persist bool) ([]ScoredJob, error) {
	if len(jobs) == 0 {
		return nil, nil
	}

	jobsMap := make(map[string]db.Job)
	for _, j := range jobs {
		jobsMap[j.AdsID] = j
	}

	var (
		mu         sync.Mutex
		allScored  []ScoredJob
		jobsToRank []db.Job
	)

	minThreshold := GetMinScoreThreshold(ctx, c.st)

	for _, j := range jobs {
		jobsMap[j.AdsID] = j
		if j.Score != nil && *j.Score > 0 {
			if *j.Score >= minThreshold {
				allScored = append(allScored, ScoredJob{
					Job:         j,
					Score:       *j.Score,
					FitReason:   j.FitReason,
					OriginURL:   j.PrimaryURL(),
					SourceTGURL: j.SecondaryTGURL(),
				})
			}
		} else {
			jobsToRank = append(jobsToRank, j)
		}
	}

	// Chunk unranked jobs into micro-batches of up to 2 for fast CPU LLM throughput
	chunkSize := 2
	var chunks [][]db.Job
	for i := 0; i < len(jobsToRank); i += chunkSize {
		end := i + chunkSize
		if end > len(jobsToRank) {
			end = len(jobsToRank)
		}
		chunks = append(chunks, jobsToRank[i:end])
	}

	// Single worker to prevent queue congestion behind llmd inference lock
	numWorkers := 1

	chunkChan := make(chan []db.Job, len(chunks))
	for _, ch := range chunks {
		chunkChan <- ch
	}
	close(chunkChan)

	var wg sync.WaitGroup
	for range numWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for chunk := range chunkChan {
				if ctx.Err() != nil {
					return
				}

				evalResp, err := CallRankLLM(ctx, c.st, chunk)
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

				chunkMap := make(map[string]bool)
				for _, cj := range chunk {
					chunkMap[cj.AdsID] = true
				}

				for _, item := range evalResp.Evaluations {
					id := item.AdsID
					if !chunkMap[id] && len(chunk) > 1 {
						continue
					}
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
						FitReason: strings.TrimSpace(item.FitReason),
						RankedAt:  now,
					})

					minThreshold := GetMinScoreThreshold(ctx, c.st)
					if item.Score < minThreshold {
						continue
					}

					originURL := origJob.PrimaryURL()
					chunkScored = append(chunkScored, ScoredJob{
						Job:         origJob,
						Score:       item.Score,
						FitReason:   strings.TrimSpace(item.FitReason),
						Concerns:    strings.TrimSpace(item.Concerns),
						OriginURL:   originURL,
						SourceTGURL: origJob.SecondaryTGURL(),
					})
				}

				if persist && len(chunkRankings) > 0 {
					_ = c.st.SaveJobRankings(ctx, chunkRankings)
				}

				mu.Lock()
				seen := make(map[string]bool)
				for _, s := range allScored {
					seen[s.Job.AdsID] = true
				}
				for _, s := range chunkScored {
					if !seen[s.Job.AdsID] {
						seen[s.Job.AdsID] = true
						allScored = append(allScored, s)
					}
				}
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	// Sort by Score descending
	slices.SortFunc(allScored, func(a, b ScoredJob) int {
		return cmp.Compare(b.Score, a.Score)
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

