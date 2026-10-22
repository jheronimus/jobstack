package model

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

// FormatTGURL converts a tg_id (e.g. "-100123456789:451", "100123456:501", or "channel:451") into a web link.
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
		if strings.HasPrefix(ch, "-100") {
			return fmt.Sprintf("https://t.me/c/%s/%s", strings.TrimPrefix(ch, "-100"), msg)
		}
		if strings.HasPrefix(ch, "-") {
			return fmt.Sprintf("https://t.me/c/%s/%s", strings.TrimPrefix(ch, "-"), msg)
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
	if strings.HasPrefix(a.ID, "hh:") {
		return FormatHHURL(strings.TrimPrefix(a.ID, "hh:"))
	}
	if strings.HasPrefix(a.ID, "tg:") {
		return FormatTGURL(strings.TrimPrefix(a.ID, "tg:"))
	}
	return ""
}

// Job represents a normalized job vacancy stored in the jobs table.
type Job struct {
	AdsID     string     `json:"ads_id"`
	Title     string     `json:"title"`
	Employer  string     `json:"employer"`
	Location  string     `json:"location,omitempty"`
	WorkMode  string     `json:"work_mode,omitempty"`
	Salary    string     `json:"salary,omitempty"`
	Body      string     `json:"body"`
	Score     *int       `json:"score,omitempty"`
	FitReason string     `json:"fit_reason,omitempty"`
	Concerns  string     `json:"concerns,omitempty"`
	RankedAt  *time.Time `json:"ranked_at,omitempty"`
	HHID      string     `json:"hh_id,omitempty"`
	TGID      string     `json:"tg_id,omitempty"`
	Source    string     `json:"source,omitempty"`
	ExtraURLs string     `json:"extra_urls,omitempty"`
}

// ScoreVal returns the integer score or 0 if unranked.
func (j *Job) ScoreVal() int {
	if j.Score == nil {
		return 0
	}
	return *j.Score
}

// ExtraURLList returns cleaned slice of secondary/duplicate URLs associated with this job.
func (j *Job) ExtraURLList() []string {
	if strings.TrimSpace(j.ExtraURLs) == "" {
		return nil
	}
	var res []string
	for _, u := range strings.Split(j.ExtraURLs, ",") {
		u = strings.TrimSpace(u)
		if u != "" {
			res = append(res, u)
		}
	}
	return res
}

// PrimaryURL returns the main web link for the job (HeadHunter vacancy if available, otherwise Telegram post).
func (j *Job) PrimaryURL() string {
	if j.HHID != "" {
		return FormatHHURL(j.HHID)
	}
	if j.TGID != "" {
		return FormatTGURL(j.TGID)
	}
	if strings.HasPrefix(j.AdsID, "hh:") {
		return FormatHHURL(strings.TrimPrefix(j.AdsID, "hh:"))
	}
	if strings.HasPrefix(j.AdsID, "tg:") {
		return FormatTGURL(strings.TrimPrefix(j.AdsID, "tg:"))
	}
	return ""
}

// SecondaryTGURL returns the auxiliary Telegram post link when a vacancy originated from Telegram with an HH link.
func (j *Job) SecondaryTGURL() string {
	if j.HHID != "" && j.TGID != "" {
		return FormatTGURL(j.TGID)
	}
	return ""
}

// JobRanking represents scoring evaluation results to save for a job.
type JobRanking struct {
	AdsID     string    `json:"ads_id"`
	Score     int       `json:"score"`
	FitReason string    `json:"fit_reason"`
	Concerns  string    `json:"concerns,omitempty"`
	RankedAt  time.Time `json:"ranked_at"`
}

// LeaderboardVerdict is the human swipe judgment stored in the leaderboard table.
type LeaderboardVerdict struct {
	AdsID      string    `json:"ads_id"`
	Verdict    bool      `json:"verdict"`
	ReviewedAt time.Time `json:"reviewed_at"`
}

// BugReport captures a normalization issue reported by the user for an ad.
type BugReport struct {
	AdsID   string    `json:"ads_id"`
	Note    string    `json:"note"`
	FiledAt time.Time `json:"filed_at"`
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
	TaskName      string     `json:"task_name"`
	Period        string     `json:"period"`
	IntervalHours int        `json:"interval_hours"`
	FirstRunTime  string     `json:"first_run_time"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	LastStatus    string     `json:"last_status,omitempty"`
	LastResult    string     `json:"last_result,omitempty"`
	LastCount     int        `json:"last_count,omitempty"`
	IsEnabled     bool       `json:"is_enabled"`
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

// CleanEmployerKey standardizes company names by dropping legal prefixes like "ооо", "пао", etc.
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
	if len(e1) >= 4 && len(e2) >= 4 {
		if strings.Contains(e1, e2) || strings.Contains(e2, e1) {
			return true
		}
		if strings.TrimSuffix(e1, "а") == strings.TrimSuffix(e2, "а") {
			return true
		}
	}
	return false
}
