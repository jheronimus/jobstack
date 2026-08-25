package db

import (
	"fmt"
	"strings"
	"time"
)

// RawAd represents an unnormalized ad payload stored in the ads table.
type RawAd struct {
	ID          string     `json:"id"`
	Fingerprint string     `json:"fingerprint"`
	Source      string     `json:"source"`
	Category    string     `json:"category"`
	Payload     string     `json:"payload"`
	PublishedAt time.Time  `json:"published_at"`
	ProcessedAt *time.Time `json:"processed_at,omitempty"`
}

// OriginURL returns the web URL to the original posting.
func (a *RawAd) OriginURL(channelUsername string) string {
	if strings.HasPrefix(a.ID, "hh:") {
		vacancyID := strings.TrimPrefix(a.ID, "hh:")
		return fmt.Sprintf("https://hh.ru/vacancy/%s", vacancyID)
	}
	if strings.HasPrefix(a.ID, "tg:") {
		parts := strings.Split(strings.TrimPrefix(a.ID, "tg:"), ":")
		if len(parts) == 2 {
			if channelUsername != "" {
				return fmt.Sprintf("https://t.me/%s/%s", strings.TrimPrefix(channelUsername, "@"), parts[1])
			}
			return fmt.Sprintf("https://t.me/c/%s/%s", parts[0], parts[1])
		}
	}
	return ""
}

// Job represents a normalized job vacancy stored in the jobs table.
type Job struct {
	AdsID       string     `json:"ads_id"`
	Title       string     `json:"title"`
	Employer    string     `json:"employer"`
	Location    string     `json:"location,omitempty"`
	WorkMode    string     `json:"work_mode,omitempty"`
	Salary      string     `json:"salary,omitempty"`
	Body        string     `json:"body"`
	Score       *int       `json:"score,omitempty"`
	Tier        string     `json:"tier,omitempty"`
	FitReason   string     `json:"fit_reason,omitempty"`
	RankedAt    *time.Time `json:"ranked_at,omitempty"`
	SourceTGURL string     `json:"source_tg_url,omitempty"`
}

// JobRanking represents scoring evaluation results to save for a job.
type JobRanking struct {
	AdsID     string    `json:"ads_id"`
	Score     int       `json:"score"`
	Tier      string    `json:"tier"`
	FitReason string    `json:"fit_reason"`
	RankedAt  time.Time `json:"ranked_at"`
}


// Digest represents a delivered Telegram digest history record.
type Digest struct {
	ID         int64     `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	DigestText string    `json:"digest_text"`
	Status     string    `json:"status"`
}

// Provider represents an LLM endpoint configuration with priority failover.
type Provider struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Endpoint  string    `json:"endpoint"`
	Model     string    `json:"model"`
	APIKey    string    `json:"api_key"`
	Priority  int       `json:"priority"`
	IsActive  bool      `json:"is_active"`
	UpdatedAt time.Time `json:"updated_at"`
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
