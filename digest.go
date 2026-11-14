package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"
)

// DigestViewModel represents the top-level data context passed to the Go template.
type DigestViewModel struct {
	Items   []DigestItem
	Omitted int
}

// LinkItem represents a named hyperlink in the digest.
type LinkItem struct {
	Label string
	URL   string
}

// DigestItem represents a single formatted job entry in the template.
type DigestItem struct {
	AdsID       string
	Title       string
	Employer    string
	Country     string
	Town        string
	WorkMode    string
	Salary      string
	Description string
	FitReason   string
	OriginURL   string
	SourceTGURL string
	ExtraLinks  []LinkItem
}

// DefaultDigestTemplate renders clean HTML for Telegram digests without scores.
const DefaultDigestTemplate = `{{- if .Items }}
{{- range $i, $item := .Items }}
{{- if $i }}

{{ end }}<b><a href="{{ .OriginURL }}">{{ .Title }}</a></b>{{ range .ExtraLinks }} (<a href="{{ .URL }}">{{ .Label }}</a>){{ end }}{{ if .SourceTGURL }} (<a href="{{ .SourceTGURL }}">TG</a>){{ end }}{{ if .Employer }} · {{ .Employer }}{{ end }}{{ if .Town }} · {{ .Town }}{{ end }}{{ if .WorkMode }} · {{ .WorkMode }}{{ end }}{{ if .Salary }} · {{ .Salary }}{{ end }}
{{- if .Description }}
{{ .Description }}{{- end }}
{{- end }}
{{- else }}
Нет подходящих вакансий.
{{- end }}
{{- if .Omitted }}

<i>... и еще {{ .Omitted }} вакансий в веб-интерфейсе</i>
{{- end }}
`

// BuildViewModel converts eligible jobs into DigestItems for template rendering.
func BuildViewModel(jobs []Job) DigestViewModel {
	var items []DigestItem
	for _, j := range jobs {
		items = append(items, ToDigestItem(j))
	}
	return DigestViewModel{
		Items:   items,
		Omitted: 0,
	}
}

// FormatFull renders all eligible jobs using Go's built-in template engine.
func FormatFull(jobs []Job) string {
	tmpl := template.Must(template.New("digest").Parse(DefaultDigestTemplate))
	vm := BuildViewModel(jobs)
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, vm); err != nil {
		slog.Error("failed to execute digest template", "error", err)
		return ""
	}
	return buf.String()
}

// ToDigestItem converts a single normalized Job into a DigestItem.
func ToDigestItem(j Job) DigestItem {
	title := html.EscapeString(j.Title)
	if title == "" {
		title = "Вакансия"
	}
	employer := html.EscapeString(j.Employer)
	workMode := html.EscapeString(j.WorkMode)
	town := html.EscapeString(j.Town)
	country := html.EscapeString(j.Country)
	salary := html.EscapeString(j.Salary)
	fitReason := html.EscapeString(j.FitReason)

	desc := html.EscapeString(strings.TrimSpace(j.Body))
	originURL := j.PrimaryURL()
	if originURL == "" {
		originURL = "https://hh.ru"
	}

	sourceTGURL := ""
	if j.HHID != "" && j.TGID != "" {
		sourceTGURL = j.SecondaryTGURL()
	}

	var extraLinks []LinkItem
	for idx, u := range j.ExtraURLList() {
		extraLinks = append(extraLinks, LinkItem{
			Label: fmt.Sprintf("зеркало %d", idx+1),
			URL:   u,
		})
	}

	return DigestItem{
		AdsID:       j.AdsID,
		Title:       title,
		Employer:    employer,
		Country:     country,
		Town:        town,
		WorkMode:    workMode,
		Salary:      salary,
		Description: desc,
		FitReason:   fitReason,
		OriginURL:   originURL,
		SourceTGURL: sourceTGURL,
		ExtraLinks:  extraLinks,
	}
}

// SplitTextChunks splits a long text into chunks <= 4096 characters on newline boundaries.
func SplitTextChunks(text string) []string {
	const maxChunk = 4000
	if len(text) <= maxChunk {
		return []string{text}
	}

	var chunks []string
	lines := strings.Split(text, "\n")
	var current strings.Builder

	for _, line := range lines {
		if current.Len()+len(line)+1 > maxChunk && current.Len() > 0 {
			chunks = append(chunks, strings.TrimRight(current.String(), "\n"))
			current.Reset()
		}
		current.WriteString(line)
		current.WriteString("\n")
	}
	if current.Len() > 0 {
		chunks = append(chunks, strings.TrimRight(current.String(), "\n"))
	}
	return chunks
}

// BuildAndDeliver gathers eligible jobs, formats the digest, saves it, and delivers via Telegram bot.
func BuildAndDeliver(ctx context.Context, st *Store, until *time.Time, botBaseURL string) (int, error) {
	return BuildAndDeliverBetween(ctx, st, nil, until, nil, botBaseURL)
}

// BuildAndDeliverBetween formats and sends the digest for eligible jobs between since and until.
// When channelIDs is non-empty, only jobs from those Telegram channels are included
// and the empty-result fallback to recent jobs is disabled.
func BuildAndDeliverBetween(ctx context.Context, st *Store, since *time.Time, until *time.Time, channelIDs []int64, botBaseURL string) (int, error) {
	if since == nil {
		if schedItem, err := st.GetScheduleTask(ctx, "digest"); err == nil && schedItem != nil && schedItem.LastRunAt != nil {
			since = schedItem.LastRunAt
		} else {
			t := time.Now().Add(-24 * time.Hour)
			since = &t
		}
	}

	var candidateJobs []Job
	var err error
	if len(channelIDs) > 0 {
		candidateJobs, err = st.GetJobsBetweenChannels(ctx, since, until, channelIDs, 500)
		if err != nil {
			return 0, fmt.Errorf("retrieve jobs for digest: %w", err)
		}
	} else {
		candidateJobs, err = st.GetJobsBetween(ctx, since, until, 500)
		if err != nil {
			return 0, fmt.Errorf("retrieve jobs for digest: %w", err)
		}

		if len(candidateJobs) == 0 && until == nil {
			candidateJobs, err = st.GetJobsSince(ctx, nil, 100)
			if err != nil {
				return 0, fmt.Errorf("retrieve recent jobs for digest: %w", err)
			}
		}
	}

	deliveredHistory, err := st.GetDeliveredJobsHistory(ctx, 14)
	if err != nil {
		slog.Warn("could not load delivered jobs history, skipping duplicate check", "error", err)
	}

	var eligibleJobs []Job
	for _, j := range candidateJobs {
		if !j.IsEligible {
			continue
		}
		if deliveredHistory != nil && IsJobDelivered(j, deliveredHistory) {
			slog.Info("skipping job already delivered in past 14 days", "ads_id", j.AdsID, "title", j.Title, "employer", j.Employer)
			continue
		}
		eligibleJobs = append(eligibleJobs, j)
	}

	slices.SortFunc(eligibleJobs, func(a, b Job) int {
		return strings.Compare(b.AdsID, a.AdsID)
	})

	digestText := FormatFull(eligibleJobs)
	digestID, err := st.SaveDigest(ctx, digestText, "pending_delivery")
	if err != nil {
		return len(eligibleJobs), fmt.Errorf("save pending digest: %w", err)
	}

	botToken, _ := st.GetSetting(ctx, "telegram_token")
	chatIDStr, _ := st.GetSetting(ctx, "telegram_chat_id")
	if botToken == "" {
		botToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	if chatIDStr == "" {
		chatIDStr = os.Getenv("TELEGRAM_RECIPIENT")
	}

	if botToken == "" || chatIDStr == "" {
		slog.Warn("skipping telegram delivery: bot credentials not configured, marking digest delivered")
		_ = st.UpdateDigestStatus(ctx, digestID, "delivered")
		return len(eligibleJobs), nil
	}

	chatID, err := strconv.ParseInt(chatIDStr, 10, 64)
	if err != nil {
		_ = st.UpdateDigestStatus(ctx, digestID, "failed")
		return len(eligibleJobs), fmt.Errorf("parse telegram chat id %q: %w", chatIDStr, err)
	}

	chunks := SplitTextChunks(digestText)
	digestCtx, cancelDigest := context.WithTimeout(ctx, 60*time.Second)
	defer cancelDigest()

	for i, chunk := range chunks {
		if err := sendTelegramBotMessage(digestCtx, botBaseURL, botToken, chatID, chunk); err != nil {
			return len(eligibleJobs), fmt.Errorf("send digest chunk %d: %w", i+1, err)
		}
	}

	_ = st.UpdateDigestStatus(ctx, digestID, "delivered")
	slog.Info("daily digest delivered", "digest_id", digestID, "jobs_count", len(eligibleJobs), "chunks", len(chunks))
	return len(eligibleJobs), nil
}

// sendTelegramBotMessage sends an HTML formatted message via Telegram Bot API.
func sendTelegramBotMessage(ctx context.Context, baseURL, botToken string, chatID int64, text string) error {
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}
	url := fmt.Sprintf("%s/bot%s/sendMessage", strings.TrimRight(baseURL, "/"), botToken)

	payload := map[string]any{
		"chat_id":    chatID,
		"text":       text,
		"parse_mode": "HTML",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal telegram message: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create telegram request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("telegram send request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("telegram returned status %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

// IsJobDelivered checks whether the given job has already been included in a recent digest.
func IsJobDelivered(j Job, deliveredHistory map[string]bool) bool {
	if len(deliveredHistory) == 0 {
		return false
	}
	if u := j.PrimaryURL(); u != "" && deliveredHistory[u] {
		return true
	}
	if j.AdsID != "" && deliveredHistory[j.AdsID] {
		return true
	}
	if j.HHID != "" {
		if deliveredHistory[j.HHID] || deliveredHistory["hh:"+j.HHID] {
			return true
		}
	}
	for _, u := range j.ExtraURLList() {
		if deliveredHistory[u] {
			return true
		}
	}
	tKey := CleanTextKey(j.Title)
	eKey := CleanEmployerKey(j.Employer)
	if tKey != "" && eKey != "" && deliveredHistory[tKey+"|"+eKey] {
		return true
	}
	return false
}
