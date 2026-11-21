package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var companyPrefixRegex = regexp.MustCompile(`^(?:ооо|зао|пао|ао|ип|группа|компания)\s+`)

// RawAd represents an unnormalized ad payload stored in the ads table.
type RawAd struct {
	ID          string     `json:"id"`
	Fingerprint string     `json:"fingerprint"`
	Source      string     `json:"source"`
	HHID        string     `json:"hh_id,omitempty"`
	TGID        string     `json:"tg_id,omitempty"`
	Category    string     `json:"category"`
	Payload     string     `json:"payload"`
	PublishedAt time.Time  `json:"published_at"`
	ProcessedAt *time.Time `json:"processed_at,omitempty"`
}

// FormatTGURL converts a tg_id (e.g. "-100123456789:451" or "channel:451") into a web link.
func FormatTGURL(tgID string) string {
	if tgID == "" {
		return ""
	}
	if idx := strings.Index(tgID, "#"); idx != -1 {
		tgID = tgID[:idx]
	}
	parts := strings.Split(tgID, ":")
	if len(parts) == 2 {
		ch := parts[0]
		msg := parts[1]
		if after, ok := strings.CutPrefix(ch, "-100"); ok {
			return fmt.Sprintf("https://t.me/c/%s/%s", after, msg)
		}
		if after, ok := strings.CutPrefix(ch, "-"); ok {
			return fmt.Sprintf("https://t.me/c/%s/%s", after, msg)
		}
		if _, err := strconv.ParseInt(ch, 10, 64); err == nil {
			return fmt.Sprintf("https://t.me/c/%s/%s", ch, msg)
		}
		return fmt.Sprintf("https://t.me/%s/%s", strings.TrimPrefix(ch, "@"), msg)
	}
	return ""
}

// FormatHHURL converts an hh_id into a canonical HeadHunter vacancy link.
func FormatHHURL(hhID string) string {
	if hhID == "" {
		return ""
	}
	return fmt.Sprintf("https://hh.ru/vacancy/%s", hhID)
}

// OriginURL returns the web URL to the original posting.
func (a *RawAd) OriginURL(channelUsername string) string {
	if a.HHID != "" {
		return FormatHHURL(a.HHID)
	}
	if a.TGID != "" {
		if channelUsername != "" {
			parts := strings.Split(a.TGID, ":")
			if len(parts) == 2 {
				return fmt.Sprintf("https://t.me/%s/%s", strings.TrimPrefix(channelUsername, "@"), parts[1])
			}
		}
		return FormatTGURL(a.TGID)
	}
	if after, ok := strings.CutPrefix(a.ID, "hh:"); ok {
		return FormatHHURL(after)
	}
	if after, ok := strings.CutPrefix(a.ID, "tg:"); ok {
		return FormatTGURL(after)
	}
	return ""
}

// Job represents a normalized job vacancy stored in the jobs table.
type Job struct {
	AdsID         string     `json:"ads_id"`
	Title         string     `json:"title"`
	Employer      string     `json:"employer"`
	Location      string     `json:"location,omitempty"`
	WorkMode      string     `json:"work_mode,omitempty"`
	Country       string     `json:"country,omitempty"`
	Town          string     `json:"town,omitempty"`
	Salary        string     `json:"salary,omitempty"`
	Body          string     `json:"body"`
	ExtraURLs     string     `json:"extra_urls,omitempty"`
	FitReason     string     `json:"fit_reason,omitempty"`
	IsTargetRole  bool       `json:"is_target_role"`
	IsEngineering bool       `json:"is_engineering"`
	IsEntryLevel  bool       `json:"is_entry_level"`
	IsEligible    bool       `json:"is_eligible"`
	EvaluatedAt   *time.Time `json:"evaluated_at,omitempty"`
	HHID          string     `json:"hh_id,omitempty"`
	TGID          string     `json:"tg_id,omitempty"`
	Source        string     `json:"source,omitempty"`
}

// ExtraURLList returns cleaned slice of secondary/duplicate URLs associated with this job.
func (j *Job) ExtraURLList() []string {
	if strings.TrimSpace(j.ExtraURLs) == "" {
		return nil
	}
	var res []string
	for u := range strings.SplitSeq(j.ExtraURLs, ",") {
		u = strings.TrimSpace(u)
		if u != "" {
			res = append(res, u)
		}
	}
	return res
}

// PrimaryURL returns the main web link for the job.
func (j *Job) PrimaryURL() string {
	if j.HHID != "" {
		return FormatHHURL(j.HHID)
	}
	if j.TGID != "" {
		return FormatTGURL(j.TGID)
	}
	if after, ok := strings.CutPrefix(j.AdsID, "hh:"); ok {
		return FormatHHURL(after)
	}
	if after, ok := strings.CutPrefix(j.AdsID, "tg:"); ok {
		return FormatTGURL(after)
	}
	return ""
}

// SecondaryTGURL returns auxiliary Telegram post link if a vacancy originated from TG with an HH link.
func (j *Job) SecondaryTGURL() string {
	if j.HHID != "" && j.TGID != "" {
		return FormatTGURL(j.TGID)
	}
	return ""
}

// JobEval represents classification and location evaluation results for a job.
type JobEval struct {
	AdsID         string    `json:"ads_id"`
	IsTargetRole  bool      `json:"is_target_role"`
	IsEngineering bool      `json:"is_engineering"`
	IsEntryLevel  bool      `json:"is_entry_level"`
	Country       string    `json:"country"`
	Town          string    `json:"town"`
	WorkMode      string    `json:"work_mode"`
	IsEligible    bool      `json:"is_eligible"`
	FitReason     string    `json:"fit_reason"`
	EvaluatedAt   time.Time `json:"evaluated_at"`
}

// IsRussia returns true if the country string refers to the Russian Federation.
func IsRussia(country string) bool {
	c := strings.ToLower(strings.TrimSpace(country))
	c = strings.Trim(c, ".,:;\"'")
	switch c {
	case "россия", "рф", "российская федерация", "russia", "russian federation", "ru":
		return true
	}
	return strings.Contains(c, "росси") || strings.Contains(c, "russia")
}

// IsMoscow returns true if the town string refers to Moscow.
func IsMoscow(town string) bool {
	t := strings.ToLower(strings.TrimSpace(town))
	t = strings.Trim(t, ".,:;\"'")
	switch t {
	case "москва", "moscow", "мск", "г. москва", "город москва":
		return true
	}
	return strings.Contains(t, "москв") || strings.Contains(t, "moscow")
}

// NormalizeWorkMode standardizes work mode strings into remote, hybrid, or on-site.
func NormalizeWorkMode(mode string) string {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch {
	case strings.Contains(m, "remot") || strings.Contains(m, "удален") || strings.Contains(m, "дистанцион"):
		return "remote"
	case strings.Contains(m, "hybr") || strings.Contains(m, "гибрид"):
		return "hybrid"
	case strings.Contains(m, "office") || strings.Contains(m, "офис") || strings.Contains(m, "on-site") || strings.Contains(m, "onsite"):
		return "on-site"
	default:
		return m
	}
}

// IsEligibleLocation applies the geographic constraint:
// - Non-Russia -> dropped (false)
// - Russia:
//   - remote -> allowed (true)
//   - Moscow -> allowed (true for any work mode)
//   - other town -> dropped if on-site or hybrid (false)
func IsEligibleLocation(country, town, workMode string) bool {
	normMode := NormalizeWorkMode(workMode)

	// If country is explicitly not Russia, drop
	if country != "" && !IsRussia(country) {
		return false
	}

	// If country is Russia (or omitted/inferred via Russian town):
	if country != "" && IsRussia(country) {
		if normMode == "remote" {
			return true
		}
		if IsMoscow(town) {
			return true
		}
		return false
	}

	// Fallback when country was empty/unspecified:
	if normMode == "remote" {
		return true
	}
	if IsMoscow(town) {
		return true
	}
	return false
}

// Digest represents a delivered Telegram digest history record.
type Digest struct {
	ID         int64     `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	DigestText string    `json:"digest_text"`
	Status     string    `json:"status"`
}

// ScheduleItem represents an automated background task schedule.
type ScheduleItem struct {
	TaskName   string     `json:"task_name"`
	LastRunAt  *time.Time `json:"last_run_at,omitempty"`
	LastStatus string     `json:"last_status,omitempty"`
	LastResult string     `json:"last_result,omitempty"`
	LastCount  int        `json:"last_count,omitempty"`
	IsEnabled  bool       `json:"is_enabled"`
}

// CleanTextKey normalizes text by lowercasing, stripping punctuation, and normalizing spaces.
func CleanTextKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteRune(' ')
		}
	}
	words := strings.Fields(b.String())
	return strings.Join(words, " ")
}

// MatchTitles checks if two job titles match after standard and space-collapsed normalization.
func MatchTitles(t1, t2 string) bool {
	c1 := CleanTextKey(t1)
	c2 := CleanTextKey(t2)
	if c1 == "" || c2 == "" {
		return false
	}
	if c1 == c2 {
		return true
	}
	return strings.ReplaceAll(c1, " ", "") == strings.ReplaceAll(c2, " ", "")
}

// CleanEmployerKey standardizes company names by dropping legal prefixes.
func CleanEmployerKey(s string) string {
	cleaned := CleanTextKey(s)
	cleaned = companyPrefixRegex.ReplaceAllString(cleaned, "")
	return strings.TrimSpace(cleaned)
}

// MatchEmployers checks if two employer names point to the same entity.
func MatchEmployers(e1, e2 string) bool {
	if e1 == "" && e2 == "" {
		return true
	}
	if e1 == "" || e2 == "" {
		return false
	}
	if e1 == e2 {
		return true
	}
	c1 := strings.ReplaceAll(e1, " ", "")
	c2 := strings.ReplaceAll(e2, " ", "")
	if c1 == c2 {
		return true
	}
	if len(c1) >= 4 && len(c2) >= 4 {
		if strings.Contains(c1, c2) || strings.Contains(c2, c1) {
			return true
		}
		if strings.TrimSuffix(c1, "а") == strings.TrimSuffix(c2, "а") {
			return true
		}
	}
	return false
}
