package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"jobstack/internal/model"
)

// SaveJob inserts or updates a normalized vacancy in the jobs table.
func (s *Store) SaveJob(ctx context.Context, job Job) error {
	const query = `
	INSERT INTO jobs (ads_id, title, employer, location, work_mode, salary, body, extra_urls)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(ads_id) DO UPDATE SET
		title = excluded.title,
		employer = excluded.employer,
		location = excluded.location,
		work_mode = excluded.work_mode,
		salary = excluded.salary,
		body = excluded.body,
		extra_urls = CASE WHEN excluded.extra_urls != '' THEN excluded.extra_urls ELSE jobs.extra_urls END;
	`
	_, err := s.db.ExecContext(ctx, query,
		job.AdsID,
		job.Title,
		job.Employer,
		job.Location,
		job.WorkMode,
		job.Salary,
		job.Body,
		job.ExtraURLs,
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
	INSERT INTO jobs (ads_id, title, employer, location, work_mode, salary, body, extra_urls)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(ads_id) DO UPDATE SET
		title = excluded.title,
		employer = excluded.employer,
		location = excluded.location,
		work_mode = excluded.work_mode,
		salary = excluded.salary,
		body = excluded.body,
		extra_urls = CASE WHEN excluded.extra_urls != '' THEN excluded.extra_urls ELSE jobs.extra_urls END;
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
			job.ExtraURLs,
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
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source, j.extra_urls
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

// SaveJobRankings updates scores for a batch of jobs in a transaction.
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
	UPDATE jobs SET score = ?, fit_reason = ?, ranked_at = ?
	WHERE ads_id = ?;
	`
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return fmt.Errorf("prepare update ranking stmt: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for _, r := range rankings {
		timeStr := r.RankedAt.UTC().Format(time.RFC3339)
		if _, err := stmt.ExecContext(ctx, r.Score, r.FitReason, timeStr, r.AdsID); err != nil {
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
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source, j.extra_urls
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
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source, j.extra_urls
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

// GetRankedJobs retrieves normalized vacancies that have been scored (score >= 70), ordered by score descending.
func (s *Store) GetRankedJobs(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 100
	}
	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source, j.extra_urls
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE j.score >= 70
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
		SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
		       a.hh_id, a.tg_id, a.source, j.extra_urls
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
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source, j.extra_urls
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

// GetJobsBetween retrieves normalized jobs belonging to ads processed or published between since and until.
func (s *Store) GetJobsBetween(ctx context.Context, since *time.Time, until *time.Time, limit int) ([]Job, error) {
	if until == nil {
		return s.GetJobsSince(ctx, since, limit)
	}
	if limit <= 0 {
		limit = 100
	}
	untilStr := until.UTC().Format(time.RFC3339)
	if since == nil {
		const query = `
		SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
		       a.hh_id, a.tg_id, a.source, j.extra_urls
		FROM jobs j
		JOIN ads a ON j.ads_id = a.id
		WHERE (a.processed_at <= ? OR a.published_at <= ?)
		ORDER BY a.published_at DESC
		LIMIT ?;
		`
		rows, err := s.db.QueryContext(ctx, query, untilStr, untilStr, limit)
		if err != nil {
			return nil, fmt.Errorf("query jobs until: %w", err)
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
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source, j.extra_urls
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE (a.processed_at >= ? OR a.published_at >= ?)
	  AND (a.processed_at <= ? OR a.published_at <= ?)
	ORDER BY a.published_at DESC
	LIMIT ?;
	`
	sinceStr := since.UTC().Format(time.RFC3339)
	rows, err := s.db.QueryContext(ctx, query, sinceStr, sinceStr, untilStr, untilStr, limit)
	if err != nil {
		return nil, fmt.Errorf("query jobs between: %w", err)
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
	var fitReason, rankedAt, hhID, tgID, source, extraURLs sql.NullString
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
		&extraURLs,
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
	if extraURLs.Valid {
		j.ExtraURLs = extraURLs.String
	}
	return j, nil
}

// CleanTextKey normalizes text by lowercasing, stripping punctuation, and normalizing spaces.
func CleanTextKey(s string) string {
	return model.CleanTextKey(s)
}

// CleanEmployerKey standardizes company names by dropping legal prefixes like "ооо", "пао", etc.
func CleanEmployerKey(s string) string {
	return model.CleanEmployerKey(s)
}

// MatchEmployers checks if two employer names point to the same entity.
func MatchEmployers(e1, e2 string) bool {
	return model.MatchEmployers(e1, e2)
}

// DeduplicateJobs finds duplicate jobs within the given window of days (default 14 days),
// matching on normalized Title and Employer. It merges links into extra_urls on the retained
// primary job (preferring ranked/earlier jobs) and deletes redundant duplicate rows from jobs.
func (s *Store) DeduplicateJobs(ctx context.Context, windowDays int) (int, error) {
	if windowDays <= 0 {
		windowDays = 14
	}

	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source, j.extra_urls
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE a.published_at >= datetime('now', printf('-%d days', ?))
	ORDER BY (j.score IS NOT NULL) DESC, j.score DESC, a.published_at ASC;
	`

	rows, err := s.db.QueryContext(ctx, query, windowDays)
	if err != nil {
		return 0, fmt.Errorf("query jobs for deduplication: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var allJobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return 0, fmt.Errorf("scan job for deduplication: %w", err)
		}
		allJobs = append(allJobs, j)
	}

	if len(allJobs) <= 1 {
		return 0, nil
	}

	type dupGroup struct {
		primary Job
		dups    []Job
	}

	var groups []*dupGroup
	seen := make(map[string]bool)

	for i := 0; i < len(allJobs); i++ {
		j1 := allJobs[i]
		if seen[j1.AdsID] {
			continue
		}

		t1 := CleanTextKey(j1.Title)
		e1 := CleanEmployerKey(j1.Employer)
		grp := &dupGroup{primary: j1}

		for k := i + 1; k < len(allJobs); k++ {
			j2 := allJobs[k]
			if seen[j2.AdsID] {
				continue
			}
			t2 := CleanTextKey(j2.Title)
			e2 := CleanEmployerKey(j2.Employer)

			if t1 == t2 && MatchEmployers(e1, e2) {
				grp.dups = append(grp.dups, j2)
				seen[j2.AdsID] = true
			}
		}

		if len(grp.dups) > 0 {
			seen[j1.AdsID] = true
			groups = append(groups, grp)
		}
	}

	if len(groups) == 0 {
		return 0, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin deduplication tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	updateStmt, err := tx.PrepareContext(ctx, `UPDATE jobs SET extra_urls = ? WHERE ads_id = ?;`)
	if err != nil {
		return 0, fmt.Errorf("prepare update extra_urls stmt: %w", err)
	}
	defer func() { _ = updateStmt.Close() }()

	delStmt, err := tx.PrepareContext(ctx, `DELETE FROM jobs WHERE ads_id = ?;`)
	if err != nil {
		return 0, fmt.Errorf("prepare delete duplicate stmt: %w", err)
	}
	defer func() { _ = delStmt.Close() }()

	totalDeleted := 0

	for _, g := range groups {
		urlSet := make(map[string]bool)
		for _, u := range g.primary.ExtraURLList() {
			urlSet[u] = true
		}
		if pURL := g.primary.PrimaryURL(); pURL != "" {
			urlSet[pURL] = true
		}

		for _, d := range g.dups {
			if dURL := d.PrimaryURL(); dURL != "" && !urlSet[dURL] {
				urlSet[dURL] = true
			}
			if secURL := d.SecondaryTGURL(); secURL != "" && !urlSet[secURL] {
				urlSet[secURL] = true
			}
			for _, u := range d.ExtraURLList() {
				if !urlSet[u] {
					urlSet[u] = true
				}
			}

			if _, err := delStmt.ExecContext(ctx, d.AdsID); err != nil {
				return totalDeleted, fmt.Errorf("delete duplicate job %q: %w", d.AdsID, err)
			}
			totalDeleted++
		}

		// Rebuild extra_urls excluding the primary's own PrimaryURL
		var mergedURLs []string
		pURL := g.primary.PrimaryURL()
		for u := range urlSet {
			if u != pURL {
				mergedURLs = append(mergedURLs, u)
			}
		}

		if len(mergedURLs) > 0 {
			newExtra := strings.Join(mergedURLs, ",")
			if _, err := updateStmt.ExecContext(ctx, newExtra, g.primary.AdsID); err != nil {
				return totalDeleted, fmt.Errorf("update extra_urls for %q: %w", g.primary.AdsID, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit deduplication tx: %w", err)
	}

	return totalDeleted, nil
}

// FindDuplicateJob searches recent jobs within the given window of days matching on normalized Title and Employer.
func (s *Store) FindDuplicateJob(ctx context.Context, title, employer string, windowDays int) (*Job, error) {
	if windowDays <= 0 {
		windowDays = 14
	}

	tKey := CleanTextKey(title)
	eKey := CleanEmployerKey(employer)
	if tKey == "" {
		return nil, nil
	}

	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.salary, j.body, j.score, j.fit_reason, j.ranked_at,
	       a.hh_id, a.tg_id, a.source, j.extra_urls
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE a.published_at >= datetime('now', printf('-%d days', ?))
	ORDER BY (j.score IS NOT NULL) DESC, a.published_at ASC;
	`
	rows, err := s.db.QueryContext(ctx, query, windowDays)
	if err != nil {
		return nil, fmt.Errorf("query jobs for duplicate check: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job for duplicate check: %w", err)
		}
		if CleanTextKey(j.Title) == tKey && MatchEmployers(eKey, CleanEmployerKey(j.Employer)) {
			return &j, nil
		}
	}
	return nil, nil
}

// AttachDuplicateURL appends an auxiliary link to an existing job's extra_urls list.
func (s *Store) AttachDuplicateURL(ctx context.Context, adsID, newURL string) error {
	newURL = strings.TrimSpace(newURL)
	if newURL == "" {
		return nil
	}

	j, err := s.GetJobByAdsID(ctx, adsID)
	if err != nil {
		return fmt.Errorf("get job for attaching duplicate url: %w", err)
	}
	if j == nil {
		return fmt.Errorf("job %q not found", adsID)
	}

	if j.PrimaryURL() == newURL || j.SecondaryTGURL() == newURL {
		return nil
	}

	existing := j.ExtraURLList()
	for _, u := range existing {
		if u == newURL {
			return nil
		}
	}

	existing = append(existing, newURL)
	updated := strings.Join(existing, ",")

	const query = `UPDATE jobs SET extra_urls = ? WHERE ads_id = ?;`
	if _, err := s.db.ExecContext(ctx, query, updated, adsID); err != nil {
		return fmt.Errorf("update extra_urls: %w", err)
	}
	return nil
}

// SaveRankedJob writes a fully normalized, ranked job to jobs and marks the raw ad as processed.
func (s *Store) SaveRankedJob(ctx context.Context, job Job) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin save ranked job tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const jobQuery = `
	INSERT INTO jobs (ads_id, title, employer, location, work_mode, salary, body, score, fit_reason, ranked_at, extra_urls)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(ads_id) DO UPDATE SET
		title = excluded.title,
		employer = excluded.employer,
		location = excluded.location,
		work_mode = excluded.work_mode,
		salary = excluded.salary,
		body = excluded.body,
		score = excluded.score,
		fit_reason = excluded.fit_reason,
		ranked_at = excluded.ranked_at,
		extra_urls = excluded.extra_urls;
	`
	var rankedAtStr sql.NullString
	if job.RankedAt != nil {
		rankedAtStr = sql.NullString{String: job.RankedAt.UTC().Format(time.RFC3339), Valid: true}
	} else if job.Score != nil {
		rankedAtStr = sql.NullString{String: time.Now().UTC().Format(time.RFC3339), Valid: true}
	}

	if _, err := tx.ExecContext(ctx, jobQuery,
		job.AdsID, job.Title, job.Employer, job.Location, job.WorkMode,
		job.Salary, job.Body, job.Score, job.FitReason, rankedAtStr, job.ExtraURLs,
	); err != nil {
		return fmt.Errorf("upsert ranked job (%s): %w", job.AdsID, err)
	}

	const adQuery = `UPDATE ads SET processed_at = datetime('now') WHERE id = ?;`
	if _, err := tx.ExecContext(ctx, adQuery, job.AdsID); err != nil {
		return fmt.Errorf("mark ad processed (%s): %w", job.AdsID, err)
	}

	return tx.Commit()
}
