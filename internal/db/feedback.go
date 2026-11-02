package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"

	"jobstack/internal/model"
)

// CandidateJob is a normalized job, not yet reviewed in the leaderboard,
// together with when its source ad was processed (retrieved).
type CandidateJob struct {
	model.Job
	ProcessedAt time.Time
}

// AddVerdict records a human swipe verdict for an ad, upserting on conflict.
func (s *Store) AddVerdict(ctx context.Context, verdict model.LeaderboardVerdict) error {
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
func (s *Store) ReportBug(ctx context.Context, bug model.BugReport) error {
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
func (s *Store) GetLeaderboardVerdict(ctx context.Context, adsID string) (*model.LeaderboardVerdict, error) {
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
	t, _ := ParseDBTime(revStr)
	return &model.LeaderboardVerdict{AdsID: adsIDOut, Verdict: verdict == 1, ReviewedAt: t}, nil
}

// BugReportByAdsID retrieves the stored bug note for an ad, or nil if none.
func (s *Store) BugReportByAdsID(ctx context.Context, adsID string) (*model.BugReport, error) {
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
	t, _ := ParseDBTime(filedStr)
	return &model.BugReport{AdsID: adsIDOut, Note: note, FiledAt: t}, nil
}

// GetServableJobs retrieves normalized jobs whose ads were
// processed at or after since, excluding any ad already present in the
// leaderboard or bugs tables, ordered new-processed-first.
// Serves both Telegram and HeadHunter vacancies.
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

// CountServableJobs returns how many normalized jobs are still awaiting
// review since the given cutoff, excluding leaderboard and bugs entries.
func (s *Store) CountServableJobs(ctx context.Context, since time.Time) (int, error) {
	const query = `
	SELECT count(*)
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE a.processed_at IS NOT NULL
	  AND a.processed_at >= ?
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
	if processedAt.Valid {
		if t, err := ParseDBTime(processedAt.String); err == nil {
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

// --- Digests ---

// SaveDigest persists a delivered digest record into the digests table.
func (s *Store) SaveDigest(ctx context.Context, text, status string) (int64, error) {
	if status == "" {
		status = "delivered"
	}
	now := time.Now().UTC().Format(time.RFC3339)

	const query = `
	INSERT INTO digests (created_at, digest_text, status)
	VALUES (?, ?, ?);
	`
	res, err := s.db.ExecContext(ctx, query, now, text, status)
	if err != nil {
		return 0, fmt.Errorf("insert digest: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("get last insert id: %w", err)
	}
	return id, nil
}

// GetLastDigest retrieves the most recently created digest record.
func (s *Store) GetLastDigest(ctx context.Context) (*model.Digest, error) {
	const query = `
	SELECT id, created_at, digest_text, status
	FROM digests
	ORDER BY id DESC
	LIMIT 1;
	`
	var (
		d       model.Digest
		timeStr string
	)

	err := s.db.QueryRowContext(ctx, query).Scan(
		&d.ID,
		&timeStr,
		&d.DigestText,
		&d.Status,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query last digest: %w", err)
	}

	if t, err := ParseDBTime(timeStr); err == nil {
		d.CreatedAt = t
	}

	return &d, nil
}

// GetLatestDigestTime returns the timestamp of the most recent digest if any.
func (s *Store) GetLatestDigestTime(ctx context.Context) (*time.Time, error) {
	last, err := s.GetLastDigest(ctx)
	if err != nil || last == nil {
		return nil, err
	}
	return &last.CreatedAt, nil
}

// CountDigests returns total number of digests created.
func (s *Store) CountDigests(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM digests;").Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count digests: %w", err)
	}
	return count, nil
}

// GetPendingDigest retrieves the earliest digest awaiting delivery, or nil if none.
func (s *Store) GetPendingDigest(ctx context.Context) (*model.Digest, error) {
	const query = `
	SELECT id, created_at, digest_text, status
	FROM digests
	WHERE status = 'pending_delivery'
	ORDER BY id ASC
	LIMIT 1;
	`
	var (
		d       model.Digest
		timeStr string
	)

	err := s.db.QueryRowContext(ctx, query).Scan(
		&d.ID,
		&timeStr,
		&d.DigestText,
		&d.Status,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query pending digest: %w", err)
	}

	if t, err := ParseDBTime(timeStr); err == nil {
		d.CreatedAt = t
	}

	return &d, nil
}

// UpdateDigestStatus updates the delivery status of a digest by ID.
func (s *Store) UpdateDigestStatus(ctx context.Context, id int64, status string) error {
	const query = `
	UPDATE digests
	SET status = ?
	WHERE id = ?;
	`
	_, err := s.db.ExecContext(ctx, query, status, id)
	if err != nil {
		return fmt.Errorf("update digest status: %w", err)
	}
	return nil
}

// GetDigestByID retrieves a specific digest by ID.
func (s *Store) GetDigestByID(ctx context.Context, id int64) (*model.Digest, error) {
	const query = `
	SELECT id, created_at, digest_text, status
	FROM digests
	WHERE id = ?;
	`
	var (
		d       model.Digest
		timeStr string
	)

	err := s.db.QueryRowContext(ctx, query, id).Scan(
		&d.ID,
		&timeStr,
		&d.DigestText,
		&d.Status,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query digest by id: %w", err)
	}

	if t, err := ParseDBTime(timeStr); err == nil {
		d.CreatedAt = t
	}

	return &d, nil
}

var (
	digestLinkRegex  = regexp.MustCompile(`<a\s+[^>]*href=["']([^"']+)["']`)
	digestHHIDRegex  = regexp.MustCompile(`/vacancy/(\d+)`)
	digestEntryRegex = regexp.MustCompile(`<b><a\s+[^>]*href=["'][^"']+["']>([^<]+?)\s*\(\d+%\)</a></b>.*?·\s*([^·\n]+)`)
)

func extractDigestKeys(text string, seen map[string]bool) {
	for _, m := range digestLinkRegex.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			u := strings.TrimSpace(m[1])
			if u != "" {
				seen[u] = true
				if idMatch := digestHHIDRegex.FindStringSubmatch(u); len(idMatch) > 1 {
					seen[idMatch[1]] = true
					seen["hh:"+idMatch[1]] = true
				}
			}
		}
	}
	for _, m := range digestEntryRegex.FindAllStringSubmatch(text, -1) {
		if len(m) > 2 {
			title := html.UnescapeString(strings.TrimSpace(m[1]))
			employer := html.UnescapeString(strings.TrimSpace(m[2]))
			tKey := model.CleanTextKey(title)
			eKey := model.CleanEmployerKey(employer)
			if tKey != "" && eKey != "" {
				seen[tKey+"|"+eKey] = true
			}
		}
	}
}

// GetDeliveredJobsHistory retrieves unique identifiers (URLs, HH IDs, normalized title+employer keys)
// for all jobs delivered in digests within the specified number of days.
func (s *Store) GetDeliveredJobsHistory(ctx context.Context, windowDays int) (map[string]bool, error) {
	if windowDays <= 0 {
		windowDays = 14
	}
	const query = `
	SELECT digest_text
	FROM digests
	WHERE created_at >= datetime('now', printf('-%d days', ?))
	  AND status = 'delivered'
	ORDER BY id DESC;
	`
	rows, err := s.db.QueryContext(ctx, query, windowDays)
	if err != nil {
		return nil, fmt.Errorf("query delivered digests: %w", err)
	}
	defer func() { _ = rows.Close() }()

	seen := make(map[string]bool)
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, fmt.Errorf("scan digest text: %w", err)
		}
		extractDigestKeys(text, seen)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate delivered digests: %w", err)
	}
	return seen, nil
}
