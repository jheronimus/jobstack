package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store manages persistence in SQLite.
type Store struct {
	db *sql.DB
}

// Open opens an SQLite database at the given path.
func Open(ctx context.Context, dsn string) (*Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite store: %w", err)
	}

	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite store: %w", err)
	}

	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = 5000; PRAGMA journal_mode = WAL;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("set pragmas: %w", err)
	}

	if dsn == ":memory:" {
		if err := initSchema(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("initialize store schema: %w", err)
		}
	}

	return &Store{db: db}, nil
}

// OpenInMemory opens an in-memory database for testing.
func OpenInMemory(ctx context.Context) (*Store, error) {
	return Open(ctx, ":memory:")
}

// OpenReadOnly opens an existing SQLite database in read-only mode.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?mode=ro&_busy_timeout=5000", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite store read-only: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping read-only sqlite store: %w", err)
	}
	return &Store{db: db}, nil
}

// InitSchema sets up tables and default settings on startup.
func (s *Store) InitSchema(ctx context.Context) error {
	return initSchema(ctx, s.db)
}

// DB returns the underlying sql.DB instance.
func (s *Store) DB() *sql.DB {
	return s.db
}

// Close terminates the underlying database connection pool.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// --- Settings ---

func (s *Store) SetSetting(ctx context.Context, key, val string) error {
	const query = `
	INSERT INTO settings (key, value, updated_at)
	VALUES (?, ?, ?)
	ON CONFLICT(key) DO UPDATE SET
		value = excluded.value,
		updated_at = excluded.updated_at;
	`
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, query, key, val, now)
	if err != nil {
		return fmt.Errorf("set setting %q: %w", key, err)
	}
	return nil
}

func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	const query = "SELECT value FROM settings WHERE key = ?;"
	var val string
	err := s.db.QueryRowContext(ctx, query, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get setting %q: %w", key, err)
	}
	return val, nil
}

func (s *Store) GetAllSettings(ctx context.Context) (map[string]string, error) {
	const query = "SELECT key, value FROM settings;"
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query all settings: %w", err)
	}
	defer rows.Close()

	settings := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("scan setting: %w", err)
		}
		settings[k] = v
	}
	return settings, rows.Err()
}

// ParseDBTime parses an ISO timestamp or SQLite format from the database.
func ParseDBTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, errors.New("empty timestamp string")
	}
	formats := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
	}
	for _, f := range formats {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized time format: %q", s)
}

// --- Schedule ---

func (s *Store) GetScheduleTask(ctx context.Context, taskName string) (*ScheduleItem, error) {
	const query = `
	SELECT task_name, last_run_at, last_status, last_result, last_count, is_enabled
	FROM schedule
	WHERE task_name = ?;
	`
	var (
		item       ScheduleItem
		lastRunStr sql.NullString
		lastStatus sql.NullString
		lastResult sql.NullString
		lastCount  sql.NullInt64
		isEnabled  int
	)
	err := s.db.QueryRowContext(ctx, query, taskName).Scan(
		&item.TaskName,
		&lastRunStr,
		&lastStatus,
		&lastResult,
		&lastCount,
		&isEnabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get schedule task %q: %w", taskName, err)
	}
	item.IsEnabled = isEnabled == 1
	if lastStatus.Valid {
		item.LastStatus = lastStatus.String
	}
	if lastResult.Valid {
		item.LastResult = lastResult.String
	}
	if lastCount.Valid {
		item.LastCount = int(lastCount.Int64)
	}
	if lastRunStr.Valid && lastRunStr.String != "" {
		if t, err := ParseDBTime(lastRunStr.String); err == nil {
			item.LastRunAt = &t
		}
	}
	return &item, nil
}

func (s *Store) GetAllScheduleTasks(ctx context.Context) (map[string]ScheduleItem, error) {
	const query = `
	SELECT task_name, last_run_at, last_status, last_result, last_count, is_enabled
	FROM schedule;
	`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query all schedule tasks: %w", err)
	}
	defer rows.Close()

	items := make(map[string]ScheduleItem)
	for rows.Next() {
		var (
			item       ScheduleItem
			lastRunStr sql.NullString
			lastStatus sql.NullString
			lastResult sql.NullString
			lastCount  sql.NullInt64
			isEnabled  int
		)
		if err := rows.Scan(&item.TaskName, &lastRunStr, &lastStatus, &lastResult, &lastCount, &isEnabled); err != nil {
			return nil, fmt.Errorf("scan schedule item: %w", err)
		}
		item.IsEnabled = isEnabled == 1
		if lastStatus.Valid {
			item.LastStatus = lastStatus.String
		}
		if lastResult.Valid {
			item.LastResult = lastResult.String
		}
		if lastCount.Valid {
			item.LastCount = int(lastCount.Int64)
		}
		if lastRunStr.Valid && lastRunStr.String != "" {
			if t, err := ParseDBTime(lastRunStr.String); err == nil {
				item.LastRunAt = &t
			}
		}
		items[item.TaskName] = item
	}
	return items, rows.Err()
}

func (s *Store) RecordTaskRun(ctx context.Context, taskName string, runAt time.Time, status string, result string, count int) error {
	const query = `
	INSERT INTO schedule (task_name, last_run_at, last_status, last_result, last_count, is_enabled)
	VALUES (?, ?, ?, ?, ?, 1)
	ON CONFLICT(task_name) DO UPDATE SET
		last_run_at = excluded.last_run_at,
		last_status = excluded.last_status,
		last_result = excluded.last_result,
		last_count = excluded.last_count;
	`
	runAtStr := runAt.UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, query, taskName, runAtStr, status, result, count)
	if err != nil {
		return fmt.Errorf("record task run %q: %w", taskName, err)
	}
	return nil
}

func (s *Store) UpdateScheduleLastRun(ctx context.Context, taskName string, lastRun time.Time) error {
	const query = `
	INSERT INTO schedule (task_name, last_run_at, last_status, is_enabled)
	VALUES (?, ?, 'success', 1)
	ON CONFLICT(task_name) DO UPDATE SET
		last_run_at = excluded.last_run_at,
		last_status = 'success';
	`
	lastRunStr := lastRun.UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, query, taskName, lastRunStr)
	if err != nil {
		return fmt.Errorf("update schedule last run %q: %w", taskName, err)
	}
	return nil
}

// --- Raw Ads & Telegram State ---

func (s *Store) SaveRawAds(ctx context.Context, ads []RawAd) (int, error) {
	if len(ads) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx save raw ads: %w", err)
	}
	defer tx.Rollback()

	const query = `
	INSERT INTO ads (id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		hh_id = CASE WHEN excluded.hh_id IS NOT NULL AND excluded.hh_id != '' THEN excluded.hh_id ELSE ads.hh_id END,
		tg_id = CASE WHEN excluded.tg_id IS NOT NULL AND excluded.tg_id != '' THEN excluded.tg_id ELSE ads.tg_id END,
		payload = excluded.payload;
	`
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return 0, fmt.Errorf("prepare save raw ads: %w", err)
	}
	defer stmt.Close()

	inserted := 0
	for _, ad := range ads {
		var procAt *string
		if ad.ProcessedAt != nil {
			str := ad.ProcessedAt.UTC().Format(time.RFC3339)
			procAt = &str
		}
		pubAt := ad.PublishedAt.UTC().Format(time.RFC3339)
		res, err := stmt.ExecContext(ctx, ad.ID, ad.Fingerprint, ad.Source, ad.HHID, ad.TGID, ad.Category, ad.Payload, pubAt, procAt)
		if err != nil {
			return 0, fmt.Errorf("save raw ad %q: %w", ad.ID, err)
		}
		if rows, _ := res.RowsAffected(); rows > 0 {
			inserted++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit save raw ads: %w", err)
	}
	return inserted, nil
}

func (s *Store) scanRawAd(ctx context.Context, query string, args ...any) (*RawAd, error) {
	var (
		ad          RawAd
		hhID        sql.NullString
		tgID        sql.NullString
		publishedAt string
		processedAt sql.NullString
	)
	err := s.db.QueryRowContext(ctx, query, args...).Scan(
		&ad.ID,
		&ad.Fingerprint,
		&ad.Source,
		&hhID,
		&tgID,
		&ad.Category,
		&ad.Payload,
		&publishedAt,
		&processedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if hhID.Valid {
		ad.HHID = hhID.String
	}
	if tgID.Valid {
		ad.TGID = tgID.String
	}
	if t, err := ParseDBTime(publishedAt); err == nil {
		ad.PublishedAt = t
	}
	if processedAt.Valid && processedAt.String != "" {
		if t, err := ParseDBTime(processedAt.String); err == nil {
			ad.ProcessedAt = &t
		}
	}
	return &ad, nil
}

func (s *Store) GetRawAd(ctx context.Context, id string) (*RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads WHERE id = ?;
	`
	return s.scanRawAd(ctx, query, id)
}

func (s *Store) GetAdByFingerprint(ctx context.Context, fingerprint string) (*RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads WHERE fingerprint = ? LIMIT 1;
	`
	return s.scanRawAd(ctx, query, fingerprint)
}

func (s *Store) GetAdByHHID(ctx context.Context, hhID string) (*RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads WHERE hh_id = ? OR id = ? LIMIT 1;
	`
	return s.scanRawAd(ctx, query, hhID, "hh:"+hhID)
}

func (s *Store) GetAdByTGID(ctx context.Context, tgID string) (*RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads WHERE tg_id = ? OR id = ? LIMIT 1;
	`
	return s.scanRawAd(ctx, query, tgID, "tg:"+tgID)
}

func (s *Store) AttachTGIDToHHAd(ctx context.Context, hhID, tgID string) error {
	const query = `
	UPDATE ads SET tg_id = ?
	WHERE (hh_id = ? OR id = ?) AND (tg_id IS NULL OR tg_id = '');
	`
	_, err := s.db.ExecContext(ctx, query, tgID, hhID, "hh:"+hhID)
	return err
}

// CountPendingRawAds returns the number of unprocessed raw ads.
func (s *Store) CountPendingRawAds(ctx context.Context) (int, error) {
	const query = `SELECT count(*) FROM ads WHERE processed_at IS NULL;`
	var count int
	if err := s.db.QueryRowContext(ctx, query).Scan(&count); err != nil {
		return 0, fmt.Errorf("count pending raw ads: %w", err)
	}
	return count, nil
}

func (s *Store) GetPendingRawAds(ctx context.Context, limit int) ([]RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE processed_at IS NULL
	ORDER BY published_at ASC
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query pending raw ads: %w", err)
	}
	defer rows.Close()

	var ads []RawAd
	for rows.Next() {
		var (
			ad          RawAd
			hhID        sql.NullString
			tgID        sql.NullString
			publishedAt string
			processedAt sql.NullString
		)
		if err := rows.Scan(
			&ad.ID,
			&ad.Fingerprint,
			&ad.Source,
			&hhID,
			&tgID,
			&ad.Category,
			&ad.Payload,
			&publishedAt,
			&processedAt,
		); err != nil {
			return nil, fmt.Errorf("scan pending raw ad: %w", err)
		}
		if hhID.Valid {
			ad.HHID = hhID.String
		}
		if tgID.Valid {
			ad.TGID = tgID.String
		}
		if t, err := ParseDBTime(publishedAt); err == nil {
			ad.PublishedAt = t
		}
		ads = append(ads, ad)
	}
	return ads, rows.Err()
}

func (s *Store) MarkAdsProcessed(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids)+1)
	args[0] = now
	for i, id := range ids {
		placeholders[i] = "?"
		args[i+1] = id
	}
	query := fmt.Sprintf("UPDATE ads SET processed_at = ? WHERE id IN (%s);", strings.Join(placeholders, ","))
	_, err := s.db.ExecContext(ctx, query, args...)
	return err
}

func (s *Store) MarkAdProcessed(ctx context.Context, id string) error {
	return s.MarkAdsProcessed(ctx, []string{id})
}

func (s *Store) UpdateRawAdPayload(ctx context.Context, id, payload string) error {
	const query = "UPDATE ads SET payload = ? WHERE id = ?;"
	_, err := s.db.ExecContext(ctx, query, payload, id)
	return err
}

func (s *Store) PurgeAd(ctx context.Context, id string) error {
	const query = "DELETE FROM ads WHERE id = ?;"
	_, err := s.db.ExecContext(ctx, query, id)
	return err
}

func (s *Store) CountAdsBySourceSince(ctx context.Context, source string, since *time.Time) (int, error) {
	query := "SELECT COUNT(*) FROM ads WHERE source = ?"
	args := []any{source}
	if since != nil {
		query += " AND published_at >= ?"
		args = append(args, since.UTC().Format(time.RFC3339))
	}
	var count int
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&count)
	return count, err
}

func (s *Store) CountDistinctTelegramChannels(ctx context.Context) (int, error) {
	const query = "SELECT COUNT(*) FROM channel_state;"
	var count int
	err := s.db.QueryRowContext(ctx, query).Scan(&count)
	return count, err
}

func (s *Store) CountDistinctTelegramFolders(ctx context.Context) (int, error) {
	const query = "SELECT COUNT(DISTINCT category) FROM ads WHERE source = 'telegram' AND category != '';"
	var count int
	err := s.db.QueryRowContext(ctx, query).Scan(&count)
	return count, err
}

func (s *Store) GetRawAdsBetween(ctx context.Context, since, until time.Time, source string) ([]RawAd, error) {
	query := `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE published_at >= ? AND published_at <= ?
	`
	args := []any{since.UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339)}
	if source != "" {
		query += " AND source = ?"
		args = append(args, source)
	}
	query += " ORDER BY published_at ASC;"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query raw ads between: %w", err)
	}
	defer rows.Close()

	var ads []RawAd
	for rows.Next() {
		var (
			ad          RawAd
			hhID        sql.NullString
			tgID        sql.NullString
			publishedAt string
			processedAt sql.NullString
		)
		if err := rows.Scan(&ad.ID, &ad.Fingerprint, &ad.Source, &hhID, &tgID, &ad.Category, &ad.Payload, &publishedAt, &processedAt); err != nil {
			return nil, fmt.Errorf("scan raw ad between: %w", err)
		}
		if hhID.Valid {
			ad.HHID = hhID.String
		}
		if tgID.Valid {
			ad.TGID = tgID.String
		}
		if t, err := ParseDBTime(publishedAt); err == nil {
			ad.PublishedAt = t
		}
		if processedAt.Valid && processedAt.String != "" {
			if t, err := ParseDBTime(processedAt.String); err == nil {
				ad.ProcessedAt = &t
			}
		}
		ads = append(ads, ad)
	}
	return ads, rows.Err()
}

func (s *Store) ResetRawAdsBetween(ctx context.Context, since, until time.Time, source string) error {
	query := "UPDATE ads SET processed_at = NULL WHERE published_at >= ? AND published_at <= ?"
	args := []any{since.UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339)}
	if source != "" {
		query += " AND source = ?"
		args = append(args, source)
	}
	_, err := s.db.ExecContext(ctx, query, args...)
	return err
}

func (s *Store) LastMessageIDs(ctx context.Context) (map[int64]int64, error) {
	const query = "SELECT channel_id, last_message_id FROM channel_state;"
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query channel state: %w", err)
	}
	defer rows.Close()

	result := make(map[int64]int64)
	for rows.Next() {
		var chID, msgID int64
		if err := rows.Scan(&chID, &msgID); err != nil {
			return nil, fmt.Errorf("scan channel state: %w", err)
		}
		result[chID] = msgID
	}
	return result, rows.Err()
}

func (s *Store) SaveLastMessageID(ctx context.Context, channelID, messageID int64) error {
	const query = `
	INSERT INTO channel_state (channel_id, last_message_id, updated_at)
	VALUES (?, ?, ?)
	ON CONFLICT(channel_id) DO UPDATE SET
		last_message_id = MAX(channel_state.last_message_id, excluded.last_message_id),
		updated_at = excluded.updated_at;
	`
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, query, channelID, messageID, now)
	return err
}

func (s *Store) SaveChannelMetadata(ctx context.Context, channelID int64, username, title string) error {
	const query = `
	INSERT INTO channel_state (channel_id, username, title, updated_at)
	VALUES (?, ?, ?, ?)
	ON CONFLICT(channel_id) DO UPDATE SET
		username = CASE WHEN excluded.username != '' THEN excluded.username ELSE channel_state.username END,
		title = CASE WHEN excluded.title != '' THEN excluded.title ELSE channel_state.title END,
		updated_at = excluded.updated_at;
	`
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, query, channelID, username, title, now)
	return err
}

func (s *Store) GetChannelUsername(ctx context.Context, channelID int64) (string, error) {
	const query = "SELECT username FROM channel_state WHERE channel_id = ?;"
	var username string
	err := s.db.QueryRowContext(ctx, query, channelID).Scan(&username)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return username, err
}

// GetChannelIDByUsername resolves a channel username to its stored channel ID,
// returning 0 when the username is unknown.
func (s *Store) GetChannelIDByUsername(ctx context.Context, username string) (int64, error) {
	const query = "SELECT channel_id FROM channel_state WHERE username = ?;"
	var id int64
	err := s.db.QueryRowContext(ctx, query, username).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (s *Store) GetLatestMessageID(ctx context.Context, channelID int64) (int64, error) {
	const query = "SELECT last_message_id FROM channel_state WHERE channel_id = ?;"
	var msgID int64
	err := s.db.QueryRowContext(ctx, query, channelID).Scan(&msgID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return msgID, err
}

// PruneChannelStateExcept deletes records from channel_state whose channel_id is not in keepIDs.
func (s *Store) PruneChannelStateExcept(ctx context.Context, keepIDs []int64) error {
	if len(keepIDs) == 0 {
		return nil
	}
	placeholders := make([]string, len(keepIDs))
	args := make([]any, len(keepIDs))
	for i, id := range keepIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := fmt.Sprintf("DELETE FROM channel_state WHERE channel_id NOT IN (%s);", strings.Join(placeholders, ","))
	_, err := s.db.ExecContext(ctx, query, args...)
	return err
}

// DeleteChannelState removes a channel from channel_state.
func (s *Store) DeleteChannelState(ctx context.Context, channelID int64) error {
	const query = "DELETE FROM channel_state WHERE channel_id = ?;"
	_, err := s.db.ExecContext(ctx, query, channelID)
	return err
}

// --- Jobs Persistence & Queries ---

func (s *Store) SaveJob(ctx context.Context, job Job) error {
	const query = `
	INSERT INTO jobs (ads_id, title, employer, location, work_mode, country, town, salary, body, extra_urls, fit_reason, is_target_role, is_engineering, is_entry_level, is_eligible, evaluated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(ads_id) DO UPDATE SET
		title = excluded.title,
		employer = excluded.employer,
		location = excluded.location,
		work_mode = excluded.work_mode,
		country = CASE WHEN excluded.country != '' THEN excluded.country ELSE jobs.country END,
		town = CASE WHEN excluded.town != '' THEN excluded.town ELSE jobs.town END,
		salary = excluded.salary,
		body = excluded.body,
		extra_urls = CASE WHEN excluded.extra_urls != '' THEN excluded.extra_urls ELSE jobs.extra_urls END,
		fit_reason = CASE WHEN excluded.fit_reason != '' THEN excluded.fit_reason ELSE jobs.fit_reason END,
		is_target_role = CASE WHEN excluded.evaluated_at IS NOT NULL THEN excluded.is_target_role ELSE jobs.is_target_role END,
		is_engineering = CASE WHEN excluded.evaluated_at IS NOT NULL THEN excluded.is_engineering ELSE jobs.is_engineering END,
		is_entry_level = CASE WHEN excluded.evaluated_at IS NOT NULL THEN excluded.is_entry_level ELSE jobs.is_entry_level END,
		is_eligible = CASE WHEN excluded.evaluated_at IS NOT NULL THEN excluded.is_eligible ELSE jobs.is_eligible END,
		evaluated_at = CASE WHEN excluded.evaluated_at IS NOT NULL THEN excluded.evaluated_at ELSE jobs.evaluated_at END;
	`
	var evalAt *string
	if job.EvaluatedAt != nil {
		str := job.EvaluatedAt.UTC().Format(time.RFC3339)
		evalAt = &str
	}
	_, err := s.db.ExecContext(ctx, query,
		job.AdsID,
		job.Title,
		job.Employer,
		job.Location,
		job.WorkMode,
		job.Country,
		job.Town,
		job.Salary,
		job.Body,
		job.ExtraURLs,
		job.FitReason,
		job.IsTargetRole,
		job.IsEngineering,
		job.IsEntryLevel,
		job.IsEligible,
		evalAt,
	)
	if err != nil {
		return fmt.Errorf("save job %q: %w", job.AdsID, err)
	}
	return nil
}

func (s *Store) SaveJobs(ctx context.Context, jobs []Job) (int, error) {
	if len(jobs) == 0 {
		return 0, nil
	}
	saved := 0
	for _, j := range jobs {
		if err := s.SaveJob(ctx, j); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}

func scanJob(scanner interface{ Scan(dest ...any) error }) (Job, error) {
	var (
		j             Job
		loc           sql.NullString
		wm            sql.NullString
		country       sql.NullString
		town          sql.NullString
		sal           sql.NullString
		fitReason     sql.NullString
		isTargetRole  sql.NullBool
		isEngineering sql.NullBool
		isEntryLevel  sql.NullBool
		isEligible    sql.NullBool
		evaluatedAt   sql.NullString
		extraURLs     sql.NullString
		hhID          sql.NullString
		tgID          sql.NullString
		source        sql.NullString
	)
	err := scanner.Scan(
		&j.AdsID,
		&j.Title,
		&j.Employer,
		&loc,
		&wm,
		&country,
		&town,
		&sal,
		&j.Body,
		&fitReason,
		&isTargetRole,
		&isEngineering,
		&isEntryLevel,
		&isEligible,
		&evaluatedAt,
		&extraURLs,
		&hhID,
		&tgID,
		&source,
	)
	if err != nil {
		return Job{}, err
	}
	if loc.Valid {
		j.Location = loc.String
	}
	if wm.Valid {
		j.WorkMode = wm.String
	}
	if country.Valid {
		j.Country = country.String
	}
	if town.Valid {
		j.Town = town.String
	}
	if sal.Valid {
		j.Salary = sal.String
	}
	if fitReason.Valid {
		j.FitReason = fitReason.String
	}
	if isTargetRole.Valid {
		j.IsTargetRole = isTargetRole.Bool
	}
	if isEngineering.Valid {
		j.IsEngineering = isEngineering.Bool
	}
	if isEntryLevel.Valid {
		j.IsEntryLevel = isEntryLevel.Bool
	}
	if isEligible.Valid {
		j.IsEligible = isEligible.Bool
	}
	if evaluatedAt.Valid && evaluatedAt.String != "" {
		if t, err := ParseDBTime(evaluatedAt.String); err == nil {
			j.EvaluatedAt = &t
		}
	}
	if extraURLs.Valid {
		j.ExtraURLs = extraURLs.String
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

const jobSelectBase = `
SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.country, j.town, j.salary, j.body,
       j.fit_reason, j.is_target_role, j.is_engineering, j.is_entry_level, j.is_eligible, j.evaluated_at,
       j.extra_urls, a.hh_id, a.tg_id, a.source
FROM jobs j
JOIN ads a ON j.ads_id = a.id
`

func (s *Store) GetJobByAdsID(ctx context.Context, adsID string) (*Job, error) {
	query := jobSelectBase + " WHERE j.ads_id = ?;"
	job, err := scanJob(s.db.QueryRowContext(ctx, query, adsID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get job by ads id %q: %w", adsID, err)
	}
	return &job, nil
}

func (s *Store) CountJobs(ctx context.Context) (int, error) {
	const query = "SELECT COUNT(*) FROM jobs;"
	var count int
	err := s.db.QueryRowContext(ctx, query).Scan(&count)
	return count, err
}

func (s *Store) CountUnevaluatedJobs(ctx context.Context) (int, error) {
	const query = "SELECT COUNT(*) FROM jobs WHERE evaluated_at IS NULL;"
	var count int
	err := s.db.QueryRowContext(ctx, query).Scan(&count)
	return count, err
}

func (s *Store) GetUnevaluatedJobs(ctx context.Context, limit int) ([]Job, error) {
	query := jobSelectBase + `
	WHERE j.evaluated_at IS NULL
	ORDER BY a.published_at ASC
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query unevaluated jobs: %w", err)
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan unevaluated job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *Store) GetJobsEvaluatedSince(ctx context.Context, since time.Time) ([]Job, error) {
	query := jobSelectBase + `
	WHERE j.evaluated_at >= ?
	ORDER BY j.evaluated_at ASC;
	`
	rows, err := s.db.QueryContext(ctx, query, since.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("query jobs evaluated since: %w", err)
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job evaluated since: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *Store) SaveJobEvaluations(ctx context.Context, evals []JobEval) error {
	if len(evals) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx save job evaluations: %w", err)
	}
	defer tx.Rollback()

	const query = `
	UPDATE jobs
	SET country = ?,
	    town = ?,
	    work_mode = ?,
	    is_target_role = ?,
	    is_engineering = ?,
	    is_entry_level = ?,
	    is_eligible = ?,
	    fit_reason = ?,
	    evaluated_at = ?
	WHERE ads_id = ?;
	`
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return fmt.Errorf("prepare save job evaluation: %w", err)
	}
	defer stmt.Close()

	for _, ev := range evals {
		evalAtStr := ev.EvaluatedAt.UTC().Format(time.RFC3339)
		_, err := stmt.ExecContext(ctx,
			ev.Country,
			ev.Town,
			ev.WorkMode,
			ev.IsTargetRole,
			ev.IsEngineering,
			ev.IsEntryLevel,
			ev.IsEligible,
			ev.FitReason,
			evalAtStr,
			ev.AdsID,
		)
		if err != nil {
			return fmt.Errorf("update job evaluation for %q: %w", ev.AdsID, err)
		}
	}
	return tx.Commit()
}

func (s *Store) GetJobs(ctx context.Context, limit int) ([]Job, error) {
	query := jobSelectBase + `
	ORDER BY a.published_at DESC
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query jobs: %w", err)
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *Store) GetAllJobs(ctx context.Context) ([]Job, error) {
	return s.GetJobs(ctx, 10000)
}

func (s *Store) GetEligibleJobs(ctx context.Context, limit int) ([]Job, error) {
	query := jobSelectBase + `
	WHERE j.is_eligible = 1
	ORDER BY a.published_at DESC
	LIMIT ?;
	`
	rows, err := s.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query eligible jobs: %w", err)
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan eligible job: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *Store) CountJobsSince(ctx context.Context, since *time.Time) (int, error) {
	query := "SELECT COUNT(*) FROM jobs j JOIN ads a ON j.ads_id = a.id"
	var args []any
	if since != nil {
		query += " WHERE a.published_at >= ?"
		args = append(args, since.UTC().Format(time.RFC3339))
	}
	var count int
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&count)
	return count, err
}

func (s *Store) GetJobsSince(ctx context.Context, since *time.Time, limit int) ([]Job, error) {
	query := jobSelectBase
	var args []any
	if since != nil {
		query += " WHERE a.published_at >= ?"
		args = append(args, since.UTC().Format(time.RFC3339))
	}
	query += " ORDER BY (j.evaluated_at IS NOT NULL) DESC, a.published_at ASC LIMIT ?;"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query jobs since: %w", err)
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job since: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *Store) GetJobsBetween(ctx context.Context, since, until *time.Time, limit int) ([]Job, error) {
	return s.getJobsBetween(ctx, since, until, nil, limit)
}

// GetJobsBetweenChannels behaves like GetJobsBetween but restricts results to
// jobs posted in the given Telegram channels (matched by tg_id prefix).
func (s *Store) GetJobsBetweenChannels(ctx context.Context, since, until *time.Time, channelIDs []int64, limit int) ([]Job, error) {
	return s.getJobsBetween(ctx, since, until, channelIDs, limit)
}

func (s *Store) getJobsBetween(ctx context.Context, since, until *time.Time, channelIDs []int64, limit int) ([]Job, error) {
	query := jobSelectBase
	var (
		conditions []string
		args       []any
	)
	if since != nil {
		conditions = append(conditions, "a.published_at >= ?")
		args = append(args, since.UTC().Format(time.RFC3339))
	}
	if until != nil {
		conditions = append(conditions, "a.published_at <= ?")
		args = append(args, until.UTC().Format(time.RFC3339))
	}
	if len(channelIDs) > 0 {
		channelConds := make([]string, 0, len(channelIDs))
		for _, id := range channelIDs {
			// tg_id is "<channelID>:<msgID>"; keep the "tg:" prefix variant for older rows.
			channelConds = append(channelConds, "a.tg_id LIKE ? OR a.tg_id LIKE ?")
			args = append(args, fmt.Sprintf("%d:%%", id), fmt.Sprintf("tg:%d:%%", id))
		}
		conditions = append(conditions, "("+strings.Join(channelConds, " OR ")+")")
	}
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY (j.evaluated_at IS NOT NULL) DESC, a.published_at ASC LIMIT ?;"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query jobs between: %w", err)
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job between: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (s *Store) GetLastEvaluatedInfo(ctx context.Context) (*time.Time, int, error) {
	const query = `
	SELECT MAX(evaluated_at), COUNT(evaluated_at)
	FROM jobs
	WHERE evaluated_at IS NOT NULL;
	`
	var (
		maxEvalStr sql.NullString
		count      int
	)
	err := s.db.QueryRowContext(ctx, query).Scan(&maxEvalStr, &count)
	if err != nil {
		return nil, 0, fmt.Errorf("query last evaluated info: %w", err)
	}
	if !maxEvalStr.Valid || maxEvalStr.String == "" {
		return nil, count, nil
	}
	t, err := ParseDBTime(maxEvalStr.String)
	if err != nil {
		return nil, count, nil
	}
	return &t, count, nil
}

func (s *Store) FindDuplicateJob(ctx context.Context, title, employer string, windowDays int) (*Job, error) {
	normTitle := CleanTextKey(title)
	normEmployer := CleanEmployerKey(employer)
	if normTitle == "" {
		return nil, nil
	}
	if windowDays <= 0 {
		windowDays = 14
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -windowDays).Format(time.RFC3339)

	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.country, j.town, j.salary, j.body,
	       j.fit_reason, j.is_target_role, j.is_engineering, j.is_entry_level, j.is_eligible, j.evaluated_at,
	       j.extra_urls, a.hh_id, a.tg_id, a.source
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE a.published_at >= ?
	ORDER BY (j.evaluated_at IS NOT NULL) DESC, a.published_at ASC;
	`
	rows, err := s.db.QueryContext(ctx, query, cutoff)
	if err != nil {
		return nil, fmt.Errorf("query candidates for duplicate job: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		cand, err := scanJob(rows)
		if err != nil {
			continue
		}
		cTitle := CleanTextKey(cand.Title)
		cEmp := CleanEmployerKey(cand.Employer)

		if MatchTitles(normTitle, cTitle) {
			if normEmployer != "" && cEmp != "" {
				if MatchEmployers(normEmployer, cEmp) {
					return &cand, nil
				}
			} else {
				return &cand, nil
			}
		}
	}
	return nil, nil
}

// HandleDuplicate checks if an existing job matches. If found, it attaches the new URL,
// marks the incoming ad as processed, and reports true.
func (s *Store) HandleDuplicate(ctx context.Context, adID, targetURL, title, employer string, windowDays int) (bool, error) {
	dup, err := s.FindDuplicateJob(ctx, title, employer, windowDays)
	if err != nil {
		return false, err
	}
	if dup != nil {
		_ = s.AttachDuplicateURL(ctx, dup.AdsID, targetURL)
		_ = s.MarkAdProcessed(ctx, adID)
		return true, nil
	}
	return false, nil
}

func (s *Store) AttachDuplicateURL(ctx context.Context, adsID, newURL string) error {
	newURL = strings.TrimSpace(newURL)
	if newURL == "" {
		return nil
	}
	const fetchQuery = "SELECT extra_urls FROM jobs WHERE ads_id = ?;"
	var current string
	err := s.db.QueryRowContext(ctx, fetchQuery, adsID).Scan(&current)
	if err != nil {
		return fmt.Errorf("fetch existing extra_urls for %q: %w", adsID, err)
	}
	existingList := strings.SplitSeq(current, ",")
	for u := range existingList {
		if strings.TrimSpace(u) == newURL {
			return nil
		}
	}
	var updated string
	if strings.TrimSpace(current) == "" {
		updated = newURL
	} else {
		updated = current + "," + newURL
	}
	const updateQuery = "UPDATE jobs SET extra_urls = ? WHERE ads_id = ?;"
	_, err = s.db.ExecContext(ctx, updateQuery, updated, adsID)
	return err
}

func (s *Store) DeduplicateJobs(ctx context.Context, windowDays int) (int, error) {
	if windowDays <= 0 {
		windowDays = 14
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -windowDays).Format(time.RFC3339)

	const query = `
	SELECT j.ads_id, j.title, j.employer, j.location, j.work_mode, j.country, j.town, j.salary, j.body,
	       j.fit_reason, j.is_target_role, j.is_engineering, j.is_entry_level, j.is_eligible, j.evaluated_at,
	       j.extra_urls, a.hh_id, a.tg_id, a.source
	FROM jobs j
	JOIN ads a ON j.ads_id = a.id
	WHERE a.published_at >= ?
	ORDER BY (j.evaluated_at IS NOT NULL) DESC, j.is_eligible DESC, a.published_at ASC;
	`
	rows, err := s.db.QueryContext(ctx, query, cutoff)
	if err != nil {
		return 0, fmt.Errorf("query deduplicate jobs: %w", err)
	}
	defer rows.Close()

	type jobCluster struct {
		canonical Job
	}
	clusters := make(map[string]*jobCluster)
	var duplicatesToDelete []string
	urlUpdates := make(map[string][]string)

	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return 0, fmt.Errorf("scan job for deduplicate: %w", err)
		}
		tKey := CleanTextKey(j.Title)
		eKey := CleanEmployerKey(j.Employer)
		matchFound := false

		for k, c := range clusters {
			cTitle := CleanTextKey(c.canonical.Title)
			cEmp := CleanEmployerKey(c.canonical.Employer)
			if MatchTitles(tKey, cTitle) {
				if (eKey != "" && cEmp != "" && MatchEmployers(eKey, cEmp)) || (eKey == "" || cEmp == "") {
					matchFound = true
					duplicatesToDelete = append(duplicatesToDelete, j.AdsID)
					var u string
					if j.HHID != "" {
						u = FormatHHURL(j.HHID)
					} else if j.TGID != "" {
						u = FormatTGURL(j.TGID)
					}
					if u != "" {
						urlUpdates[c.canonical.AdsID] = append(urlUpdates[c.canonical.AdsID], u)
					}
					for _, extra := range j.ExtraURLList() {
						urlUpdates[c.canonical.AdsID] = append(urlUpdates[c.canonical.AdsID], extra)
					}
					break
				}
			}
			_ = k
		}
		if !matchFound {
			key := fmt.Sprintf("%s|%s", tKey, eKey)
			clusters[key] = &jobCluster{canonical: j}
		}
	}

	if len(duplicatesToDelete) == 0 {
		return 0, nil
	}

	for canID, urls := range urlUpdates {
		for _, u := range urls {
			_ = s.AttachDuplicateURL(ctx, canID, u)
		}
	}

	for _, dupID := range duplicatesToDelete {
		_, _ = s.db.ExecContext(ctx, "DELETE FROM jobs WHERE ads_id = ?;", dupID)
	}
	return len(duplicatesToDelete), nil
}

// --- Digests ---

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
	return res.LastInsertId()
}

func (s *Store) GetLastDigest(ctx context.Context) (*Digest, error) {
	const query = `
	SELECT id, created_at, digest_text, status
	FROM digests
	ORDER BY id DESC
	LIMIT 1;
	`
	var (
		d       Digest
		timeStr string
	)
	err := s.db.QueryRowContext(ctx, query).Scan(&d.ID, &timeStr, &d.DigestText, &d.Status)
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

func (s *Store) GetLatestDigestTime(ctx context.Context) (*time.Time, error) {
	const query = "SELECT MAX(created_at) FROM digests;"
	var timeStr sql.NullString
	err := s.db.QueryRowContext(ctx, query).Scan(&timeStr)
	if err != nil {
		return nil, fmt.Errorf("query latest digest time: %w", err)
	}
	if !timeStr.Valid || timeStr.String == "" {
		return nil, nil
	}
	t, err := ParseDBTime(timeStr.String)
	if err != nil {
		return nil, fmt.Errorf("parse latest digest time %q: %w", timeStr.String, err)
	}
	return &t, nil
}

func (s *Store) CountDigests(ctx context.Context) (int, error) {
	const query = "SELECT COUNT(*) FROM digests;"
	var count int
	err := s.db.QueryRowContext(ctx, query).Scan(&count)
	return count, err
}

func (s *Store) GetPendingDigest(ctx context.Context) (*Digest, error) {
	const query = `
	SELECT id, created_at, digest_text, status
	FROM digests
	WHERE status = 'pending_delivery'
	ORDER BY id ASC
	LIMIT 1;
	`
	var (
		d       Digest
		timeStr string
	)
	err := s.db.QueryRowContext(ctx, query).Scan(&d.ID, &timeStr, &d.DigestText, &d.Status)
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

func (s *Store) UpdateDigestStatus(ctx context.Context, id int64, status string) error {
	const query = "UPDATE digests SET status = ? WHERE id = ?;"
	_, err := s.db.ExecContext(ctx, query, status, id)
	return err
}

func (s *Store) GetDigestByID(ctx context.Context, id int64) (*Digest, error) {
	const query = `
	SELECT id, created_at, digest_text, status
	FROM digests
	WHERE id = ?;
	`
	var (
		d       Digest
		timeStr string
	)
	err := s.db.QueryRowContext(ctx, query, id).Scan(&d.ID, &timeStr, &d.DigestText, &d.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query digest by id %d: %w", id, err)
	}
	if t, err := ParseDBTime(timeStr); err == nil {
		d.CreatedAt = t
	}
	return &d, nil
}

func (s *Store) GetDeliveredJobsHistory(ctx context.Context, windowDays int) (map[string]bool, error) {
	if windowDays <= 0 {
		windowDays = 7
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -windowDays).Format(time.RFC3339)
	const query = `
	SELECT digest_text
	FROM digests
	WHERE created_at >= ? AND status = 'delivered';
	`
	rows, err := s.db.QueryContext(ctx, query, cutoff)
	if err != nil {
		return nil, fmt.Errorf("query delivered digests: %w", err)
	}
	defer rows.Close()

	seen := make(map[string]bool)
	hhRegex := regexp.MustCompile(`https?://hh\.ru/vacancy/(\d+)`)
	tgRegex := regexp.MustCompile(`https?://t\.me/([a-zA-Z0-9_+]+)/(\d+)`)
	tgCRegex := regexp.MustCompile(`https?://t\.me/c/(\d+)/(\d+)`)

	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			continue
		}
		for _, m := range hhRegex.FindAllStringSubmatch(text, -1) {
			if len(m) >= 2 {
				seen["hh:"+m[1]] = true
			}
		}
		for _, m := range tgRegex.FindAllStringSubmatch(text, -1) {
			if len(m) >= 3 && m[1] != "c" {
				seen["tg:"+m[1]+":"+m[2]] = true
			}
		}
		for _, m := range tgCRegex.FindAllStringSubmatch(text, -1) {
			if len(m) >= 3 {
				seen["tg:"+m[1]+":"+m[2]] = true
			}
		}
	}
	return seen, rows.Err()
}

// --- Schema DDL & Init ---

const schemaDDL = `
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS ads (
    id TEXT PRIMARY KEY,
    fingerprint TEXT NOT NULL,
    source TEXT NOT NULL,
    hh_id TEXT,
    tg_id TEXT,
    category TEXT NOT NULL DEFAULT '',
    payload TEXT NOT NULL,
    published_at TEXT NOT NULL,
    processed_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_ads_fingerprint ON ads(fingerprint);
CREATE INDEX IF NOT EXISTS idx_ads_hh_id ON ads(hh_id) WHERE hh_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_ads_tg_id ON ads(tg_id) WHERE tg_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_ads_unprocessed ON ads(processed_at) WHERE processed_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_ads_published_at ON ads(published_at);

CREATE TABLE IF NOT EXISTS jobs (
    ads_id TEXT PRIMARY KEY REFERENCES ads(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    employer TEXT NOT NULL DEFAULT '',
    location TEXT DEFAULT '',
    work_mode TEXT DEFAULT '',
    country TEXT DEFAULT '',
    town TEXT DEFAULT '',
    salary TEXT DEFAULT '',
    body TEXT NOT NULL,
    extra_urls TEXT DEFAULT '',
    fit_reason TEXT DEFAULT '',
    is_target_role INTEGER,
    is_engineering INTEGER,
    is_entry_level INTEGER,
    is_eligible INTEGER,
    evaluated_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_jobs_unevaluated ON jobs(evaluated_at) WHERE evaluated_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_jobs_eligible ON jobs(is_eligible) WHERE is_eligible = 1;

CREATE TABLE IF NOT EXISTS digests (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at TEXT NOT NULL,
    digest_text TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'delivered'
);

CREATE INDEX IF NOT EXISTS idx_digests_created_at ON digests(created_at);

CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS schedule (
    task_name TEXT PRIMARY KEY,
    last_run_at TEXT,
    last_status TEXT,
    last_result TEXT,
    last_count INTEGER DEFAULT 0,
    is_enabled INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS channel_state (
    channel_id INTEGER PRIMARY KEY,
    username TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    last_message_id INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT ''
);
`

func initSchema(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, schemaDDL); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}

	const defaultSettings = `
	INSERT INTO settings (key, value, updated_at) VALUES
		('schedule', '11:00', datetime('now')),
		('telegram_token', '', datetime('now')),
		('telegram_chat_id', '', datetime('now')),
		('hh_queries', '', datetime('now')),
		('ai_look_for', 'Product Management, Marketing, Content, Growth, Tech/Digital roles', datetime('now')),
		('ai_avoid', 'Software Engineering, DevOps, MLM, crypto scams, cold outreach sales', datetime('now')),
		('ai_system_prompt', 'Ты строгий оценщик вакансий для кандидата на русском языке.', datetime('now')),
		('hh_auto_raise', 'true', datetime('now'))
	ON CONFLICT(key) DO NOTHING;
	`
	if _, err := db.ExecContext(ctx, defaultSettings); err != nil {
		return fmt.Errorf("init default settings: %w", err)
	}

	const defaultSchedule = `
	INSERT INTO schedule (task_name, last_run_at, last_status, last_result, last_count, is_enabled) VALUES
		('tg', NULL, NULL, NULL, 0, 1),
		('hh', NULL, NULL, NULL, 0, 1),
		('digest', NULL, NULL, NULL, 0, 1),
		('hh_raise', NULL, NULL, NULL, 0, 1)
	ON CONFLICT(task_name) DO NOTHING;
	`
	if _, err := db.ExecContext(ctx, defaultSchedule); err != nil {
		return fmt.Errorf("init default schedule: %w", err)
	}

	return nil
}
