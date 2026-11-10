package tg

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	resumeRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:#резюме|ищу\s+работу|обо\s+мне|открыт\s+к\s+предложениям|ищу\s+проект|в\s+поисках\s+работы|мо[её]\s+резюме)(?:$|[^\p{L}\p{N}])`)
	spamRegex   = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:airdrop|криптовалют|криптобиржа|казино|ставки\s+на\s+спорт|пассивный\s+доход|заработок\s+в\s+интернете|выплаты\s+каждый\s+день)(?:$|[^\p{L}\p{N}])`)

	urlRegex        = regexp.MustCompile(`https?://[^\s<>"'{}|\\^` + "`" + `]+`)
	tgPostLinkRegex = regexp.MustCompile(`(?i)https?://t\.me/(?:c/)?([a-zA-Z0-9_+]+)/(\d+)`)

	digestKeywordRegex   = regexp.MustCompile(`(?i)(?:дайджест|подборк[аи]|ваканси[йи]\s+недели|топ-\d+\s+вакансий|свежие\s+вакансии)`)
	numberedVacancyRegex = regexp.MustCompile(`(?m)^\s*(?:[1-9]\.|\d+\))\s+[^\n]+(?:https?://|–|-|—)`)
	vacancyURLRegex      = regexp.MustCompile(`(?i)(?:hh\.ru/vacancy/|careerspace\.app/job/|notion\.site/|tinkoff\.ru/career/|yandex\.ru/jobs/|[a-z0-9_-]+/vacanc(?:y|ies)/)`)

	hiringSignalRegex = regexp.MustCompile(`(?i)(?:` +
		`ваканси[яией]|` +
		`ищ[еи]м|` +
		`кого\s+ищут|` +
		`нанимаем|` +
		`требу[ею]тся|` +
		`в\s+поисках\s+(?:кандидата|человека|специалиста|сотрудника|лида|хеда|продакта|дизайнера|редактора)|` +
		`в\s+команд[уе]\s+(?:нужен|требуется|ищем)|` +
		`отклик(?:нуться|аться|нулись|нулся|и)?|` +
		`отклика(?:йтесь|ться|йся)|` +
		`резюме|` +
		`контакт[ы]?\s+для\s+(?:связи|отклика)|` +
		`писать\s+(?:в\s+лс|в\s+личку|на\s+почту|сюда)|` +
		`пиши(?:те)?\s+(?:в\s+лс|в\s+личку|на)|` +
		`we(?:'re|\s+are)\s+hiring|` +
		`job\s+opening|` +
		`apply\s+(?:here|now|at)|` +
		`send\s+cv|` +
		`(?:send|submit)\s+(?:your\s+)?resume` +
		`)`)

	atsURLRegex = regexp.MustCompile(`(?i)(?:` +
		`hh\.ru/|` +
		`careerspace\.app/|` +
		`remocate\.app/|` +
		`career\.[a-z0-9_-]+\.[a-z]+|` +
		`notion\.site/|` +
		`forms\.gle/|` +
		`docs\.google\.com/forms/|` +
		`huntflow\.ru|` +
		`potok\.io|` +
		`talantix\.ru|` +
		`lever\.co|` +
		`greenhouse\.io|` +
		`breezy\.hr|` +
		`/[a-z0-9_-]+/vacanc(?:y|ies)/|` +
		`/[a-z0-9_-]+/jobs?/` +
		`)`)
)

// HasHiringSignals verifies that the post contains explicit hiring signals, ATS/job board links, or multi-vacancy lists.
func HasHiringSignals(text string) bool {
	if hiringSignalRegex.MatchString(text) {
		return true
	}
	if atsURLRegex.MatchString(text) {
		return true
	}
	if IsMultiVacancyDigest(text) {
		return true
	}
	return false
}

// ShouldDrop deterministically evaluates whether a raw posting is spam, resume, or junk.
// Short posts (<100 characters) are dropped only if they contain no URLs.
// Posts lacking any hiring signals or application methods are dropped as non-vacancies.
func ShouldDrop(text string) (bool, string) {
	trimmed := strings.TrimSpace(text)

	if resumeRegex.MatchString(trimmed) {
		return true, "resume"
	}

	if spamRegex.MatchString(trimmed) {
		return true, "spam"
	}

	if len([]rune(trimmed)) < 100 && len(FindAllURLs(trimmed)) == 0 {
		return true, "short"
	}

	if !HasHiringSignals(trimmed) {
		return true, "no_hiring_signal"
	}

	return false, ""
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

// FirstApplyURL returns the first external non-Telegram URL, or a public Telegram contact URL if no external URL exists.
func FirstApplyURL(text string) string {
	ext := FirstExternalURL(text)
	if ext != "" {
		return ext
	}
	for _, u := range FindAllURLs(text) {
		if strings.Contains(u, "t.me/") && !strings.Contains(u, "t.me/c/") && !strings.Contains(u, "t.me/+") && !strings.Contains(u, "t.me/joinchat/") {
			return u
		}
	}
	return ""
}

// IsMultiVacancyDigest returns true if the post is explicitly a multi-vacancy digest or roundup.
func IsMultiVacancyDigest(text string) bool {
	firstLines := text
	if idx := strings.Index(text, "\n\n"); idx > 0 && idx < 300 {
		firstLines = text[:idx]
	}
	if digestKeywordRegex.MatchString(firstLines) {
		return true
	}

	if len(numberedVacancyRegex.FindAllString(text, -1)) >= 2 {
		return true
	}

	if len(vacancyURLRegex.FindAllString(text, -1)) >= 3 {
		return true
	}

	return false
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
