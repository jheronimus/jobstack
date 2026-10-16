package clean

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	resumeRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:#резюме|ищу\s+работу|обо\s+мне|открыт\s+к\s+предложениям|ищу\s+проект|в\s+поисках\s+работы|мо[её]\s+резюме)(?:$|[^\p{L}\p{N}])`)
	eventRegex  = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:вебинар|онлайн-митап|бесплатный\s+интенсив|слушайте\s+в\s+подкасте|новый\s+выпуск\s+подкаста|запись\s+эфира|прямой\s+эфир|курс\s+по|обучение\s+с\s+нуля)(?:$|[^\p{L}\p{N}])`)
	eventDatetimeRegex = regexp.MustCompile(`(?i)\d{1,2}\s+(?:январ[ья]|феврал[ья]|март[а]|апрел[ья]|ма[йя]|июн[ья]|июл[ья]|август[а]?|сентябр[ья]|октябр[ья]|ноябр[ья]|декабр[ья])[^\n]{0,40}?(?:в\s+)?(?:[01]?\d|2[0-3]):[0-5]\d`)
	spamRegex          = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:airdrop|криптовалют|криптобиржа|казино|ставки\s+на\s+спорт|пассивный\s+доход|заработок\s+в\s+интернете|выплаты\s+каждый\s+день)(?:$|[^\p{L}\p{N}])`)

	salaryRegex = regexp.MustCompile(`(?i)(?:от|до|\$|€|₽)?\s*(\d[\d\s]{2,})\s*(?:до|-|–|—)?\s*(\d[\d\s]{2,})?\s*(?:руб(?:лей)?|₽|rur|usd|\$|eur|€|к|k)(?:$|[^\p{L}\p{N}])`)

	remoteRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:удаленк[аеоу]|удаленно|remote|дистанционн(?:о|ый|ая))(?:$|[^\p{L}\p{N}])`)
	hybridRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:гибрид|гибридный|hybrid)(?:$|[^\p{L}\p{N}])`)
	officeRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:офис|office|в\s+офисе|офисный)(?:$|[^\p{L}\p{N}])`)

	tgPostLinkRegex = regexp.MustCompile(`(?i)https?://t\.me/(?:c/)?([a-zA-Z0-9_+]+)/(\d+)`)
	urlRegex        = regexp.MustCompile(`https?://[^\s<>"'{}|\\^` + "`" + `]+`)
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

// TGPostRef represents a parsed Telegram internal post link.
type TGPostRef struct {
	Channel string
	MsgID   string
	URL     string
}

// FindTelegramPostLinks extracts internal Telegram message links from text.
func FindTelegramPostLinks(text string) []TGPostRef {
	matches := tgPostLinkRegex.FindAllStringSubmatch(text, -1)
	var refs []TGPostRef
	seen := make(map[string]bool)
	for _, m := range matches {
		if len(m) >= 3 {
			key := fmt.Sprintf("%s/%s", m[1], m[2])
			if !seen[key] {
				seen[key] = true
				refs = append(refs, TGPostRef{
					Channel: m[1],
					MsgID:   m[2],
					URL:     m[0],
				})
			}
		}
	}
	return refs
}

// FindAllURLs extracts all HTTP/HTTPS links from text.
func FindAllURLs(text string) []string {
	return urlRegex.FindAllString(text, -1)
}

// FindExternalURLs returns all URLs that do not point to Telegram (t.me).
func FindExternalURLs(text string) []string {
	var ext []string
	for _, u := range FindAllURLs(text) {
		if !strings.Contains(u, "t.me/") {
			ext = append(ext, u)
		}
	}
	return ext
}

// FirstExternalURL returns the first non-Telegram URL found in the text.
func FirstExternalURL(text string) string {
	for _, u := range FindAllURLs(text) {
		if !strings.Contains(u, "t.me/") {
			return u
		}
	}
	return ""
}

// RawItem represents a candidate vacancy item before enrichment and normalization.
type RawItem struct {
	SubIndex int
	Title    string
	Text     string
	URL      string
}

// IsMultiVacancyDigest returns true if the post has 2+ external URLs or 3+ URLs total.
func IsMultiVacancyDigest(text string) bool {
	extURLs := FindExternalURLs(text)
	if len(extURLs) >= 2 {
		return true
	}
	urls := FindAllURLs(text)
	return len(urls) >= 3
}

// IsBareLinkPost returns true if post is short (<120 runes) and contains an external URL.
func IsBareLinkPost(text string) bool {
	trimmed := strings.TrimSpace(text)
	runes := []rune(trimmed)
	if len(runes) > 120 {
		return false
	}
	return FirstExternalURL(trimmed) != ""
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

