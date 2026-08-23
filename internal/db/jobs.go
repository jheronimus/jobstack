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

// GetJobByAdsID retrieves a normalized job by its underlying raw ad ID.
func (s *Store) GetJobByAdsID(ctx context.Context, adsID string) (*Job, error) {
	const query = `
	SELECT ads_id, title, employer, location, work_mode, salary, body
	FROM jobs
	WHERE ads_id = ?;
	`
	var j Job
	err := s.db.QueryRowContext(ctx, query, adsID).Scan(
		&j.AdsID,
		&j.Title,
		&j.Employer,
		&j.Location,
		&j.WorkMode,
		&j.Salary,
		&j.Body,
	)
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

// GetJobs retrieves up to limit normalized jobs from the jobs table.
func (s *Store) GetJobs(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 100
	}
	const query = `
	SELECT ads_id, title, employer, location, work_mode, salary, body
	FROM jobs
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var jobs []Job
	for rows.Next() {
		var j Job
		if err := rows.Scan(&j.AdsID, &j.Title, &j.Employer, &j.Location, &j.WorkMode, &j.Salary, &j.Body); err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// GetAllJobs retrieves all normalized jobs from the jobs table.
func (s *Store) GetAllJobs(ctx context.Context) ([]Job, error) {
	return s.GetJobs(ctx, 10000)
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
		SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body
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
			var j Job
			if err := rows.Scan(&j.AdsID, &j.Title, &j.Employer, &j.Location, &j.WorkMode, &j.Salary, &j.Body); err != nil {
				return nil, fmt.Errorf("scan job: %w", err)
			}
			jobs = append(jobs, j)
		}
		return jobs, nil
	}

	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body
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
		var j Job
		if err := rows.Scan(&j.AdsID, &j.Title, &j.Employer, &j.Location, &j.WorkMode, &j.Salary, &j.Body); err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

