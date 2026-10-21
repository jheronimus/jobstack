// Package fetch is the single writer of raw ads. It pulls posts and vacancies
// from the provider clients (tg, hh), enriches Telegram posts with linked or
// unfurled content, and persists everything as db.RawAd rows.
//
// Downstream, clean turns raw ads into jobs. Nothing else writes raw ads.
package fetch

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/hh"
	"jobstack/internal/scraper"
	"jobstack/internal/tg"
)

const defaultHHQueries = "product manager, маркетолог, руководитель проектов"

var (
	hhVacancyURLRe = regexp.MustCompile(`https?://(?:[a-zA-Z0-9-]+\.)?hh\.ru/vacancy/(\d+)`)
	externalURLRe  = regexp.MustCompile(`https?://(?:notion\.(?:so|site)|telegra\.ph|habr\.com|huntflow\.ru|potok\.io|lever\.co|greenhouse\.io)/[^\s<>"'{}|\\^` + "`" + `]+`)
)

// Config holds runtime configuration for ingestion.
type Config struct {
	ConfigDir string
}

// Ingestor coordinates feed ingestion across Telegram and HeadHunter,
// resolving credentials and query configuration from settings and the
// environment. It is the single module behind both the scheduler and the
// WebUI on-demand triggers, so fetch behavior cannot diverge.
type Ingestor struct {
	st  *db.Store
	cfg Config
}

// New creates an Ingestor.
func New(st *db.Store, cfg Config) *Ingestor {
	return &Ingestor{st: st, cfg: cfg}
}

// FetchTelegram ingests new posts from all Telegram folders for the user session.
func (g *Ingestor) FetchTelegram(ctx context.Context, limitPerChannel int) (int, error) {
	if limitPerChannel <= 0 {
		limitPerChannel = 50
	}

	sessionPath := tg.FindSession(g.cfg.ConfigDir)
	if sessionPath == "" {
		return 0, nil
	}

	storedID, _ := g.st.GetSetting(ctx, "tg_api_id")
	storedHash, _ := g.st.GetSetting(ctx, "tg_api_hash")
	appID, appHash := tg.Credentials(storedID, storedHash)
	client := tg.Client{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}

	posts, err := client.FetchPosts(ctx, limitPerChannel)
	if err != nil {
		return 0, err
	}

	totalSaved := 0
	for _, post := range posts {
		rawAd := db.RawAd{
			ID:          post.ID,
			Source:      "telegram",
			TGID:        fmt.Sprintf("%d:%d", post.ChannelID, post.MessageID),
			Category:    post.Category,
			Payload:     marshalPayload(post),
			PublishedAt: post.Date,
		}
		if saved, err := g.st.SaveRawAds(ctx, []db.RawAd{rawAd}); err == nil {
			totalSaved += saved
		}
	}

	// Cross-posted HH vacancies and short link-only posts gain their real body here.
	if _, err := g.enrichTelegramAds(ctx, nil); err != nil {
		slog.Warn("telegram enrichment notice", "error", err)
	}

	return totalSaved, nil
}

// FetchHeadhunter ingests vacancies for the configured (or default) search queries.
func (g *Ingestor) FetchHeadhunter(ctx context.Context, limitPerQuery int) (int, error) {
	if limitPerQuery <= 0 {
		limitPerQuery = 20
	}

	queries, _ := g.st.GetSetting(ctx, "hh_queries")
	queryList := parseQueries(queries)
	if len(queryList) == 0 {
		queryList = parseQueries(defaultHHQueries)
	}

	client := hh.New("")
	totalSaved := 0
	for _, query := range queryList {
		jobs, err := client.Search(ctx, query, limitPerQuery)
		if err != nil {
			slog.Warn("failed to fetch HH vacancies", "query", query, "error", err)
			continue
		}

		for _, job := range jobs {
			adID := "hh:" + job.ID
			if existing, _ := g.st.GetRawAd(ctx, adID); existing != nil {
				continue
			}

			rawAd := db.RawAd{
				ID:          adID,
				Source:      "headhunter",
				HHID:        job.ID,
				Category:    query,
				Payload:     marshalPayload(job),
				PublishedAt: job.PublishedAt,
			}
			if saved, err := g.st.SaveRawAds(ctx, []db.RawAd{rawAd}); err == nil {
				totalSaved += saved
			}
		}
	}
	return totalSaved, nil
}

// enrichTelegramAds inspects pending Telegram ads and:
// 1. Replaces HH vacancy links with the full vacancy, saved as an HH raw ad.
// 2. Unfurls external web vacancy links (Notion, Telegra.ph) for short posts.
func (g *Ingestor) enrichTelegramAds(ctx context.Context, hhClient *hh.Client) (int, error) {
	if hhClient == nil {
		hhClient = hh.New("")
	}

	pending, err := g.st.GetPendingRawAds(ctx, 200)
	if err != nil {
		return 0, fmt.Errorf("get pending ads for enrichment: %w", err)
	}

	enriched := 0
	for _, ad := range pending {
		if !strings.HasPrefix(ad.ID, "tg:") {
			continue
		}

		rawText := extractRawText(ad)
		if g.interceptHHVacancy(ctx, ad, rawText, hhClient) {
			enriched++
			continue
		}
		if g.unfurlExternalLink(ctx, ad, rawText) {
			enriched++
		}
	}
	return enriched, nil
}

// interceptHHVacancy stores linked HH vacancies as separate raw ads and marks
// the Telegram post processed. It reports whether any vacancy was intercepted.
func (g *Ingestor) interceptHHVacancy(
	ctx context.Context,
	ad db.RawAd,
	rawText string,
	hhClient *hh.Client,
) bool {
	intercepted := false
	for _, match := range hhVacancyURLRe.FindAllStringSubmatch(rawText, -1) {
		vacancyID := match[1]
		fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		job, err := hhClient.Get(fetchCtx, vacancyID)
		cancel()
		if err != nil {
			slog.Warn("failed to fetch intercepted HH vacancy from TG ad", "vacancy_id", vacancyID, "error", err)
			continue
		}

		rawAd := db.RawAd{
			ID:          "hh:" + job.ID,
			Source:      "headhunter",
			HHID:        job.ID,
			Category:    ad.Category,
			Payload:     marshalPayload(job),
			TGID:        trimTGPrefix(ad.ID),
			PublishedAt: job.PublishedAt,
		}
		if _, err := g.st.SaveRawAds(ctx, []db.RawAd{rawAd}); err != nil {
			continue
		}
		intercepted = true
		slog.Info("intercepted HH vacancy from Telegram ad", "vacancy_id", vacancyID, "ad_id", ad.ID)
	}

	if intercepted {
		_ = g.st.MarkAdsProcessed(ctx, []string{ad.ID})
	}
	return intercepted
}

// unfurlExternalLink appends scraped page text to short link-only Telegram posts.
func (g *Ingestor) unfurlExternalLink(ctx context.Context, ad db.RawAd, rawText string) bool {
	links := extractExternalLinks(rawText)
	if len(links) == 0 || len([]rune(strings.TrimSpace(rawText))) >= 600 {
		return false
	}

	for _, link := range links {
		unfurlCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		pageText, err := scraper.GetText(unfurlCtx, link)
		cancel()
		if err != nil || len([]rune(pageText)) < 100 {
			continue
		}

		enrichedPayload := updatePayloadText(ad.Payload, rawText+"\n\n"+pageText)
		if err := g.st.UpdateRawAdPayload(ctx, ad.ID, enrichedPayload); err != nil {
			return false
		}
		slog.Info("unfurled external vacancy link for Telegram ad", "ad_id", ad.ID, "url", link)
		return true
	}
	return false
}

// parseQueries parses an hh_queries setting value, which may be a JSON array,
// newline-separated list, or comma-separated list.
func parseQueries(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	var queries []string
	if strings.HasPrefix(raw, "[") {
		_ = json.Unmarshal([]byte(raw), &queries)
		if len(queries) > 0 {
			return queries
		}
	}

	for _, query := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == ','
	}) {
		if query = strings.TrimSpace(query); query != "" {
			queries = append(queries, query)
		}
	}
	return queries
}

// marshalPayload renders a provider result as a raw ad payload.
func marshalPayload(value any) string {
	payload, _ := json.Marshal(value)
	return string(payload)
}

func extractRawText(ad db.RawAd) string {
	var payload map[string]any
	if err := json.Unmarshal([]byte(ad.Payload), &payload); err == nil {
		if text, ok := payload["text"].(string); ok && text != "" {
			return text
		}
		if description, ok := payload["description"].(string); ok && description != "" {
			return description
		}
	}
	return ad.Payload
}

func updatePayloadText(payload string, newText string) string {
	var payloadMap map[string]any
	if err := json.Unmarshal([]byte(payload), &payloadMap); err != nil {
		return payload
	}
	payloadMap["text"] = newText
	if updated, err := json.Marshal(payloadMap); err == nil {
		return string(updated)
	}
	return payload
}

func extractExternalLinks(text string) []string {
	seen := make(map[string]bool)
	var links []string
	for _, link := range externalURLRe.FindAllString(text, -1) {
		if !seen[link] {
			seen[link] = true
			links = append(links, link)
		}
	}
	return links
}

func trimTGPrefix(adsID string) string {
	return strings.TrimPrefix(adsID, "tg:")
}
