package digest

import (
	"bytes"
	"cmp"
	"fmt"
	"html"
	"log/slog"
	"slices"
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

// LinkItem represents a named hyperlink in the digest.
type LinkItem struct {
	Label string
	URL   string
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
	SourceTGURL      string
	ExtraLinks       []LinkItem
	Score            int
}

// DefaultDigestTemplate is the built-in Go template for rendering Telegram HTML digests.
const DefaultDigestTemplate = `{{- if .Items }}
{{- range .Items }}
<b><a href="{{ .OriginURL }}">{{ .Title }} ({{ .Score }}%)</a></b>{{ range .ExtraLinks }} (<a href="{{ .URL }}">{{ .Label }}</a>){{ end }}{{ if .SourceTGURL }} (<a href="{{ .SourceTGURL }}">TG</a>){{ end }}{{ if .Employer }} · {{ .Employer }}{{ end }}{{ if .WorkMode }} · {{ .WorkMode }}{{ end }}{{ if .Salary }} · {{ .Salary }}{{ end }}
{{ if .FitReason }}<i>{{ .FitReason }}</i>{{ end }}

{{- end }}
{{- else }}
Нет подходящих вакансий (с оценкой 70%+).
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

// FormatChunks renders scored jobs split into Telegram-compliant messages (each <= 3900 runes).
func FormatChunks(jobs []rank.ScoredJob) []string {
	if len(jobs) == 0 {
		return []string{"Нет подходящих вакансий (с оценкой 70%+)."}
	}

	tmpl := template.Must(template.New("item").Parse(`<b><a href="{{ .OriginURL }}">{{ .Title }} ({{ .Score }}%)</a></b>{{ range .ExtraLinks }} (<a href="{{ .URL }}">{{ .Label }}</a>){{ end }}{{ if .SourceTGURL }} (<a href="{{ .SourceTGURL }}">TG</a>){{ end }}{{ if .Employer }} · {{ .Employer }}{{ end }}{{ if .WorkMode }} · {{ .WorkMode }}{{ end }}{{ if .Salary }} · {{ .Salary }}{{ end }}{{ if .FitReason }}
<i>{{ .FitReason }}</i>{{ end }}`))

	var chunks []string
	var cur strings.Builder

	for _, j := range jobs {
		item := ToDigestItem(j)
		var buf bytes.Buffer
		_ = tmpl.Execute(&buf, item)
		card := strings.TrimSpace(buf.String())

		if cur.Len() > 0 && len([]rune(cur.String()))+len([]rune(card))+2 > 3900 {
			chunks = append(chunks, strings.TrimSpace(cur.String()))
			cur.Reset()
		}

		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(card)
	}

	if cur.Len() > 0 {
		chunks = append(chunks, strings.TrimSpace(cur.String()))
	}

	return chunks
}

// SplitTextChunks splits a preformatted digest text into message chunks of <= 3900 runes.
func SplitTextChunks(text string) []string {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return []string{"Нет подходящих вакансий (с оценкой 70%+)."}
	}
	cards := strings.Split(clean, "\n\n")
	var chunks []string
	var cur strings.Builder

	for _, card := range cards {
		card = strings.TrimSpace(card)
		if card == "" {
			continue
		}
		if cur.Len() > 0 && len([]rune(cur.String()))+len([]rune(card))+2 > 3900 {
			chunks = append(chunks, strings.TrimSpace(cur.String()))
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(card)
	}

	if cur.Len() > 0 {
		chunks = append(chunks, strings.TrimSpace(cur.String()))
	}
	if len(chunks) == 0 {
		return []string{clean}
	}
	return chunks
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

	sourceTGURL := j.SourceTGURL
	if sourceTGURL == "" {
		sourceTGURL = j.Job.SecondaryTGURL()
	}

	originURL := j.OriginURL
	if originURL == "" {
		originURL = j.Job.PrimaryURL()
	}

	var extraLinks []LinkItem
	tgCount := 1
	if sourceTGURL != "" {
		tgCount = 2
	}
	for _, u := range j.Job.ExtraURLList() {
		if u == originURL || u == sourceTGURL {
			continue
		}
		label := "Link"
		if strings.Contains(u, "hh.ru") {
			label = "HH"
		} else if strings.Contains(u, "t.me") {
			if tgCount == 1 && sourceTGURL == "" {
				label = "TG"
			} else {
				label = fmt.Sprintf("TG%d", tgCount)
			}
			tgCount++
		}
		extraLinks = append(extraLinks, LinkItem{
			Label: label,
			URL:   u,
		})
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
		OriginURL:        originURL,
		SourceTGURL:      sourceTGURL,
		ExtraLinks:       extraLinks,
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
		scored = append(scored, rank.ScoredJob{
			Job:         j,
			Score:       scoreVal,
			FitReason:   j.FitReason,
			OriginURL:   j.PrimaryURL(),
			SourceTGURL: j.SecondaryTGURL(),
		})
	}
	slices.SortFunc(scored, func(a, b rank.ScoredJob) int {
		return cmp.Compare(b.Score, a.Score)
	})
	return scored
}

// FormatHTMLDocument wraps digest content in a clean, standalone styled HTML document for browser viewing.
func FormatHTMLDocument(title, bodyHTML string) string {
	if title == "" {
		title = "Jobstack Digest"
	}
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="ru">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>%s</title>
  <style>
    body {
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
      max-width: 820px;
      margin: 40px auto;
      padding: 0 20px;
      line-height: 1.6;
      color: #1f2937;
      background: #f9fafb;
    }
    h1 {
      font-size: 1.4rem;
      border-bottom: 2px solid #e5e7eb;
      padding-bottom: 12px;
      margin-bottom: 24px;
      color: #111827;
    }
    .digest-content {
      background: #ffffff;
      padding: 24px;
      border-radius: 8px;
      box-shadow: 0 1px 3px rgba(0, 0, 0, 0.08);
      white-space: pre-wrap;
      word-break: break-word;
      font-size: 15px;
    }
    a {
      color: #2563eb;
      text-decoration: none;
    }
    a:hover {
      text-decoration: underline;
    }
    b {
      font-weight: 600;
    }
    i {
      color: #4b5563;
    }
  </style>
</head>
<body>
  <h1>%s</h1>
  <div class="digest-content">%s</div>
</body>
</html>
`, html.EscapeString(title), html.EscapeString(title), bodyHTML)
}
