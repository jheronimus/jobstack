package digest

import (
	"fmt"
	"strings"

	"jobstack/internal/classifier"
)

// EscapeMarkdownV2 escapes Telegram MarkdownV2 reserved characters.
func EscapeMarkdownV2(text string) string {
	specialChars := []string{
		"\\", "_", "*", "[", "]", "(", ")", "~", "`", ">", "#", "+", "-", "=", "|", "{", "}", ".", "!", "$",
	}

	res := text
	for _, ch := range specialChars {
		res = strings.ReplaceAll(res, ch, "\\"+ch)
	}
	return res
}

// Format renders scored jobs into a deterministic Telegram digest according to docs/adr/DIGEST.md.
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

	// Try rendering with all jobs, iteratively trimming lowest-priority if > 4096 chars
	totalJobs := len(jobs)
	omittedCount := 0

	for {
		rendered := renderSections(recommended, consider, fallback, omittedCount)
		if len([]rune(rendered)) <= 4096 || (len(recommended) == 0 && len(consider) == 0 && len(fallback) == 0) {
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

	sb.WriteString("*Рекомендую*\n")
	if len(rec) > 0 {
		for _, j := range rec {
			sb.WriteString(renderJobEntry(j))
			sb.WriteString("\n")
		}
	} else {
		sb.WriteString("Нет подходящих вакансий.\n\n")
	}

	sb.WriteString("*Можно рассмотреть*\n")
	if len(con) > 0 {
		for _, j := range con {
			sb.WriteString(renderJobEntry(j))
			sb.WriteString("\n")
		}
	} else {
		sb.WriteString("Нет подходящих вакансий.\n\n")
	}

	sb.WriteString("*На всякий случай*\n")
	if len(fal) > 0 {
		for _, j := range fal {
			sb.WriteString(renderJobEntry(j))
			sb.WriteString("\n")
		}
	} else {
		sb.WriteString("Нет подходящих вакансий.\n\n")
	}

	if omitted > 0 {
		sb.WriteString(fmt.Sprintf("_\n... и еще %d вакансий в веб-интерфейсе_\n", omitted))
	}

	return strings.TrimSpace(sb.String())
}

func renderJobEntry(j classifier.ScoredJob) string {
	var parts []string

	header := j.Job.Title
	if j.Job.Employer != "" {
		header += " в " + j.Job.Employer
	}
	if j.Job.WorkMode != "" {
		header += ", " + j.Job.WorkMode
	}
	if j.Job.Salary != "" {
		header += ", " + j.Job.Salary
	}
	parts = append(parts, header)

	if j.Job.Body != "" {
		bodyLines := strings.Split(j.Job.Body, "\n")
		var bullets []string
		for _, line := range bodyLines {
			line = strings.TrimSpace(line)
			if line != "" {
				if !strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "•") {
					line = "- " + line
				}
				bullets = append(bullets, line)
			}
		}
		if len(bullets) > 0 {
			parts = append(parts, strings.Join(bullets, "\n"))
		}
	}

	if j.FitReason != "" {
		parts = append(parts, "_"+j.FitReason+"_")
	}

	if j.OriginURL != "" {
		parts = append(parts, j.OriginURL)
	}

	return strings.Join(parts, "\n\n") + "\n"
}
