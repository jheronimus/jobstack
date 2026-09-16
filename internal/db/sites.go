package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CompanySite represents a company career website source for vacancy ingestion.
type CompanySite struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	URL           string     `json:"url"`
	APIURL        string     `json:"api_url,omitempty"`
	ParserType    string     `json:"parser_type"` // "json_api", "schema_ld", "html"
	IsEnabled     bool       `json:"is_enabled"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	LastJobsCount int        `json:"last_jobs_count"`
	LastError     string     `json:"last_error,omitempty"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// ListCompanySites returns all configured company career sites ordered by name.
func (s *Store) ListCompanySites(ctx context.Context) ([]CompanySite, error) {
	const query = `
	SELECT id, name, url, api_url, parser_type, is_enabled, last_run_at, last_jobs_count, last_error, updated_at
	FROM company_sites
	ORDER BY name ASC;
	`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list company sites: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var sites []CompanySite
	for rows.Next() {
		var (
			cs         CompanySite
			apiURLVal  *string
			lastRunVal *string
			lastErrVal *string
			updatedVal string
			isEnabled  int
		)
		err := rows.Scan(
			&cs.ID,
			&cs.Name,
			&cs.URL,
			&apiURLVal,
			&cs.ParserType,
			&isEnabled,
			&lastRunVal,
			&cs.LastJobsCount,
			&lastErrVal,
			&updatedVal,
		)
		if err != nil {
			return nil, fmt.Errorf("scan company site: %w", err)
		}
		if apiURLVal != nil {
			cs.APIURL = *apiURLVal
		}
		if lastErrVal != nil {
			cs.LastError = *lastErrVal
		}
		cs.IsEnabled = isEnabled == 1
		if lastRunVal != nil && *lastRunVal != "" {
			if t, err := parseFlexibleTime(*lastRunVal); err == nil {
				cs.LastRunAt = &t
			}
		}
		if updatedVal != "" {
			if t, err := parseFlexibleTime(updatedVal); err == nil {
				cs.UpdatedAt = t
			}
		}
		sites = append(sites, cs)
	}
	return sites, rows.Err()
}

// GetCompanySite retrieves a company site by ID.
func (s *Store) GetCompanySite(ctx context.Context, id string) (*CompanySite, error) {
	const query = `
	SELECT id, name, url, api_url, parser_type, is_enabled, last_run_at, last_jobs_count, last_error, updated_at
	FROM company_sites
	WHERE id = ?
	LIMIT 1;
	`
	var (
		cs         CompanySite
		apiURLVal  *string
		lastRunVal *string
		lastErrVal *string
		updatedVal string
		isEnabled  int
	)
	err := s.db.QueryRowContext(ctx, query, id).Scan(
		&cs.ID,
		&cs.Name,
		&cs.URL,
		&apiURLVal,
		&cs.ParserType,
		&isEnabled,
		&lastRunVal,
		&cs.LastJobsCount,
		&lastErrVal,
		&updatedVal,
	)
	if err != nil {
		return nil, err
	}
	if apiURLVal != nil {
		cs.APIURL = *apiURLVal
	}
	if lastErrVal != nil {
		cs.LastError = *lastErrVal
	}
	cs.IsEnabled = isEnabled == 1
	if lastRunVal != nil && *lastRunVal != "" {
		if t, err := parseFlexibleTime(*lastRunVal); err == nil {
			cs.LastRunAt = &t
		}
	}
	if updatedVal != "" {
		if t, err := parseFlexibleTime(updatedVal); err == nil {
			cs.UpdatedAt = t
		}
	}
	return &cs, nil
}

// SaveCompanySite inserts or updates a company career site.
func (s *Store) SaveCompanySite(ctx context.Context, cs CompanySite) error {
	const query = `
	INSERT INTO company_sites (id, name, url, api_url, parser_type, is_enabled, last_run_at, last_jobs_count, last_error, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, datetime('now'))
	ON CONFLICT(id) DO UPDATE SET
		name = excluded.name,
		url = excluded.url,
		api_url = excluded.api_url,
		parser_type = excluded.parser_type,
		is_enabled = excluded.is_enabled,
		updated_at = datetime('now');
	`
	isEnabled := 0
	if cs.IsEnabled {
		isEnabled = 1
	}
	var lastRunStr *string
	if cs.LastRunAt != nil {
		tStr := cs.LastRunAt.UTC().Format(time.RFC3339)
		lastRunStr = &tStr
	}

	_, err := s.db.ExecContext(ctx, query,
		cs.ID,
		cs.Name,
		cs.URL,
		cs.APIURL,
		cs.ParserType,
		isEnabled,
		lastRunStr,
		cs.LastJobsCount,
		cs.LastError,
	)
	if err != nil {
		return fmt.Errorf("save company site %q: %w", cs.ID, err)
	}
	return nil
}

// SetCompanySiteEnabled toggles whether a company site is actively fetched.
func (s *Store) SetCompanySiteEnabled(ctx context.Context, id string, enabled bool) error {
	const query = `UPDATE company_sites SET is_enabled = ?, updated_at = datetime('now') WHERE id = ?;`
	val := 0
	if enabled {
		val = 1
	}
	res, err := s.db.ExecContext(ctx, query, val, id)
	if err != nil {
		return fmt.Errorf("set company site enabled: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil || rows == 0 {
		return fmt.Errorf("company site %q not found", id)
	}
	return nil
}

// parseFlexibleTime tries parsing RFC3339, SQLite datetime, or common formats.
func parseFlexibleTime(val string) (time.Time, error) {
	val = strings.TrimSpace(val)
	if val == "" {
		return time.Time{}, errors.New("empty time string")
	}
	formats := []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, f := range formats {
		if t, err := time.Parse(f, val); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unable to parse time: %s", val)
}

// RecordCompanySiteRun updates the runtime status and stats of a site crawl.
func (s *Store) RecordCompanySiteRun(ctx context.Context, id string, jobsCount int, errStr string) error {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	const query = `
	UPDATE company_sites
	SET last_run_at = ?,
	    last_jobs_count = ?,
	    last_error = ?,
	    updated_at = ?
	WHERE id = ?;
	`
	_, err := s.db.ExecContext(ctx, query, nowStr, jobsCount, errStr, nowStr, id)
	if err != nil {
		return fmt.Errorf("record company site run: %w", err)
	}
	return nil
}

// HasRecentJob checks whether a job with matching employer and title was saved within daysLimit days.
func (s *Store) HasRecentJob(ctx context.Context, employer, title string, daysLimit int) (bool, error) {
	if daysLimit <= 0 {
		daysLimit = 3
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -daysLimit).Format(time.RFC3339)
	empClean := strings.ToLower(strings.TrimSpace(employer))
	titleClean := strings.ToLower(strings.TrimSpace(title))

	const query = `
	SELECT j.employer, j.title
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE a.published_at >= ?;
	`
	rows, err := s.db.QueryContext(ctx, query, cutoff)
	if err != nil {
		return false, fmt.Errorf("query recent jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			rowEmp   string
			rowTitle string
		)
		if err := rows.Scan(&rowEmp, &rowTitle); err == nil {
			if strings.ToLower(strings.TrimSpace(rowEmp)) == empClean &&
				strings.ToLower(strings.TrimSpace(rowTitle)) == titleClean {
				return true, nil
			}
		}
	}
	return false, rows.Err()
}
