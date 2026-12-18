package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"
)

// DigestViewModel represents the top-level data context passed to the Go template.
type DigestViewModel struct {
	Items   []Job
	Omitted int
}

// DefaultDigestTemplate renders clean HTML for Telegram digests without scores.
const DefaultDigestTemplate = `{{- if .Items }}
{{- range $i, $item := .Items }}
{{- if $i }}

{{ end }}<b><a href="{{ .OriginURL }}">{{ html .DisplayTitle }}</a></b>{{ range .ExtraLinks }} (<a href="{{ .URL }}">{{ html .Label }}</a>){{ end }}{{ if .SourceTGURL }} (<a href="{{ .SourceTGURL }}">TG</a>){{ end }}{{ if .Employer }} · {{ html .Employer }}{{ end }}{{ if .Town }} · {{ html .Town }}{{ end }}{{ if .WorkMode }} · {{ html .WorkMode }}{{ end }}{{ if .Salary }} · {{ html .Salary }}{{ end }}
{{- if .Description }}
{{ html .Description }}{{- end }}
{{- end }}
{{- else }}
Нет подходящих вакансий.
{{- end }}
{{- if .Omitted }}

<i>... и еще {{ .Omitted }} вакансий в веб-интерфейсе</i>
{{- end }}
`

// BuildViewModel converts eligible jobs into DigestViewModel for template rendering.
func BuildViewModel(jobs []Job) DigestViewModel {
	cleaned := make([]Job, len(jobs))
	for i, j := range jobs {
		j.Town = SanitizeTown(j.Town)
		j.Body = SanitizeSummary(j.Body)
		cleaned[i] = j
	}
	return DigestViewModel{
		Items:   cleaned,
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

// SplitTextChunks splits a long text into chunks <= 4000 characters,
// preferring vacancy boundaries ("\n\n") first to avoid splitting job entries mid-description.
func SplitTextChunks(text string) []string {
	const maxChunk = 4000
	if len(text) <= maxChunk {
		return []string{text}
	}

	if strings.Contains(text, "\n\n") {
		paras := strings.Split(text, "\n\n")
		var chunks []string
		var current strings.Builder

		for _, p := range paras {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}

			if len(p) > maxChunk {
				if current.Len() > 0 {
					chunks = append(chunks, current.String())
					current.Reset()
				}
				chunks = append(chunks, splitLines(p, maxChunk)...)
				continue
			}

			if current.Len() > 0 && current.Len()+len(p)+2 > maxChunk {
				chunks = append(chunks, current.String())
				current.Reset()
			}
			if current.Len() > 0 {
				current.WriteString("\n\n")
			}
			current.WriteString(p)
		}
		if current.Len() > 0 {
			chunks = append(chunks, current.String())
		}
		if len(chunks) > 0 {
			return chunks
		}
	}

	return splitLines(text, maxChunk)
}

func splitLines(text string, maxChunk int) []string {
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
	if deliveredHistory == nil {
		deliveredHistory = make(map[string]bool)
	}

	var eligibleJobs []Job
	for _, j := range candidateJobs {
		if !j.IsEligible {
			continue
		}
		if IsJobDelivered(j, deliveredHistory) {
			slog.Info("skipping job already delivered or duplicate in batch", "ads_id", j.AdsID, "title", j.Title, "employer", j.Employer)
			continue
		}
		RecordJobInHistory(j, deliveredHistory)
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

	botToken, chatIDStr := botCredentials(ctx, st)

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

	client := NewTGClientWithBaseURL(botBaseURL, botToken, chatID)
	for i, chunk := range chunks {
		if err := client.Send(digestCtx, chunk); err != nil {
			return len(eligibleJobs), fmt.Errorf("send digest chunk %d: %w", i+1, err)
		}
	}

	_ = st.UpdateDigestStatus(ctx, digestID, "delivered")
	slog.Info("daily digest delivered", "digest_id", digestID, "jobs_count", len(eligibleJobs), "chunks", len(chunks))
	return len(eligibleJobs), nil
}

// botCredentials resolves Telegram bot delivery credentials from store
// settings, falling back to environment variables.
func botCredentials(ctx context.Context, st *Store) (token, chatID string) {
	token, _ = st.GetSetting(ctx, "telegram_token")
	chatID, _ = st.GetSetting(ctx, "telegram_chat_id")
	if token == "" {
		token = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	if chatID == "" {
		chatID = os.Getenv("TELEGRAM_RECIPIENT")
	}
	return token, chatID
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

// RecordJobInHistory registers all identifying keys of a job in the delivered history map.
func RecordJobInHistory(j Job, history map[string]bool) {
	if history == nil {
		return
	}
	if u := j.PrimaryURL(); u != "" {
		history[u] = true
	}
	if j.AdsID != "" {
		history[j.AdsID] = true
	}
	if j.HHID != "" {
		history[j.HHID] = true
		history["hh:"+j.HHID] = true
	}
	for _, u := range j.ExtraURLList() {
		history[u] = true
	}
	tKey := CleanTextKey(j.Title)
	eKey := CleanEmployerKey(j.Employer)
	if tKey != "" && eKey != "" {
		history[tKey+"|"+eKey] = true
	}
}
