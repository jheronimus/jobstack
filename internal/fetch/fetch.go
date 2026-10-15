package fetch

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"jobstack/internal/db"
	"jobstack/internal/hh"
	"jobstack/internal/tg"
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

	sessionPath := ResolveSessionFile(g.cfg.ConfigDir)
	appID, appHash := ResolveAppCredentials(ctx, g.st)

	if sessionPath == "" {
		return 0, nil
	}

	client := tg.Client{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}

	posts, err := client.Get(ctx, limitPerChannel)
	if err != nil {
		return 0, err
	}

	totalSaved := 0
	for _, p := range posts {
		payloadBytes, _ := json.Marshal(p)
		rawAd := db.RawAd{
			ID:          p.ID,
			Source:      "telegram",
			TGID:        fmt.Sprintf("%d:%d", p.ChannelID, p.MessageID),
			Category:    p.Category,
			Payload:     string(payloadBytes),
			PublishedAt: p.Date,
		}
		saved, err := g.st.SaveRawAds(ctx, []db.RawAd{rawAd})
		if err == nil {
			totalSaved += saved
		}
	}

	// Enrich Telegram ads (intercept HH links, unfurl external URLs)
	_, _ = g.EnrichTelegramAds(ctx, nil)

	return totalSaved, nil
}

// FetchHeadhunter ingests vacancies for the configured (or default) search queries.
func (g *Ingestor) FetchHeadhunter(ctx context.Context, limitPerQuery int) (int, error) {
	if limitPerQuery <= 0 {
		limitPerQuery = 20
	}

	queries, _ := g.st.GetSetting(ctx, "hh_queries")
	queryList := ParseQueries(queries)
	if len(queryList) == 0 {
		queryList = []string{"product manager", "маркетолог", "руководитель проектов"}
	}

	totalSaved := 0
	for _, q := range queryList {
		jobs, err := hh.Get(ctx, q, limitPerQuery)
		if err != nil {
			slog.Warn("failed to fetch HH vacancies", "query", q, "error", err)
			continue
		}

		for _, j := range jobs {
			adID := "hh:" + j.ID
			existing, _ := g.st.GetRawAd(ctx, adID)
			if existing != nil {
				continue
			}

			payloadBytes, _ := json.Marshal(j)
			rawAd := db.RawAd{
				ID:          adID,
				Source:      "headhunter",
				HHID:        j.ID,
				Category:    q,
				Payload:     string(payloadBytes),
				PublishedAt: j.PublishedAt,
			}

			saved, err := g.st.SaveRawAds(ctx, []db.RawAd{rawAd})
			if err == nil {
				totalSaved += saved
			}
		}
	}
	return totalSaved, nil
}

// ParseQueries parses an hh_queries setting value, which may be a JSON array,
// newline-separated list, or comma-separated list.
func ParseQueries(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	var queries []string

	// JSON array form
	if strings.HasPrefix(raw, "[") {
		_ = json.Unmarshal([]byte(raw), &queries)
		if len(queries) > 0 {
			return queries
		}
	}

	// Newline or comma separated forms
	for _, q := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == ','
	}) {
		q = strings.TrimSpace(q)
		if q != "" {
			queries = append(queries, q)
		}
	}
	return queries
}

// ResolveSessionFile returns the path to a Telegram session file if one exists.
func ResolveSessionFile(configDir string) string {
	candidates := []string{
		filepath.Join(configDir, "telegram.session"),
		filepath.Join(configDir, "tg_session.session"),
		filepath.Join(configDir, "telethon.session"),
		"/etc/jobstack/telegram.session",
		"/home/user/.config/jobstack/telegram.session",
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() && fi.Size() > 0 {
			return c
		}
	}
	return ""
}

// ResolveAppCredentials returns the Telegram app ID and hash, preferring
// environment variables and falling back to settings.
func ResolveAppCredentials(ctx context.Context, st *db.Store) (int, string) {
	appID, _ := strconv.Atoi(getEnv("TG_API_ID", "0"))
	appHash := getEnv("TG_API_HASH", "")

	if appID == 0 {
		if val, err := st.GetSetting(ctx, "tg_api_id"); err == nil {
			appID, _ = strconv.Atoi(val)
		}
	}
	if appHash == "" {
		if val, err := st.GetSetting(ctx, "tg_api_hash"); err == nil {
			appHash = val
		}
	}
	return appID, appHash
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}
