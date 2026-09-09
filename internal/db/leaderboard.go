package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CandidateJob is a normalized job, not yet reviewed in the leaderboard,
// together with when its source ad was processed (retrieved).
type CandidateJob struct {
	Job
	ProcessedAt time.Time
}

// AddVerdict records a human swipe verdict for an ad, upserting on conflict.
func (s *Store) AddVerdict(ctx context.Context, verdict LeaderboardVerdict) error {
	const query = `
	INSERT INTO leaderboard (ads_id, verdict, reviewed_at)
	VALUES (?, ?, ?)
	ON CONFLICT(ads_id) DO UPDATE SET
		verdict = excluded.verdict,
		reviewed_at = excluded.reviewed_at;
	`
	var v int
	if verdict.Verdict {
		v = 1
	}
	_, err := s.db.ExecContext(ctx, query, verdict.AdsID, v, verdict.ReviewedAt.UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("add verdict for %q: %w", verdict.AdsID, err)
	}
	return nil
}

// DeleteVerdict removes a recorded verdict for an ad so it becomes servable again.
func (s *Store) DeleteVerdict(ctx context.Context, adsID string) error {
	const query = `DELETE FROM leaderboard WHERE ads_id = ?;`
	if _, err := s.db.ExecContext(ctx, query, adsID); err != nil {
		return fmt.Errorf("delete verdict for %q: %w", adsID, err)
	}
	return nil
}

// ReportBug records a normalization issue note for an ad, upserting on conflict.
func (s *Store) ReportBug(ctx context.Context, bug BugReport) error {
	const query = `
	INSERT INTO bugs (ads_id, note, filed_at)
	VALUES (?, ?, ?)
	ON CONFLICT(ads_id) DO UPDATE SET
		note = excluded.note,
		filed_at = excluded.filed_at;
	`
	_, err := s.db.ExecContext(ctx, query, bug.AdsID, bug.Note, bug.FiledAt.UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("report bug for %q: %w", bug.AdsID, err)
	}
	return nil
}

// DeleteBug removes a recorded bug note for an ad so it becomes servable again.
func (s *Store) DeleteBug(ctx context.Context, adsID string) error {
	const query = `DELETE FROM bugs WHERE ads_id = ?;`
	if _, err := s.db.ExecContext(ctx, query, adsID); err != nil {
		return fmt.Errorf("delete bug for %q: %w", adsID, err)
	}
	return nil
}

// GetLeaderboardVerdict retrieves the stored verdict for an ad, or nil if none.
func (s *Store) GetLeaderboardVerdict(ctx context.Context, adsID string) (*LeaderboardVerdict, error) {
	const query = `
	SELECT ads_id, verdict, reviewed_at
	FROM leaderboard
	WHERE ads_id = ?;
	`
	var (
		adsIDOut string
		verdict  int
		revStr   string
	)
	err := s.db.QueryRowContext(ctx, query, adsID).Scan(&adsIDOut, &verdict, &revStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get verdict for %q: %w", adsID, err)
	}
	t, _ := time.Parse(time.RFC3339, revStr)
	return &LeaderboardVerdict{AdsID: adsIDOut, Verdict: verdict == 1, ReviewedAt: t}, nil
}

// BugReportByAdsID retrieves the stored bug note for an ad, or nil if none.
func (s *Store) BugReportByAdsID(ctx context.Context, adsID string) (*BugReport, error) {
	const query = `
	SELECT ads_id, note, filed_at
	FROM bugs
	WHERE ads_id = ?;
	`
	var (
		adsIDOut string
		note     string
		filedStr string
	)
	err := s.db.QueryRowContext(ctx, query, adsID).Scan(&adsIDOut, &note, &filedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get bug for %q: %w", adsID, err)
	}
	t, _ := time.Parse(time.RFC3339, filedStr)
	return &BugReport{AdsID: adsIDOut, Note: note, FiledAt: t}, nil
}

// GetServableJobs retrieves normalized jobs from Telegram ads whose ads were
// processed at or after since, excluding any ad already present in the
// leaderboard or bugs tables, ordered new-processed-first. HeadHunter jobs are
// intentionally excluded: their descriptions are not LLM-normalized, so they
// are not suitable for human review.
func (s *Store) GetServableJobs(ctx context.Context, since time.Time, limit int) ([]CandidateJob, error) {
	if limit <= 0 {
		limit = 10
	}
	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source, a.processed_at
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE a.processed_at IS NOT NULL
	  AND a.processed_at >= ?
	  AND a.source = 'telegram'
	  AND NOT EXISTS (SELECT 1 FROM leaderboard l WHERE l.ads_id = j.ads_id)
	  AND NOT EXISTS (SELECT 1 FROM bugs b WHERE b.ads_id = j.ads_id)
	ORDER BY a.processed_at DESC
	LIMIT ?;
	`
	sinceStr := since.UTC().Format(time.RFC3339)
	rows, err := s.db.QueryContext(ctx, query, sinceStr, limit)
	if err != nil {
		return nil, fmt.Errorf("query servable jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var candidates []CandidateJob
	for rows.Next() {
		c, err := scanCandidateJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan candidate job: %w", err)
		}
		candidates = append(candidates, c)
	}
	return candidates, rows.Err()
}

// CountServableJobs returns how many normalized Telegram jobs are still awaiting
// review since the given cutoff, excluding leaderboard and bugs entries.
func (s *Store) CountServableJobs(ctx context.Context, since time.Time) (int, error) {
	const query = `
	SELECT count(*)
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE a.processed_at IS NOT NULL
	  AND a.processed_at >= ?
	  AND a.source = 'telegram'
	  AND NOT EXISTS (SELECT 1 FROM leaderboard l WHERE l.ads_id = j.ads_id)
	  AND NOT EXISTS (SELECT 1 FROM bugs b WHERE b.ads_id = j.ads_id);
	`
	var count int
	sinceStr := since.UTC().Format(time.RFC3339)
	if err := s.db.QueryRowContext(ctx, query, sinceStr).Scan(&count); err != nil {
		return 0, fmt.Errorf("count servable jobs: %w", err)
	}
	return count, nil
}

func scanCandidateJob(scanner interface{ Scan(dest ...any) error }) (CandidateJob, error) {
	var j CandidateJob
	var score sql.NullInt64
	var fitReason, rankedAt, hhID, tgID, source, processedAt sql.NullString
	err := scanner.Scan(
		&j.AdsID,
		&j.Title,
		&j.Employer,
		&j.Location,
		&j.WorkMode,
		&j.Salary,
		&j.Body,
		&score,
		&fitReason,
		&rankedAt,
		&hhID,
		&tgID,
		&source,
		&processedAt,
	)
	if err != nil {
		return j, err
	}
	if score.Valid {
		sc := int(score.Int64)
		j.Score = &sc
	}
	if fitReason.Valid {
		j.FitReason = fitReason.String
	}
	if rankedAt.Valid {
		if t, err := time.Parse(time.RFC3339, rankedAt.String); err == nil {
			j.RankedAt = &t
		}
	}
	if hhID.Valid {
		j.HHID = hhID.String
	}
	if tgID.Valid {
		j.TGID = tgID.String
	}
	if source.Valid {
		j.Source = source.String
	}
	if processedAt.Valid {
		if t, err := time.Parse(time.RFC3339, processedAt.String); err == nil {
			j.ProcessedAt = t
		}
	}
	if j.Location == "" || j.Location == "null" {
		j.Location = ""
	}
	if j.WorkMode == "" || j.WorkMode == "null" {
		j.WorkMode = ""
	}
	if j.Salary == "" || j.Salary == "null" {
		j.Salary = ""
	}
	if j.Body == "" {
		j.Body = strings.TrimSpace(j.Body)
	}
	return j, nil
}
