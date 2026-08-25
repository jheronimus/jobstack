package browse

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/db"
)

// RefreshResult reports the outcome of an activity simulation run.
type RefreshResult struct {
	InitialPercent int
	FinalPercent   int
	PagesVisited   int
	Message        string
}

var (
	activityJSONRe = regexp.MustCompile(`(?:userActivityScore|&#34;userActivityScore&#34;|&quot;userActivityScore&quot;)\s*[:=]\s*(\d+)`)
	activityDOMRe  = regexp.MustCompile(`data-qa=["']activity-score["'][^>]*>(\d+)\s*%?<`)
	activityTextRe = regexp.MustCompile(`(?:Ваша\s+активность|активность)[^\d]{0,30}(\d{1,3})\s*%`)
	linkRe         = regexp.MustCompile(`/vacancy/(\d+)`)
)

// GetActivity loads the home page and returns the current applicant activity percent.
func (s *HumanSession) GetActivity(ctx context.Context) (int, error) {
	homeHTML, err := s.Get(ctx, "/", "")
	if err != nil {
		return 0, fmt.Errorf("load home page: %w", err)
	}
	if strings.Contains(homeHTML, "data-qa=\"account-login-form\"") || strings.Contains(homeHTML, "action=\"/account/login\"") {
		return 0, fmt.Errorf("headhunter session expired or unauthenticated, please update cookies in settings")
	}
	return parseActivityPercent(homeHTML), nil
}

// RefreshActivity visits vacancy pages with human jitter to maintain applicant activity score.
func (s *HumanSession) RefreshActivity(
	ctx context.Context,
	st *db.Store,
	targetPercent int,
	spreadMinutes int,
	searchQueries []string,
) (*RefreshResult, error) {
	slog.Info("starting HeadHunter activity refresh", "target_percent", targetPercent, "spread_minutes", spreadMinutes)

	if targetPercent <= 0 {
		targetPercent = 90
	}
	if len(searchQueries) == 0 {
		searchQueries = []string{"product manager", "маркетолог", "руководитель проектов"}
	}

	if err := s.Warmup(ctx); err != nil {
		slog.Warn("warmup notice", "error", err)
	}

	homeHTML, err := s.Get(ctx, "/", "")
	if err != nil {
		return nil, fmt.Errorf("load home page: %w", err)
	}

	if strings.Contains(homeHTML, "data-qa=\"account-login-form\"") || strings.Contains(homeHTML, "action=\"/account/login\"") {
		return nil, fmt.Errorf("headhunter session expired or unauthenticated, please update cookies in settings")
	}

	initialPercent := parseActivityPercent(homeHTML)
	slog.Info("current HeadHunter activity score", "percent", initialPercent)

	if initialPercent >= targetPercent {
		return &RefreshResult{
			InitialPercent: initialPercent,
			FinalPercent:   initialPercent,
			PagesVisited:   0,
			Message:        fmt.Sprintf("Активность соискателя уже на целевом уровне (%d%%).", initialPercent),
		}, nil
	}

	neededVisits := ((targetPercent - initialPercent) + 1) / 2
	if neededVisits <= 0 {
		neededVisits = 1
	}
	if neededVisits > 25 {
		neededVisits = 25
	}

	// Harvest candidate vacancy URLs to visit
	vacancyURLs := s.harvestCandidateURLs(ctx, searchQueries, neededVisits)
	if len(vacancyURLs) == 0 {
		return nil, fmt.Errorf("no vacancy URLs found to visit")
	}

	currentPercent := initialPercent
	visited := 0

	for i, vURL := range vacancyURLs {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		slog.Info("simulating human vacancy visit", "url", vURL, "step", i+1, "total", len(vacancyURLs))

		// Random dwell before loading next vacancy
		s.Dwell(3.0, 7.0)

		pageHTML, err := s.Get(ctx, vURL, s.baseURL+"/search/vacancy")
		if err != nil {
			slog.Warn("visit vacancy notice", "url", vURL, "error", err)
			continue
		}
		visited++

		// Simulate reading and scrolling duration
		s.Dwell(4.0, 9.0)

		if checkPercent := parseActivityPercent(pageHTML); checkPercent > 0 {
			currentPercent = checkPercent
			if currentPercent >= targetPercent {
				slog.Info("target activity score reached", "current", currentPercent, "target", targetPercent)
				break
			}
		}

		if i%3 == 0 || i == len(vacancyURLs)-1 {
			if hHTML, err := s.Get(ctx, "/", vURL); err == nil {
				if latest := parseActivityPercent(hHTML); latest > 0 {
					currentPercent = latest
					if currentPercent >= targetPercent {
						slog.Info("target activity score reached", "current", currentPercent, "target", targetPercent)
						break
					}
				}
			}
		}

		// Spread delay between visits if spreadMinutes configured
		if spreadMinutes > 1 && !s.cfg.FastSleep && i < len(vacancyURLs)-1 {
			spreadStep := time.Duration(spreadMinutes) * time.Minute / time.Duration(len(vacancyURLs))
			if spreadStep > 10*time.Second {
				time.Sleep(10 * time.Second)
			}
		}
	}

	res := &RefreshResult{
		InitialPercent: initialPercent,
		FinalPercent:   currentPercent,
		PagesVisited:   visited,
		Message:        fmt.Sprintf("Активность повышена с %d%% до %d%% (просмотрено %d страниц).", initialPercent, currentPercent, visited),
	}
	slog.Info("HeadHunter activity refresh completed", "initial", initialPercent, "final", currentPercent, "visited", visited)
	return res, nil
}

func (s *HumanSession) harvestCandidateURLs(ctx context.Context, queries []string, count int) []string {
	var results []string
	seen := make(map[string]bool)

	for _, q := range queries {
		if len(results) >= count {
			break
		}

		searchPath := fmt.Sprintf("/search/vacancy?text=%s&search_field=name&area=113", url.QueryEscape(q))
		htmlContent, err := s.Get(ctx, searchPath, s.baseURL+"/")
		if err != nil {
			continue
		}

		matches := linkRe.FindAllStringSubmatch(htmlContent, -1)
		for _, m := range matches {
			if len(m) > 1 {
				vURL := fmt.Sprintf("/vacancy/%s", m[1])
				if !seen[vURL] {
					seen[vURL] = true
					results = append(results, vURL)
					if len(results) >= count {
						break
					}
				}
			}
		}
	}
	return results
}

func parseActivityPercent(content string) int {
	if m := activityJSONRe.FindStringSubmatch(content); len(m) > 1 {
		if val, err := strconv.Atoi(m[1]); err == nil && val >= 0 {
			if val > 100 {
				return 100
			}
			return val
		}
	}
	if m := activityDOMRe.FindStringSubmatch(content); len(m) > 1 {
		if val, err := strconv.Atoi(m[1]); err == nil && val >= 0 {
			if val > 100 {
				return 100
			}
			return val
		}
	}
	if m := activityTextRe.FindStringSubmatch(content); len(m) > 1 {
		if val, err := strconv.Atoi(m[1]); err == nil && val >= 0 {
			if val > 100 {
				return 100
			}
			return val
		}
	}
	return 0
}
