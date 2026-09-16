package fetch

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/fetch/headhunter"
	tgfetch "jobstack/internal/fetch/telegram"
	"jobstack/internal/fetch/web"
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

	fetcher := tgfetch.NewFetcher(tgfetch.ClientConfig{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	})

	return fetcher.FetchAllFolders(ctx, g.st, limitPerChannel)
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

	fetcher := headhunter.NewFetcher(headhunter.Config{})
	return fetcher.FetchAllQueries(ctx, g.st, queryList, limitPerQuery)
}

// FetchCompanySites iterates over all enabled company career sites, fetches vacancies,
// and saves them into the raw_ads table.
func (g *Ingestor) FetchCompanySites(ctx context.Context) (int, error) {
	sites, err := g.st.ListCompanySites(ctx)
	if err != nil {
		return 0, fmt.Errorf("list company sites: %w", err)
	}

	totalSaved := 0
	for _, site := range sites {
		if !site.IsEnabled {
			continue
		}

		var (
			postings []*web.JobPosting
			fetchErr error
		)

		switch site.ID {
		case "yandex":
			fetcher := web.NewYandexFetcher(web.Config{APIURL: site.APIURL})
			postings, fetchErr = fetcher.Fetch(ctx)
		case "vk":
			vkURL := site.URL
			if !strings.Contains(vkURL, "/vacancy") {
				vkURL = "https://team.vk.company/vacancy/"
			}
			fetcher := web.NewVKFetcher(web.Config{APIURL: vkURL})
			postings, fetchErr = fetcher.Fetch(ctx)
		default:
			// 1. If site has an explicit JSON API endpoint
			if site.ParserType == "json_api" && site.APIURL != "" {
				fetcher := web.NewYandexFetcher(web.Config{APIURL: site.APIURL})
				postings, fetchErr = fetcher.Fetch(ctx)
			} else {
				// 2. Scrape career hub via Schema.org JobPosting or link discovery
				transport := &http.Transport{
					TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
				}
				jar, _ := cookiejar.New(nil)
				client := &http.Client{
					Timeout:   15 * time.Second,
					Transport: transport,
					Jar:       jar,
				}
				postings, fetchErr = web.ScrapeCareerSite(ctx, client, site.ID, site.Name, site.URL, 15)
			}
		}

		errStr := ""
		if fetchErr != nil {
			errStr = fetchErr.Error()
			slog.Warn("failed to fetch company site", "site", site.ID, "error", fetchErr)
		}

		savedCount := 0
		if len(postings) > 0 {
			var rawAds []db.RawAd
			for _, p := range postings {
				ad, err := web.BuildRawAd(p)
				if err != nil {
					continue
				}
				rawAds = append(rawAds, *ad)
			}
			if len(rawAds) > 0 {
				saved, err := g.st.SaveRawAds(ctx, rawAds)
				if err == nil {
					savedCount = saved
					totalSaved += saved
				}
			}
		}

		_ = g.st.RecordCompanySiteRun(ctx, site.ID, savedCount, errStr)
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
