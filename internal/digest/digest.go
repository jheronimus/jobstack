package digest

import (
	"bytes"
	"html"
	"log/slog"
	"strings"
	"text/template"

	"jobstack/internal/db"
	"jobstack/internal/rank"
)

// DigestViewModel represents the top-level data context passed to the Go template.
type DigestViewModel struct {
	Recommended []DigestItem
	Consider    []DigestItem
	Fallback    []DigestItem
	Omitted     int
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
const DefaultDigestTemplate = `<b>Рекомендую</b>

{{- if .Recommended }}
{{- range .Recommended }}

<b>{{ .Title }}</b>{{ if .Employer }} в {{ .Employer }}{{ end }}{{ if .WorkMode }}, {{ .WorkMode }}{{ end }}{{ if .Salary }}, {{ .Salary }}{{ end }}

{{ range .Responsibilities }}• {{ . }}
{{ end }}
<i>{{ .FitReason }}</i>

🔗 <a href="{{ .OriginURL }}">{{ .OriginURL }}</a>
{{- end }}
{{- else }}
Нет подходящих вакансий.
{{- end }}

<b>Можно рассмотреть</b>

{{- if .Consider }}
{{- range .Consider }}

<b>{{ .Title }}</b>{{ if .Employer }} в {{ .Employer }}{{ end }}{{ if .WorkMode }}, {{ .WorkMode }}{{ end }}{{ if .Salary }}, {{ .Salary }}{{ end }}

{{ range .Responsibilities }}• {{ . }}
{{ end }}
<i>{{ .FitReason }}</i>

🔗 <a href="{{ .OriginURL }}">{{ .OriginURL }}</a>
{{- end }}
{{- else }}
Нет подходящих вакансий.
{{- end }}

<b>На всякий случай</b>

{{- if .Fallback }}
{{- range .Fallback }}

<b>{{ .Title }}</b>{{ if .Employer }} в {{ .Employer }}{{ end }}{{ if .WorkMode }}, {{ .WorkMode }}{{ end }}{{ if .Salary }}, {{ .Salary }}{{ end }}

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

// BuildViewModel separates scored jobs into tier categories for rendering.
func BuildViewModel(jobs []rank.ScoredJob) DigestViewModel {
	var (
		recommended []DigestItem
		consider    []DigestItem
		fallback    []DigestItem
	)

	for _, j := range jobs {
		item := ToDigestItem(j)
		switch j.Tier {
		case rank.TierRecommended:
			recommended = append(recommended, item)
		case rank.TierConsider:
			consider = append(consider, item)
		case rank.TierFallback:
			fallback = append(fallback, item)
		}
	}

	return DigestViewModel{
		Recommended: recommended,
		Consider:    consider,
		Fallback:    fallback,
		Omitted:     0,
	}
}

// FormatFull renders all scored jobs using Go's built-in template engine without character limits.
func FormatFull(jobs []rank.ScoredJob, customTemplate string) string {
	tmplStr := strings.TrimSpace(customTemplate)
	if tmplStr == "" {
		tmplStr = DefaultDigestTemplate
	}

	tmpl, err := template.New("digest").Parse(tmplStr)
	if err != nil {
		slog.Warn("custom digest template syntax error, falling back to default", "error", err)
		tmpl = template.Must(template.New("digest").Parse(DefaultDigestTemplate))
	}

	vm := BuildViewModel(jobs)
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, vm); err != nil {
		slog.Error("template execution failed", "error", err)
		return buf.String()
	}
	return strings.TrimSpace(buf.String())
}

// Format renders scored jobs using Go's built-in template engine with Telegram character limit truncation.
func Format(jobs []rank.ScoredJob, customTemplate string) string {
	tmplStr := strings.TrimSpace(customTemplate)
	if tmplStr == "" {
		tmplStr = DefaultDigestTemplate
	}

	tmpl, err := template.New("digest").Parse(tmplStr)
	if err != nil {
		slog.Warn("custom digest template syntax error, falling back to default", "error", err)
		tmpl = template.Must(template.New("digest").Parse(DefaultDigestTemplate))
	}

	vm := BuildViewModel(jobs)
	recommended := vm.Recommended
	consider := vm.Consider
	fallback := vm.Fallback

	totalJobs := len(jobs)
	omittedCount := 0

	for {
		curVM := DigestViewModel{
			Recommended: recommended,
			Consider:    consider,
			Fallback:    fallback,
			Omitted:     omittedCount,
		}

		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, curVM); err != nil {
			slog.Error("template execution failed", "error", err)
			return buf.String()
		}

		rendered := strings.TrimSpace(buf.String())
		if len([]rune(rendered)) <= 4000 || (len(recommended) == 0 && len(consider) == 0 && len(fallback) == 0) {
			return rendered
		}

		// Trim lowest priority job to respect character limits
		if len(fallback) > 0 {
			fallback = fallback[:len(fallback)-1]
		} else if len(consider) > 0 {
			consider = consider[:len(consider)-1]
		} else if len(recommended) > 0 {
			recommended = recommended[:len(recommended)-1]
		}
		omittedCount = totalJobs - (len(recommended) + len(consider) + len(fallback))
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
	return scored
}
