package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// SaveJob inserts or updates a normalized vacancy in the jobs table.
func (s *Store) SaveJob(ctx context.Context, job Job) error {
	const query = `
	INSERT INTO jobs (ads_id, title, employer, location, work_mode, salary, body)
	VALUES (?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(ads_id) DO UPDATE SET
		title = excluded.title,
		employer = excluded.employer,
		location = excluded.location,
		work_mode = excluded.work_mode,
		salary = excluded.salary,
		body = excluded.body;
	`
	_, err := s.db.ExecContext(ctx, query,
		job.AdsID,
		job.Title,
		job.Employer,
		job.Location,
		job.WorkMode,
		job.Salary,
		job.Body,
	)
	if err != nil {
		return fmt.Errorf("save job %q: %w", job.AdsID, err)
	}
	return nil
}

// SaveJobs batch inserts normalized jobs into the jobs table.
func (s *Store) SaveJobs(ctx context.Context, jobs []Job) (int, error) {
	if len(jobs) == 0 {
		return 0, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const query = `
	INSERT INTO jobs (ads_id, title, employer, location, work_mode, salary, body)
	VALUES (?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(ads_id) DO UPDATE SET
		title = excluded.title,
		employer = excluded.employer,
		location = excluded.location,
		work_mode = excluded.work_mode,
		salary = excluded.salary,
		body = excluded.body;
	`

	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return 0, fmt.Errorf("prepare job statement: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	saved := 0

	for _, job := range jobs {
		if job.AdsID == "" || job.Title == "" {
			continue
		}
		res, err := stmt.ExecContext(ctx,
			job.AdsID,
			job.Title,
			job.Employer,
			job.Location,
			job.WorkMode,
			job.Salary,
			job.Body,
		)
		if err != nil {
			return saved, fmt.Errorf("exec save job %q: %w", job.AdsID, err)
		}
		if rows, _ := res.RowsAffected(); rows > 0 {
			saved++
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit save jobs tx: %w", err)
	}

	return saved, nil
}

// GetLastRankedInfo returns the latest ranked_at timestamp and count of ranked jobs.
func (s *Store) GetLastRankedInfo(ctx context.Context) (*time.Time, int, error) {
	const query = `
	SELECT MAX(ranked_at), COUNT(score)
	FROM jobs
	WHERE ranked_at IS NOT NULL;
	`
	var (
		maxRankedStr sql.NullString
		count        int
	)
	err := s.db.QueryRowContext(ctx, query).Scan(&maxRankedStr, &count)
	if err != nil || !maxRankedStr.Valid || maxRankedStr.String == "" {
		return nil, 0, err
	}
	t, err := time.Parse(time.RFC3339, maxRankedStr.String)
	if err != nil {
		return nil, count, nil
	}
	return &t, count, nil
}

// GetJobByAdsID retrieves a normalized job by its underlying raw ad ID.
func (s *Store) GetJobByAdsID(ctx context.Context, adsID string) (*Job, error) {
	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.tier, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE j.ads_id = ?;
	`
	row := s.db.QueryRowContext(ctx, query, adsID)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get job %q: %w", adsID, err)
	}
	return &j, nil
}

// CountJobs returns the total count of normalized vacancies in the jobs table.
func (s *Store) CountJobs(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM jobs;").Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count jobs: %w", err)
	}
	return count, nil
}

// CountUnrankedJobs returns the count of vacancies that have not been scored by LLM yet.
func (s *Store) CountUnrankedJobs(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE ranked_at IS NULL;").Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count unranked jobs: %w", err)
	}
	return count, nil
}

// SaveJobRankings updates scores and tiers for a batch of jobs in a transaction.
func (s *Store) SaveJobRankings(ctx context.Context, rankings []JobRanking) error {
	if len(rankings) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const query = `
	UPDATE jobs SET score = ?, tier = ?, fit_reason = ?, ranked_at = ?
	WHERE ads_id = ?;
	`
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return fmt.Errorf("prepare update ranking stmt: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for _, r := range rankings {
		timeStr := r.RankedAt.UTC().Format(time.RFC3339)
		if _, err := stmt.ExecContext(ctx, r.Score, r.Tier, r.FitReason, timeStr, r.AdsID); err != nil {
			return fmt.Errorf("exec update ranking for %s: %w", r.AdsID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit save rankings tx: %w", err)
	}
	return nil
}

// GetUnrankedJobs retrieves normalized jobs that haven't been scored yet.
func (s *Store) GetUnrankedJobs(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 100
	}
	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.tier, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE j.ranked_at IS NULL
	ORDER BY a.published_at DESC
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query unranked jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan unranked job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// GetJobs retrieves up to limit normalized jobs from the jobs table.
func (s *Store) GetJobs(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 100
	}
	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.tier, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// GetAllJobs retrieves all normalized jobs from the jobs table.
func (s *Store) GetAllJobs(ctx context.Context) ([]Job, error) {
	return s.GetJobs(ctx, 100000)
}

// GetRankedJobs retrieves normalized vacancies that have been scored, ordered by score descending.
func (s *Store) GetRankedJobs(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 100
	}
	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.tier, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE j.score >= 70 AND j.tier IS NOT NULL AND j.tier != 'reject'
	ORDER BY j.score DESC, j.ranked_at DESC
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query ranked jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan ranked job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// CountJobsSince counts normalized jobs belonging to ads processed or published at or after since time.
// If since is nil, returns total count of jobs.
func (s *Store) CountJobsSince(ctx context.Context, since *time.Time) (int, error) {
	if since == nil {
		return s.CountJobs(ctx)
	}
	const query = `
	SELECT count(*)
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE (a.processed_at >= ? OR a.published_at >= ?);
	`
	var count int
	timeStr := since.UTC().Format(time.RFC3339)
	err := s.db.QueryRowContext(ctx, query, timeStr, timeStr).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count jobs since: %w", err)
	}
	return count, nil
}

// GetJobsSince retrieves normalized jobs belonging to ads processed or published at or after since time.
// If since is nil, returns up to limit most recent jobs.
func (s *Store) GetJobsSince(ctx context.Context, since *time.Time, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 100
	}
	if since == nil {
		const query = `
		SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.tier, j.fit_reason, j.ranked_at,
		       a.hh_id, a.tg_id, a.source
		FROM jobs j
		JOIN ads a ON j.ads_id = a.id
		ORDER BY a.published_at DESC
		LIMIT ?;
		`
		rows, err := s.db.QueryContext(ctx, query, limit)
		if err != nil {
			return nil, fmt.Errorf("query jobs: %w", err)
		}
		defer func() { _ = rows.Close() }()

		var jobs []Job
		for rows.Next() {
			j, err := scanJob(rows)
			if err != nil {
				return nil, fmt.Errorf("scan job: %w", err)
			}
			jobs = append(jobs, j)
		}
		return jobs, nil
	}

	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.tier, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE (a.processed_at >= ? OR a.published_at >= ?)
	ORDER BY a.published_at DESC
	LIMIT ?;
	`
	timeStr := since.UTC().Format(time.RFC3339)
	rows, err := s.db.QueryContext(ctx, query, timeStr, timeStr, limit)
	if err != nil {
		return nil, fmt.Errorf("query jobs since: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

func scanJob(scanner interface{ Scan(dest ...any) error }) (Job, error) {
	var j Job
	var score sql.NullInt64
	var tier, fitReason, rankedAt, hhID, tgID, source sql.NullString
	err := scanner.Scan(
		&j.AdsID,
		&j.Title,
		&j.Employer,
		&j.Location,
		&j.WorkMode,
		&j.Salary,
		&j.Body,
		&score,
		&tier,
		&fitReason,
		&rankedAt,
		&hhID,
		&tgID,
		&source,
	)
	if err != nil {
		return j, err
	}
	if score.Valid {
		sc := int(score.Int64)
		j.Score = &sc
	}
	if tier.Valid {
		j.Tier = tier.String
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
	return j, nil
}


