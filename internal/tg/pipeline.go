package tg

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/llm"
	"jobstack/internal/model"
)

// Engine orchestrates the full Telegram vacancy lifecycle:
// ingestion -> raw ads -> duplicate detection -> web scraping -> LLM extract -> LLM rank -> jobs.
type Engine struct {
	st        *db.Store
	configDir string
}

// NewEngine creates a new Telegram processing engine.
func NewEngine(st *db.Store, configDir string) *Engine {
	return &Engine{st: st, configDir: configDir}
}

// Run executes the complete ingestion, extraction, and ranking cycle for Telegram channels.
func (e *Engine) Run(ctx context.Context, limitPerChannel int) (int, error) {
	if limitPerChannel <= 0 {
		limitPerChannel = 50
	}

	sessionPath := FindSession(e.configDir)
	if sessionPath == "" {
		slog.Info("no telegram session found, skipping ingestion")
		return 0, nil
	}

	storedID, _ := e.st.GetSetting(ctx, "tg_api_id")
	storedHash, _ := e.st.GetSetting(ctx, "tg_api_hash")
	appID, appHash := Credentials(storedID, storedHash)

	client := Client{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}

	posts, cursors, err := client.FetchPosts(ctx, limitPerChannel, e.st)
	if err != nil {
		return 0, fmt.Errorf("fetch telegram posts: %w", err)
	}

	savedCount := 0
	fetchedPerChannel := make(map[int64]int)
	processedPerChannel := make(map[int64]int)
	for _, post := range posts {
		fetchedPerChannel[post.ChannelID]++
	}

	for _, post := range posts {
		if ctx.Err() != nil {
			break
		}

		n, err := e.processPost(ctx, post)
		if err != nil {
			slog.Warn("process telegram post failed", "post_id", post.ID, "error", err)
			continue
		}
		processedPerChannel[post.ChannelID]++
		savedCount += n
	}

	// Commit a channel's watermark once every fetched post of that channel
	// has been processed, even when the run was interrupted partway: posts
	// are newest-first per channel, so a partially processed channel must
	// replay its whole window or the unprocessed tail would be skipped.
	committed := 0
	commitCtx, cancelCommit := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelCommit()
	for _, channelID := range CommitEligibleChannels(fetchedPerChannel, processedPerChannel) {
		messageID, ok := cursors[channelID]
		if !ok {
			continue
		}
		if err := e.st.SaveLastMessageID(commitCtx, channelID, messageID); err != nil {
			slog.Warn("save channel watermark failed", "channel_id", channelID, "error", err)
			continue
		}
		committed++
	}
	if len(cursors) > 0 {
		slog.Info("telegram watermarks committed",
			"channels_committed", committed,
			"channels_pending", len(cursors)-committed)
	}

	if ctx.Err() != nil {
		return savedCount, ctx.Err()
	}
	return savedCount, nil
}

// CommitEligibleChannels returns channels whose every fetched post was
// processed. Only those may advance their watermark: posts arrive
// newest-first per channel, so a partially processed channel must replay
// its whole window or its unprocessed tail would be skipped forever.
func CommitEligibleChannels(fetched, processed map[int64]int) []int64 {
	var eligible []int64
	for channelID, total := range fetched {
		if processed[channelID] == total {
			eligible = append(eligible, channelID)
		}
	}
	slices.Sort(eligible)
	return eligible
}

func (e *Engine) processPost(ctx context.Context, post Post) (int, error) {
	tgID := fmt.Sprintf("%d:%d", post.ChannelID, post.MessageID)
	if post.Channel != "" {
		tgID = fmt.Sprintf("%s:%d", strings.TrimPrefix(post.Channel, "@"), post.MessageID)
	}

	// Pre-LLM check: if raw ad was already processed, skip immediately.
	existingAd, _ := e.st.GetRawAd(ctx, post.ID)
	if existingAd != nil && existingAd.ProcessedAt != nil {
		return 0, nil
	}
	if existingAd != nil && existingAd.ProcessedAt == nil {
		// Interrupted in a previous run: purge raw ad to restart clean
		_ = e.st.PurgeAd(ctx, post.ID)
	}

	payloadBytes, _ := json.Marshal(post)
	rawAd := model.RawAd{
		ID:          post.ID,
		Source:      "telegram",
		TGID:        tgID,
		Category:    post.Category,
		Payload:     string(payloadBytes),
		PublishedAt: post.Date,
	}
	if _, err := e.st.SaveRawAds(ctx, []model.RawAd{rawAd}); err != nil {
		return 0, fmt.Errorf("save raw ad: %w", err)
	}

	// Rule-based heuristic filter
	if drop, reason := ShouldDrop(post.Text); drop {
		slog.Debug("telegram ad dropped by filter", "id", post.ID, "reason", reason)
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	// Skip posts older than 72 hours (stale for daily digest)
	if !post.Date.IsZero() && time.Since(post.Date) > 72*time.Hour {
		slog.Debug("telegram ad dropped: stale", "id", post.ID, "date", post.Date)
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	text := post.Text
	extURL := FirstApplyURL(text)

	// Web unfurling for short posts with an external link
	if extURL != "" && !strings.Contains(extURL, "t.me/") && len([]rune(strings.TrimSpace(text))) < 350 {
		scrapeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		scraped, err := ScrapeWebText(scrapeCtx, extURL)
		cancel()
		if err == nil && len([]rune(scraped)) >= 50 {
			text = fmt.Sprintf("%s\n\n%s", text, scraped)
		}
	}

	// Decompose multi-vacancy digests
	if IsMultiVacancyDigest(text) {
		vacancies, err := llm.SplitDigest(ctx, e.st, text)
		if err == nil && len(vacancies) > 0 {
			saved := 0
			for idx, v := range vacancies {
				subID := fmt.Sprintf("%s#%d", post.ID, idx+1)
				if isJob, _ := llm.IsJobAd(ctx, e.st, v.Text); !isJob {
					continue
				}

				extracted, err := llm.ExtractJob(ctx, e.st, v.Text, "", "")
				if err != nil || !extracted.IsJob || strings.TrimSpace(extracted.Title) == "" {
					continue
				}

				// Check duplicate against recent jobs
				dup, _ := e.st.FindDuplicateJob(ctx, extracted.Title, extracted.Company, 14)
				if dup != nil {
					targetURL := v.URL
					if targetURL == "" {
						targetURL = post.URL
					}
					_ = e.st.AttachDuplicateURL(ctx, dup.AdsID, targetURL)
					continue
				}

				job := model.Job{
					AdsID:     subID,
					Title:     extracted.Title,
					Employer:  extracted.Company,
					WorkMode:  extracted.WorkMode,
					Salary:    "",
					Body:      extracted.Summary,
					TGID:      tgID,
					Source:    "telegram",
					ExtraURLs: v.URL,
				}

				ranking, err := llm.RankJob(ctx, e.st, job)
				if err != nil || ranking == nil || ranking.Score <= 0 {
					continue
				}

				job.Score = &ranking.Score
				job.FitReason = ranking.FitReason
				job.Concerns = ranking.Concerns
				job.RankedAt = &ranking.RankedAt

				if err := e.st.SaveRankedJob(ctx, job); err == nil {
					saved++
				}
			}
			_ = e.st.MarkAdProcessed(ctx, post.ID)
			return saved, nil
		}
	}

	// Single job processing
	isJob, err := llm.IsJobAd(ctx, e.st, text)
	if err != nil || !isJob {
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	extracted, err := llm.ExtractJob(ctx, e.st, text, "", "")
	if err != nil || !extracted.IsJob || strings.TrimSpace(extracted.Title) == "" {
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	// Check duplicate against recent jobs
	dup, _ := e.st.FindDuplicateJob(ctx, extracted.Title, extracted.Company, 14)
	if dup != nil {
		_ = e.st.AttachDuplicateURL(ctx, dup.AdsID, post.URL)
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	job := model.Job{
		AdsID:     post.ID,
		Title:     extracted.Title,
		Employer:  extracted.Company,
		WorkMode:  extracted.WorkMode,
		Salary:    "",
		Body:      extracted.Summary,
		TGID:      tgID,
		Source:    "telegram",
		ExtraURLs: extURL,
	}

	ranking, err := llm.RankJob(ctx, e.st, job)
	if err != nil || ranking == nil || ranking.Score <= 0 {
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	job.Score = &ranking.Score
	job.FitReason = ranking.FitReason
	job.Concerns = ranking.Concerns
	job.RankedAt = &ranking.RankedAt

	if err := e.st.SaveRankedJob(ctx, job); err != nil {
		return 0, fmt.Errorf("save ranked job: %w", err)
	}

	_ = e.st.MarkAdProcessed(ctx, post.ID)
	return 1, nil
}

// ReprocessBetween re-evaluates all raw ads published between since and until with the current pipeline.
func (e *Engine) ReprocessBetween(ctx context.Context, since, until time.Time) (int, error) {
	ads, err := e.st.GetRawAdsBetween(ctx, since, until, "telegram")
	if err != nil {
		return 0, fmt.Errorf("get raw ads between: %w", err)
	}
	if len(ads) == 0 {
		return 0, nil
	}

	if err := e.st.ResetRawAdsBetween(ctx, since, until, "telegram"); err != nil {
		return 0, fmt.Errorf("reset ads between: %w", err)
	}

	saved := 0
	for idx, ad := range ads {
		if ctx.Err() != nil {
			break
		}
		var post Post
		if err := json.Unmarshal([]byte(ad.Payload), &post); err != nil {
			slog.Warn("unmarshal raw ad payload failed", "ad_id", ad.ID, "error", err)
			continue
		}
		slog.Info("reprocessing post", "index", idx+1, "total", len(ads), "id", post.ID, "channel", post.Channel)
		n, err := e.processPost(ctx, post)
		if err != nil {
			slog.Warn("reprocess telegram post failed", "post_id", post.ID, "error", err)
			continue
		}
		saved += n
	}
	return saved, nil
}
