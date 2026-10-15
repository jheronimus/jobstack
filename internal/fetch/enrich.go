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
)

var (
	hhRegex      = regexp.MustCompile(`https?://(?:[a-zA-Z0-9-]+\.)?hh\.ru/vacancy/(\d+)`)
	extLinkRegex = regexp.MustCompile(`https?://(?:notion\.(?:so|site)|telegra\.ph|habr\.com|huntflow\.ru|potok\.io|lever\.co|greenhouse\.io)/[^\s<>"'{}|\\^` + "`" + `]+`)
)

// EnrichTelegramAds inspects pending raw Telegram ads:
// 1. Intercepts HeadHunter vacancy links by fetching full vacancy data and saving an HH raw ad.
// 2. Unfurls external web vacancy links (e.g. Notion, Telegra.ph) for short messages.
func (g *Ingestor) EnrichTelegramAds(ctx context.Context, hhClient *hh.Client) (int, error) {
	if hhClient == nil {
		hhClient = hh.New("")
	}

	pending, err := g.st.GetPendingRawAds(ctx, 200)
	if err != nil {
		return 0, fmt.Errorf("get pending ads for enrichment: %w", err)
	}

	enrichedCount := 0
	for _, ad := range pending {
		if !strings.HasPrefix(ad.ID, "tg:") {
			continue
		}

		rawText := ExtractRawText(ad)

		// 1. Check for HeadHunter links in Telegram post
		hhMatches := hhRegex.FindAllStringSubmatch(rawText, -1)
		if len(hhMatches) > 0 {
			tgID := extractTGID(ad.ID)
			intercepted := false
			for _, match := range hhMatches {
				vid := match[1]
				fetchCtx, cancelFetch := context.WithTimeout(ctx, 5*time.Second)
				job, err := hhClient.GetByID(fetchCtx, vid)
				cancelFetch()
				if err != nil {
					slog.Warn("failed to fetch intercepted HH vacancy from TG ad", "vacancy_id", vid, "error", err)
					continue
				}

				payloadBytes, _ := json.Marshal(job)
				rawAd := db.RawAd{
					ID:          "hh:" + job.ID,
					Source:      "headhunter",
					HHID:        job.ID,
					Category:    ad.Category,
					Payload:     string(payloadBytes),
					TGID:        tgID,
					PublishedAt: job.PublishedAt,
				}

				if _, err := g.st.SaveRawAds(ctx, []db.RawAd{rawAd}); err == nil {
					intercepted = true
					enrichedCount++
					slog.Info("intercepted HH vacancy from Telegram ad", "vacancy_id", vid, "ad_id", ad.ID)
				}
			}

			if intercepted {
				// Mark original TG ad processed so it doesn't get processed again
				_ = g.st.MarkAdsProcessed(ctx, []string{ad.ID})
				continue
			}
		}

		// 2. Unfurl external links if post text is short (< 600 runes)
		extLinks := extractExternalLinks(rawText)
		if len(extLinks) > 0 && len([]rune(strings.TrimSpace(rawText))) < 600 {
			for _, link := range extLinks {
				unfurlCtx, cancelUnfurl := context.WithTimeout(ctx, 8*time.Second)
				pageText, err := scraper.GetText(unfurlCtx, link)
				cancelUnfurl()
				if err == nil && len([]rune(pageText)) >= 100 {
					newPayload := updatePayloadText(ad.Payload, rawText+"\n\n"+pageText)
					if err := g.st.UpdateRawAdPayload(ctx, ad.ID, newPayload); err == nil {
						enrichedCount++
						slog.Info("unfurled external vacancy link for Telegram ad", "ad_id", ad.ID, "url", link)
					}
					break
				}
			}
		}
	}

	return enrichedCount, nil
}

// ExtractRawText extracts the primary text from an ad's payload.
func ExtractRawText(ad db.RawAd) string {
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

func updatePayloadText(payload string, newText string) string {
	var payloadMap map[string]any
	if err := json.Unmarshal([]byte(payload), &payloadMap); err == nil {
		payloadMap["text"] = newText
		if b, err := json.Marshal(payloadMap); err == nil {
			return string(b)
		}
	}
	return payload
}

func extractExternalLinks(text string) []string {
	matches := extLinkRegex.FindAllString(text, -1)
	seen := make(map[string]bool)
	var result []string
	for _, m := range matches {
		if !seen[m] {
			seen[m] = true
			result = append(result, m)
		}
	}
	return result
}

func extractTGID(adsID string) string {
	if strings.HasPrefix(adsID, "tg:") {
		return strings.TrimPrefix(adsID, "tg:")
	}
	return ""
}
