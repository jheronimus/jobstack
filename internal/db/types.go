package db

import (
	"jobstack/internal/model"
)

// Re-export core model types for backward compatibility across the codebase.
type (
	RawAd              = model.RawAd
	Job                = model.Job
	JobRanking         = model.JobRanking
	LeaderboardVerdict = model.LeaderboardVerdict
	BugReport          = model.BugReport
	Digest             = model.Digest
	ScheduleItem       = model.ScheduleItem
)

// FormatTGURL delegates to model.FormatTGURL.
func FormatTGURL(tgID string) string {
	return model.FormatTGURL(tgID)
}

// FormatHHURL delegates to model.FormatHHURL.
func FormatHHURL(hhID string) string {
	return model.FormatHHURL(hhID)
}
