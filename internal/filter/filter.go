package filter

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	resumeRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:#резюме|ищу\s+работу|обо\s+мне|открыт\s+к\s+предложениям|ищу\s+проект|в\s+поисках\s+работы|мо[её]\s+резюме)(?:$|[^\p{L}\p{N}])`)
	eventRegex  = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:вебинар|онлайн-митап|бесплатный\s+интенсив|слушайте\s+в\s+подкасте|новый\s+выпуск\s+подкаста|запись\s+эфира|прямой\s+эфир|курс\s+по|обучение\s+с\s+нуля)(?:$|[^\p{L}\p{N}])`)
	// Matches an event-style datetime like "23 июля, 17:00" or "1 августа 11:30":
	// a day + Russian month name followed by a clock time within the same line.
	eventDatetimeRegex = regexp.MustCompile(`(?i)\d{1,2}\s+(?:январ[ья]|феврал[ья]|март[а]|апрел[ья]|ма[йя]|июн[ья]|июл[ья]|август[а]?|сентябр[ья]|октябр[ья]|ноябр[ья]|декабр[ья])[^\n]{0,40}?(?:в\s+)?(?:[01]?\d|2[0-3]):[0-5]\d`)
	spamRegex          = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:airdrop|криптовалют|криптобиржа|казино|ставки\s+на\s+спорт|пассивный\s+доход|заработок\s+в\s+интернете|выплаты\s+каждый\s+день)(?:$|[^\p{L}\p{N}])`)

	salaryRegex = regexp.MustCompile(`(?i)(?:от|до|\$|€|₽)?\s*(\d[\d\s]{2,})\s*(?:до|-|–|—)?\s*(\d[\d\s]{2,})?\s*(?:руб(?:лей)?|₽|rur|usd|\$|eur|€|к|k)(?:$|[^\p{L}\p{N}])`)

	remoteRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:удаленк[аеоу]|удаленно|remote|дистанционн(?:о|ый|ая))(?:$|[^\p{L}\p{N}])`)
	hybridRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:гибрид|гибридный|hybrid)(?:$|[^\p{L}\p{N}])`)
	officeRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:офис|office|в\s+офисе|офисный)(?:$|[^\p{L}\p{N}])`)
)

// ShouldDrop deterministically evaluates whether a raw posting is spam, resume, or junk.
func ShouldDrop(text string) (bool, string) {
	trimmed := strings.TrimSpace(text)
	if len([]rune(trimmed)) < 30 {
		return true, "short"
	}

	if resumeRegex.MatchString(trimmed) {
		return true, "resume"
	}

	if eventRegex.MatchString(trimmed) {
		return true, "event"
	}

	if eventDatetimeRegex.MatchString(trimmed) {
		return true, "event"
	}

	if spamRegex.MatchString(trimmed) {
		return true, "spam"
	}

	return false, ""
}

// ExtractSalaryHeuristic parses salary ranges from Russian text.
func ExtractSalaryHeuristic(text string) string {
	matches := salaryRegex.FindStringSubmatch(text)
	if len(matches) > 0 {
		return strings.TrimSpace(matches[0])
	}
	return ""
}

// ExtractWorkModeHeuristic determines work mode keywords: "remote", "hybrid", "office", or "".
func ExtractWorkModeHeuristic(text string) string {
	switch {
	case remoteRegex.MatchString(text):
		return "remote"
	case hybridRegex.MatchString(text):
		return "hybrid"
	case officeRegex.MatchString(text):
		return "office"
	default:
		return ""
	}
}

// FormatSalaryString standardizes structured min/max amounts into a readable string.
func FormatSalaryString(fromAmount, toAmount int, currency string) string {
	if currency == "" {
		currency = "₽"
	}
	switch strings.ToUpper(currency) {
	case "RUR", "RUB":
		currency = "₽"
	case "USD":
		currency = "$"
	case "EUR":
		currency = "€"
	}

	if fromAmount > 0 && toAmount > 0 {
		return fmt.Sprintf("%d – %d %s", fromAmount, toAmount, currency)
	}
	if fromAmount > 0 {
		return fmt.Sprintf("от %d %s", fromAmount, currency)
	}
	if toAmount > 0 {
		return fmt.Sprintf("до %d %s", toAmount, currency)
	}
	return ""
}
