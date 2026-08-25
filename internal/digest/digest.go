package digest

import (
	"bytes"
	"html"
	"log/slog"
	"sort"
	"strings"
	"text/template"

	"jobstack/internal/db"
	"jobstack/internal/rank"
)

// DigestViewModel represents the top-level data context passed to the Go template.
type DigestViewModel struct {
	Items   []DigestItem
	Omitted int
}

// DigestItem represents a single formatted job entry in the template.
type DigestItem struct {
	AdsID            string
	Title            string
	Employer         string
	WorkMode         string
	Salary           string
	Responsibilities []string
	FitReason        string
	Concerns         string
	OriginURL        string
	Score            int
}

// DefaultDigestTemplate is the built-in Go template for rendering Telegram HTML digests.
const DefaultDigestTemplate = `{{- if .Items }}
{{- range .Items }}

<b>{{ .Title }} ({{ .Score }}%)</b>{{ if .Employer }} в {{ .Employer }}{{ end }}{{ if .WorkMode }}, {{ .WorkMode }}{{ end }}{{ if .Salary }}, {{ .Salary }}{{ end }}

{{ range .Responsibilities }}• {{ . }}
{{ end }}
<i>{{ .FitReason }}</i>

🔗 <a href="{{ .OriginURL }}">{{ .OriginURL }}</a>
{{- end }}
{{- else }}
Нет подходящих вакансий.
{{- end }}
{{- if .Omitted }}

<i>... и еще {{ .Omitted }} вакансий в веб-интерфейсе</i>
{{- end }}
`

// BuildViewModel converts scored jobs into DigestItems for template rendering.
func BuildViewModel(jobs []rank.ScoredJob) DigestViewModel {
	var items []DigestItem
	for _, j := range jobs {
		items = append(items, ToDigestItem(j))
	}

	return DigestViewModel{
		Items:   items,
		Omitted: 0,
	}
}

// FormatFull renders all scored jobs using Go's built-in template engine without character limits.
func FormatFull(jobs []rank.ScoredJob) string {
	tmpl := template.Must(template.New("digest").Parse(DefaultDigestTemplate))

	vm := BuildViewModel(jobs)
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, vm); err != nil {
		slog.Error("template execution failed", "error", err)
		return buf.String()
	}
	return strings.TrimSpace(buf.String())
}

// Format renders scored jobs using Go's built-in template engine with Telegram character limit truncation.
func Format(jobs []rank.ScoredJob) string {
	tmpl := template.Must(template.New("digest").Parse(DefaultDigestTemplate))

	items := make([]DigestItem, len(jobs))
	for i, j := range jobs {
		items[i] = ToDigestItem(j)
	}

	totalJobs := len(jobs)
	omittedCount := 0

	for {
		curVM := DigestViewModel{
			Items:   items,
			Omitted: omittedCount,
		}

		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, curVM); err != nil {
			slog.Error("template execution failed", "error", err)
			return buf.String()
		}

		rendered := strings.TrimSpace(buf.String())
		if len([]rune(rendered)) <= 4000 || len(items) == 0 {
			return rendered
		}

		// Trim lowest priority job (last in sorted slice) to respect character limits
		items = items[:len(items)-1]
		omittedCount = totalJobs - len(items)
	}
}

// ToDigestItem converts a single scored job into a template-friendly DigestItem.
func ToDigestItem(j rank.ScoredJob) DigestItem {
	title := html.EscapeString(j.Job.Title)
	if title == "" {
		title = "Вакансия"
	}

	var bullets []string
	if j.Job.Body != "" {
		for _, line := range strings.Split(j.Job.Body, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				line = strings.TrimPrefix(line, "-")
				line = strings.TrimPrefix(line, "•")
				line = strings.TrimSpace(line)
				if line != "" {
					bullets = append(bullets, html.EscapeString(line))
				}
			}
		}
	}

	return DigestItem{
		AdsID:            j.Job.AdsID,
		Title:            title,
		Employer:         html.EscapeString(j.Job.Employer),
		WorkMode:         html.EscapeString(j.Job.WorkMode),
		Salary:           html.EscapeString(j.Job.Salary),
		Responsibilities: bullets,
		FitReason:        html.EscapeString(j.FitReason),
		Concerns:         html.EscapeString(j.Concerns),
		OriginURL:        j.OriginURL,
		Score:            j.Score,
	}
}

// JobsToScoredJobs converts normalized database jobs into ScoredJobs for digest rendering.
func JobsToScoredJobs(jobs []db.Job) []rank.ScoredJob {
	var scored []rank.ScoredJob
	for _, j := range jobs {
		scoreVal := 0
		if j.Score != nil {
			scoreVal = *j.Score
		}
		tierVal := j.Tier
		if tierVal == "" {
			tierVal = rank.TierConsider
		}
		scored = append(scored, rank.ScoredJob{
			Job:       j,
			Score:     scoreVal,
			Tier:      tierVal,
			FitReason: j.FitReason,
			OriginURL: rank.BuildOriginURL(j.AdsID),
		})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].Score > scored[j].Score
	})
	return scored
}
