package digest

import (
	"fmt"
	"html"
	"strings"

	"jobstack/internal/classifier"
)

// Format renders scored jobs into a deterministic Telegram HTML digest according to docs/adr/DIGEST.md.
func Format(jobs []classifier.ScoredJob, customTemplate string) string {
	var (
		recommended []classifier.ScoredJob
		consider    []classifier.ScoredJob
		fallback    []classifier.ScoredJob
	)

	for _, j := range jobs {
		switch j.Tier {
		case classifier.TierRecommended:
			recommended = append(recommended, j)
		case classifier.TierConsider:
			consider = append(consider, j)
		case classifier.TierFallback:
			fallback = append(fallback, j)
		}
	}

	// Try rendering with all jobs, iteratively trimming lowest-priority if > 4000 chars
	totalJobs := len(jobs)
	omittedCount := 0

	for {
		rendered := renderSections(recommended, consider, fallback, omittedCount)
		if len([]rune(rendered)) <= 4000 || (len(recommended) == 0 && len(consider) == 0 && len(fallback) == 0) {
			return rendered
		}

		// Trim one job from lowest tier available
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

func renderSections(rec, con, fal []classifier.ScoredJob, omitted int) string {
	var sb strings.Builder

	sb.WriteString("<b>Рекомендую</b>\n\n")
	if len(rec) > 0 {
		for i, j := range rec {
			sb.WriteString(renderJobEntry(j))
			if i < len(rec)-1 {
				sb.WriteString("\n\n")
			}
		}
		sb.WriteString("\n\n")
	} else {
		sb.WriteString("Нет подходящих вакансий.\n\n")
	}

	sb.WriteString("<b>Можно рассмотреть</b>\n\n")
	if len(con) > 0 {
		for i, j := range con {
			sb.WriteString(renderJobEntry(j))
			if i < len(con)-1 {
				sb.WriteString("\n\n")
			}
		}
		sb.WriteString("\n\n")
	} else {
		sb.WriteString("Нет подходящих вакансий.\n\n")
	}

	sb.WriteString("<b>На всякий случай</b>\n\n")
	if len(fal) > 0 {
		for i, j := range fal {
			sb.WriteString(renderJobEntry(j))
			if i < len(fal)-1 {
				sb.WriteString("\n\n")
			}
		}
		sb.WriteString("\n")
	} else {
		sb.WriteString("Нет подходящих вакансий.\n")
	}

	if omitted > 0 {
		sb.WriteString(fmt.Sprintf("\n<i>... и еще %d вакансий в веб-интерфейсе</i>\n", omitted))
	}

	return strings.TrimSpace(sb.String())
}

func renderJobEntry(j classifier.ScoredJob) string {
	var parts []string

	titleEscaped := html.EscapeString(j.Job.Title)
	if titleEscaped == "" {
		titleEscaped = "Вакансия"
	}
	header := fmt.Sprintf("<b>%s</b>", titleEscaped)

	if j.Job.Employer != "" {
		header += " в " + html.EscapeString(j.Job.Employer)
	}
	if j.Job.WorkMode != "" {
		header += ", " + html.EscapeString(j.Job.WorkMode)
	}
	if j.Job.Salary != "" {
		header += ", " + html.EscapeString(j.Job.Salary)
	}
	parts = append(parts, header)

	if j.Job.Body != "" {
		bodyLines := strings.Split(j.Job.Body, "\n")
		var bullets []string
		for _, line := range bodyLines {
			line = strings.TrimSpace(line)
			if line != "" {
				line = strings.TrimPrefix(line, "-")
				line = strings.TrimPrefix(line, "•")
				line = strings.TrimSpace(line)
				if line != "" {
					bullets = append(bullets, "• "+html.EscapeString(line))
				}
			}
		}
		if len(bullets) > 0 {
			parts = append(parts, strings.Join(bullets, "\n"))
		}
	}

	if j.FitReason != "" {
		parts = append(parts, fmt.Sprintf("<i>%s</i>", html.EscapeString(j.FitReason)))
	}

	if j.OriginURL != "" {
		parts = append(parts, fmt.Sprintf("🔗 <a href=\"%s\">%s</a>", j.OriginURL, j.OriginURL))
	}

	return strings.Join(parts, "\n\n")
}
