package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/model"
)

// SaveJob inserts or updates a normalized vacancy in the jobs table.
func (s *Store) SaveJob(ctx context.Context, job model.Job) error {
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
func (s *Store) SaveJobs(ctx context.Context, jobs []model.Job) (int, error) {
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
	t, err := ParseDBTime(maxRankedStr.String)
	if err != nil {
		return nil, count, nil
	}
	return &t, count, nil
}

// GetJobByAdsID retrieves a normalized job by its underlying raw ad ID.
func (s *Store) GetJobByAdsID(ctx context.Context, adsID string) (*model.Job, error) {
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
func (s *Store) SaveJobRankings(ctx context.Context, rankings []model.JobRanking) error {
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
func (s *Store) GetUnrankedJobs(ctx context.Context, limit int) ([]model.Job, error) {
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

	var jobs []model.Job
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
func (s *Store) GetJobs(ctx context.Context, limit int) ([]model.Job, error) {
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

	var jobs []model.Job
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
func (s *Store) GetAllJobs(ctx context.Context) ([]model.Job, error) {
	return s.GetJobs(ctx, 100000)
}

// GetRankedJobs retrieves normalized vacancies that have been scored (score >= 70), ordered by score descending.
func (s *Store) GetRankedJobs(ctx context.Context, limit int) ([]model.Job, error) {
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

	var jobs []model.Job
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
func (s *Store) GetJobsSince(ctx context.Context, since *time.Time, limit int) ([]model.Job, error) {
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

		var jobs []model.Job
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
	WHERE a.published_at >= ?
	ORDER BY a.published_at DESC
	LIMIT ?;
	`
	timeStr := since.UTC().Format(time.RFC3339)
	rows, err := s.db.QueryContext(ctx, query, timeStr, limit)
	if err != nil {
		return nil, fmt.Errorf("query jobs since: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var jobs []model.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// GetJobsBetween retrieves normalized jobs belonging to ads published between since and until.
func (s *Store) GetJobsBetween(ctx context.Context, since *time.Time, until *time.Time, limit int) ([]model.Job, error) {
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
		WHERE a.published_at <= ?
		ORDER BY a.published_at DESC
		LIMIT ?;
		`
		rows, err := s.db.QueryContext(ctx, query, untilStr, limit)
		if err != nil {
			return nil, fmt.Errorf("query jobs until: %w", err)
		}
		defer func() { _ = rows.Close() }()

		var jobs []model.Job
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
	WHERE a.published_at >= ? AND a.published_at <= ?
	ORDER BY a.published_at DESC
	LIMIT ?;
	`
	sinceStr := since.UTC().Format(time.RFC3339)
	rows, err := s.db.QueryContext(ctx, query, sinceStr, untilStr, limit)
	if err != nil {
		return nil, fmt.Errorf("query jobs between: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var jobs []model.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

func scanJob(scanner interface{ Scan(dest ...any) error }) (model.Job, error) {
	var j model.Job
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
		if t, err := ParseDBTime(rankedAt.String); err == nil {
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

	var allJobs []model.Job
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
		primary model.Job
		dups    []model.Job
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
func (s *Store) FindDuplicateJob(ctx context.Context, title, employer string, windowDays int) (*model.Job, error) {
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
func (s *Store) SaveRankedJob(ctx context.Context, job model.Job) error {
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

	const adQuery = `UPDATE ads SET processed_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now') WHERE id = ? AND (processed_at IS NULL OR processed_at = '');`
	if _, err := tx.ExecContext(ctx, adQuery, job.AdsID); err != nil {
		return fmt.Errorf("mark ad processed (%s): %w", job.AdsID, err)
	}

	return tx.Commit()
}

// --- Raw Ads Ingestion ---

// SaveRawAds batch inserts raw ads, ignoring duplicates by id. Returns count of new rows.
func (s *Store) SaveRawAds(ctx context.Context, ads []model.RawAd) (int, error) {
	if len(ads) == 0 {
		return 0, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const query = `
	INSERT INTO ads (id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO NOTHING;
	`
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return 0, fmt.Errorf("prepare insert raw ad: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	inserted := 0
	for _, a := range ads {
		pubStr := a.PublishedAt.UTC().Format(time.RFC3339)
		var procStr sql.NullString
		if a.ProcessedAt != nil {
			procStr = sql.NullString{String: a.ProcessedAt.UTC().Format(time.RFC3339), Valid: true}
		}

		var hhIDVal, tgIDVal sql.NullString
		if a.HHID != "" {
			hhIDVal = sql.NullString{String: a.HHID, Valid: true}
		}
		if a.TGID != "" {
			tgIDVal = sql.NullString{String: a.TGID, Valid: true}
		}

		res, err := stmt.ExecContext(ctx, a.ID, a.Fingerprint, a.Source, hhIDVal, tgIDVal, a.Category, a.Payload, pubStr, procStr)
		if err != nil {
			return 0, fmt.Errorf("exec insert raw ad (%s): %w", a.ID, err)
		}
		rows, err := res.RowsAffected()
		if err == nil && rows > 0 {
			inserted += int(rows)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit raw ads: %w", err)
	}
	return inserted, nil
}

// GetRawAd retrieves a single raw ad by its ID.
func (s *Store) GetRawAd(ctx context.Context, id string) (*model.RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE id = ?
	LIMIT 1;
	`
	return s.scanRawAd(ctx, query, id)
}

// GetAdByFingerprint checks if an ad with the given SHA-256 fingerprint exists.
func (s *Store) GetAdByFingerprint(ctx context.Context, fingerprint string) (*model.RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE fingerprint = ?
	LIMIT 1;
	`
	return s.scanRawAd(ctx, query, fingerprint)
}

// GetAdByHHID retrieves an ad by its HeadHunter vacancy ID.
func (s *Store) GetAdByHHID(ctx context.Context, hhID string) (*model.RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE hh_id = ?
	LIMIT 1;
	`
	return s.scanRawAd(ctx, query, hhID)
}

// GetAdByTGID retrieves an ad by its Telegram message ID (e.g. "channel:1234").
func (s *Store) GetAdByTGID(ctx context.Context, tgID string) (*model.RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE tg_id = ?
	LIMIT 1;
	`
	return s.scanRawAd(ctx, query, tgID)
}

// AttachTGIDToHHAd links a Telegram post ID to an existing HeadHunter ad.
func (s *Store) AttachTGIDToHHAd(ctx context.Context, hhID, tgID string) error {
	const query = `UPDATE ads SET tg_id = ? WHERE hh_id = ? AND (tg_id IS NULL OR tg_id = '');`
	_, err := s.db.ExecContext(ctx, query, tgID, hhID)
	if err != nil {
		return fmt.Errorf("attach tg_id to hh_id: %w", err)
	}
	return nil
}

// GetLatestMessageID returns the highest message ID stored for a given Telegram channel.
func (s *Store) GetLatestMessageID(ctx context.Context, channelID int64) (int64, error) {
	prefix := fmt.Sprintf("tg:%d:%%", channelID)
	const query = `
	SELECT id FROM ads
	WHERE id LIKE ? AND source = 'telegram'
	ORDER BY rowid DESC;
	`
	rows, err := s.db.QueryContext(ctx, query, prefix)
	if err != nil {
		return 0, fmt.Errorf("query channel message IDs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var maxMsgID int64
	for rows.Next() {
		var idStr string
		if err := rows.Scan(&idStr); err != nil {
			return 0, fmt.Errorf("scan channel message id: %w", err)
		}
		parts := strings.Split(strings.TrimPrefix(idStr, "tg:"), ":")
		if len(parts) == 2 {
			if msgID, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
				if msgID > maxMsgID {
					maxMsgID = msgID
				}
			}
		}
	}
	return maxMsgID, rows.Err()
}

// GetPendingRawAds retrieves raw ads that have not yet been normalized.
func (s *Store) GetPendingRawAds(ctx context.Context, limit int) ([]model.RawAd, error) {
	if limit <= 0 {
		limit = 100
	}

	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE processed_at IS NULL
	ORDER BY published_at ASC
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query pending ads: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var result []model.RawAd
	for rows.Next() {
		var (
			a              model.RawAd
			pubStr         string
			procStr        sql.NullString
			hhIDVal, tgVal sql.NullString
		)
		if err := rows.Scan(&a.ID, &a.Fingerprint, &a.Source, &hhIDVal, &tgVal, &a.Category, &a.Payload, &pubStr, &procStr); err != nil {
			return nil, fmt.Errorf("scan pending ad: %w", err)
		}
		if hhIDVal.Valid {
			a.HHID = hhIDVal.String
		}
		if tgVal.Valid {
			a.TGID = tgVal.String
		}
		if t, err := ParseDBTime(pubStr); err == nil {
			a.PublishedAt = t
		}
		if procStr.Valid {
			if t, err := ParseDBTime(procStr.String); err == nil {
				a.ProcessedAt = &t
			}
		}
		result = append(result, a)
	}
	return result, rows.Err()
}

// MarkAdsProcessed updates processed_at for a batch of ad IDs.
func (s *Store) MarkAdsProcessed(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}

	now := time.Now().UTC().Format(time.RFC3339)
	placeholders := strings.Repeat("?,", len(ids))
	placeholders = placeholders[:len(placeholders)-1]

	query := fmt.Sprintf("UPDATE ads SET processed_at = ? WHERE id IN (%s) AND (processed_at IS NULL OR processed_at = '');", placeholders)
	args := make([]any, 0, len(ids)+1)
	args = append(args, now)
	for _, id := range ids {
		args = append(args, id)
	}

	if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("mark ads processed: %w", err)
	}
	return nil
}

// UpdateRawAdPayload updates the payload of an ad by its ID.
func (s *Store) UpdateRawAdPayload(ctx context.Context, id, payload string) error {
	const query = `UPDATE ads SET payload = ? WHERE id = ?;`
	if _, err := s.db.ExecContext(ctx, query, payload, id); err != nil {
		return fmt.Errorf("update raw ad payload: %w", err)
	}
	return nil
}


// SetAdProcessedAt overrides the processed_at timestamp for a single ad. Used
// to replay deterministic retrieve timestamps in tests.
func (s *Store) SetAdProcessedAt(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE ads SET processed_at = ? WHERE id = ?;", at.UTC().Format(time.RFC3339), id)
	if err != nil {
		return fmt.Errorf("set processed_at for %q: %w", id, err)
	}
	return nil
}


func (s *Store) scanRawAd(ctx context.Context, query string, args ...any) (*model.RawAd, error) {
	var (
		a              model.RawAd
		pubStr         string
		procStr        sql.NullString
		hhIDVal, tgVal sql.NullString
	)

	err := s.db.QueryRowContext(ctx, query, args...).Scan(
		&a.ID,
		&a.Fingerprint,
		&a.Source,
		&hhIDVal,
		&tgVal,
		&a.Category,
		&a.Payload,
		&pubStr,
		&procStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scan raw ad: %w", err)
	}

	if hhIDVal.Valid {
		a.HHID = hhIDVal.String
	}
	if tgVal.Valid {
		a.TGID = tgVal.String
	}
	if pubStr != "" {
		if t, err := ParseDBTime(pubStr); err == nil {
			a.PublishedAt = t
		}
	}
	if procStr.Valid {
		if t, err := ParseDBTime(procStr.String); err == nil {
			a.ProcessedAt = &t
		}
	}
	return &a, nil
}

// CountAdsBySourceSince counts raw ads from a given source processed or published after or at since time.
// If since is nil, counts all ads from the source.
func (s *Store) CountAdsBySourceSince(ctx context.Context, source string, since *time.Time) (int, error) {
	var count int
	var err error
	if since != nil {
		const query = `SELECT count(*) FROM ads WHERE source = ? AND (processed_at >= ? OR published_at >= ?);`
		timeStr := since.UTC().Format(time.RFC3339)
		err = s.db.QueryRowContext(ctx, query, source, timeStr, timeStr).Scan(&count)
	} else {
		const query = `SELECT count(*) FROM ads WHERE source = ?;`
		err = s.db.QueryRowContext(ctx, query, source).Scan(&count)
	}
	if err != nil {
		return 0, fmt.Errorf("count ads for source %s: %w", source, err)
	}
	return count, nil
}

// CountDistinctTelegramChannels returns count of unique Telegram channels recorded in ads.
func (s *Store) CountDistinctTelegramChannels(ctx context.Context) (int, error) {
	const query = `SELECT count(DISTINCT json_extract(payload, '$.channel_id')) FROM ads WHERE source = 'telegram';`
	var count int
	if err := s.db.QueryRowContext(ctx, query).Scan(&count); err != nil {
		return 0, fmt.Errorf("count distinct telegram channels: %w", err)
	}
	return count, nil
}

// CountDistinctTelegramFolders returns count of unique Telegram folders/categories recorded in ads.
func (s *Store) CountDistinctTelegramFolders(ctx context.Context) (int, error) {
	const query = `SELECT count(DISTINCT category) FROM ads WHERE source = 'telegram' AND category != '';`
	var count int
	if err := s.db.QueryRowContext(ctx, query).Scan(&count); err != nil {
		return 0, fmt.Errorf("count distinct telegram folders: %w", err)
	}
	return count, nil
}

// PurgeAd deletes an ad by its ID. Foreign keys with ON DELETE CASCADE will purge associated jobs.
func (s *Store) PurgeAd(ctx context.Context, id string) error {
	const query = `DELETE FROM ads WHERE id = ?;`
	if _, err := s.db.ExecContext(ctx, query, id); err != nil {
		return fmt.Errorf("purge ad %q: %w", id, err)
	}
	return nil
}

// MarkAdProcessed sets the processed_at timestamp on an ad row.
func (s *Store) MarkAdProcessed(ctx context.Context, id string) error {
	const query = `UPDATE ads SET processed_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now') WHERE id = ? AND (processed_at IS NULL OR processed_at = '');`
	if _, err := s.db.ExecContext(ctx, query, id); err != nil {
		return fmt.Errorf("mark ad processed %q: %w", id, err)
	}
	return nil
}

// GetRawAdsBetween retrieves raw ads published between since and until for a specific source.
func (s *Store) GetRawAdsBetween(ctx context.Context, since, until time.Time, source string) ([]model.RawAd, error) {
	sinceStr := since.UTC().Format(time.RFC3339)
	untilStr := until.UTC().Format(time.RFC3339)
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE source = ? AND published_at >= ? AND published_at <= ?
	ORDER BY published_at ASC;
	`
	rows, err := s.db.QueryContext(ctx, query, source, sinceStr, untilStr)
	if err != nil {
		return nil, fmt.Errorf("query raw ads between: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var result []model.RawAd
	for rows.Next() {
		var a model.RawAd
		var hhID, tgID, procStr sql.NullString
		var pubStr string
		if err := rows.Scan(&a.ID, &a.Fingerprint, &a.Source, &hhID, &tgID, &a.Category, &a.Payload, &pubStr, &procStr); err != nil {
			return nil, fmt.Errorf("scan raw ad: %w", err)
		}
		if hhID.Valid {
			a.HHID = hhID.String
		}
		if tgID.Valid {
			a.TGID = tgID.String
		}
		if procStr.Valid && procStr.String != "" {
			t, _ := time.Parse(time.RFC3339, procStr.String)
			a.ProcessedAt = &t
		}
		t, _ := time.Parse(time.RFC3339, pubStr)
		a.PublishedAt = t
		result = append(result, a)
	}
	return result, nil
}

// ResetRawAdsBetween resets processed_at and deletes associated jobs for raw ads published between since and until.
func (s *Store) ResetRawAdsBetween(ctx context.Context, since, until time.Time, source string) error {
	sinceStr := since.UTC().Format(time.RFC3339)
	untilStr := until.UTC().Format(time.RFC3339)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const delJobs = `
	DELETE FROM jobs WHERE ads_id IN (
		SELECT id FROM ads WHERE source = ? AND published_at >= ? AND published_at <= ?
	);
	`
	if _, err := tx.ExecContext(ctx, delJobs, source, sinceStr, untilStr); err != nil {
		return fmt.Errorf("delete jobs in range: %w", err)
	}

	const resetAds = `
	UPDATE ads SET processed_at = NULL
	WHERE source = ? AND published_at >= ? AND published_at <= ?;
	`
	if _, err := tx.ExecContext(ctx, resetAds, source, sinceStr, untilStr); err != nil {
		return fmt.Errorf("reset ads in range: %w", err)
	}

	return tx.Commit()
}

// --- Channel Watermarks ---

// LastMessageIDs returns the per-channel highest fetched message ID, used as
// the incremental ingestion watermark.
func (s *Store) LastMessageIDs(ctx context.Context) (map[int64]int64, error) {
	const query = `
SELECT channel_id, last_message_id FROM channel_state;
`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query channel state: %w", err)
	}
	defer func() { _ = rows.Close() }()

	ids := make(map[int64]int64)
	for rows.Next() {
		var channelID, lastID int64
		if err := rows.Scan(&channelID, &lastID); err != nil {
			return nil, fmt.Errorf("scan channel state: %w", err)
		}
		ids[channelID] = lastID
	}
	return ids, rows.Err()
}

// SaveLastMessageID advances the incremental ingestion watermark for a channel.
func (s *Store) SaveLastMessageID(ctx context.Context, channelID, messageID int64) error {
	const query = `
INSERT INTO channel_state (channel_id, last_message_id, updated_at)
VALUES (?, ?, ?)
ON CONFLICT(channel_id) DO UPDATE SET
	last_message_id = excluded.last_message_id,
	updated_at = excluded.updated_at;
`
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, query, channelID, messageID, now); err != nil {
		return fmt.Errorf("save channel state %d: %w", channelID, err)
	}
	return nil
}

// SaveChannelMetadata updates or inserts channel metadata (username, title).
func (s *Store) SaveChannelMetadata(ctx context.Context, channelID int64, username, title string) error {
	const query = `
INSERT INTO channel_state (channel_id, username, title, last_message_id, updated_at)
VALUES (?, ?, ?, 0, ?)
ON CONFLICT(channel_id) DO UPDATE SET
	username = CASE WHEN excluded.username != '' THEN excluded.username ELSE channel_state.username END,
	title = CASE WHEN excluded.title != '' THEN excluded.title ELSE channel_state.title END,
	updated_at = excluded.updated_at;
`
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, query, channelID, username, title, now); err != nil {
		return fmt.Errorf("save channel metadata %d: %w", channelID, err)
	}
	return nil
}

// GetChannelUsername retrieves the cached username for a channel ID.
func (s *Store) GetChannelUsername(ctx context.Context, channelID int64) (string, error) {
	const query = `SELECT username FROM channel_state WHERE channel_id = ?;`
	var u string
	err := s.db.QueryRowContext(ctx, query, channelID).Scan(&u)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return u, nil
}
