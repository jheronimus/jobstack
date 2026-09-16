package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var nextDataRegex = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)

// VKFetcher scrapes vacancies directly from team.vk.company SSR Next.js state.
type VKFetcher struct {
	client *http.Client
	url    string
}

// NewVKFetcher creates a VKFetcher.
func NewVKFetcher(cfg Config) *VKFetcher {
	reqURL := cfg.APIURL
	if reqURL == "" {
		reqURL = "https://team.vk.company/vacancy/"
	}
	return &VKFetcher{
		client: defaultClient(cfg),
		url:    reqURL,
	}
}

type vkNextData struct {
	Props struct {
		PageProps struct {
			InitialVacancies []struct {
				ID         int    `json:"id"`
				Title      string `json:"title"`
				WorkFormat string `json:"work_format"`
				Remote     bool   `json:"remote"`
				ProfArea   struct {
					Name string `json:"name"`
				} `json:"prof_area"`
				Group struct {
					Name string `json:"name"`
				} `json:"group"`
				Specialty struct {
					Name string `json:"name"`
				} `json:"specialty"`
				Town struct {
					Name string `json:"name"`
				} `json:"town"`
				Tags []struct {
					Name string `json:"name"`
				} `json:"tags"`
			} `json:"initialVacancies"`
		} `json:"pageProps"`
	} `json:"props"`
}

// Fetch pulls vacancies from team.vk.company HTML Next.js hydration payload.
func (f *VKFetcher) Fetch(ctx context.Context) ([]*JobPosting, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return nil, fmt.Errorf("create vk request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do vk request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("vk career portal returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, fmt.Errorf("read vk response: %w", err)
	}

	matches := nextDataRegex.FindSubmatch(body)
	if len(matches) < 2 {
		return nil, fmt.Errorf("could not find __NEXT_DATA__ in vk response")
	}

	var data vkNextData
	if err := json.Unmarshal(matches[1], &data); err != nil {
		return nil, fmt.Errorf("unmarshal vk next data: %w", err)
	}

	vacancies := data.Props.PageProps.InitialVacancies
	var postings []*JobPosting

	for _, v := range vacancies {
		if v.ID == 0 || v.Title == "" {
			continue
		}

		location := v.Town.Name
		if location == "" && v.Remote {
			location = "Удаленно"
		}

		workMode := v.WorkFormat
		if workMode == "" && v.Remote {
			workMode = "remote"
		}

		// Company name with product group (e.g., "VK (Дзен)")
		company := "VK"
		if v.Group.Name != "" && v.Group.Name != "VK" {
			company = fmt.Sprintf("VK (%s)", v.Group.Name)
		}

		// Compile tag list & area as description
		var tags []string
		for _, t := range v.Tags {
			if t.Name != "" {
				tags = append(tags, t.Name)
			}
		}
		descParts := []string{
			fmt.Sprintf("Специализация: %s", v.Specialty.Name),
			fmt.Sprintf("Направление: %s", v.ProfArea.Name),
		}
		if len(tags) > 0 {
			descParts = append(descParts, fmt.Sprintf("Теги: %s", strings.Join(tags, ", ")))
		}
		desc := strings.Join(descParts, "\n")

		pubURL := fmt.Sprintf("https://team.vk.company/vacancy/%d/", v.ID)

		postings = append(postings, &JobPosting{
			ID:          fmt.Sprintf("web:vk:%d", v.ID),
			SiteID:      "vk",
			Company:     company,
			Title:       strings.TrimSpace(v.Title),
			URL:         pubURL,
			Description: desc,
			Location:    location,
			WorkMode:    workMode,
			PublishedAt: time.Now().UTC(),
		})
	}

	return postings, nil
}
