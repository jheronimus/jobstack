package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SaveRawAds batch inserts raw ads, ignoring duplicates by id. Returns count of new rows.
func (s *Store) SaveRawAds(ctx context.Context, ads []RawAd) (int, error) {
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
func (s *Store) GetRawAd(ctx context.Context, id string) (*RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE id = ?
	LIMIT 1;
	`
	return s.scanRawAd(ctx, query, id)
}

// GetAdByFingerprint checks if an ad with the given SHA-256 fingerprint exists.
func (s *Store) GetAdByFingerprint(ctx context.Context, fingerprint string) (*RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE fingerprint = ?
	LIMIT 1;
	`
	return s.scanRawAd(ctx, query, fingerprint)
}

// GetAdByHHID retrieves an ad by its HeadHunter vacancy ID.
func (s *Store) GetAdByHHID(ctx context.Context, hhID string) (*RawAd, error) {
	const query = `
	SELECT id, fingerprint, source, hh_id, tg_id, category, payload, published_at, processed_at
	FROM ads
	WHERE hh_id = ?
	LIMIT 1;
	`
	return s.scanRawAd(ctx, query, hhID)
}

// GetAdByTGID retrieves an ad by its Telegram message ID (e.g. "channel:1234").
func (s *Store) GetAdByTGID(ctx context.Context, tgID string) (*RawAd, error) {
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
func (s *Store) GetPendingRawAds(ctx context.Context, limit int) ([]RawAd, error) {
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

	var result []RawAd
	for rows.Next() {
		var (
			a              RawAd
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
		if t, err := time.Parse(time.RFC3339, pubStr); err == nil {
			a.PublishedAt = t
		}
		if procStr.Valid {
			if t, err := time.Parse(time.RFC3339, procStr.String); err == nil {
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

	query := fmt.Sprintf("UPDATE ads SET processed_at = ? WHERE id IN (%s);", placeholders)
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


func (s *Store) scanRawAd(ctx context.Context, query string, args ...any) (*RawAd, error) {
	var (
		a              RawAd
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
	if t, err := time.Parse(time.RFC3339, pubStr); err == nil {
		a.PublishedAt = t
	}
	if procStr.Valid {
		if t, err := time.Parse(time.RFC3339, procStr.String); err == nil {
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
	const query = `UPDATE ads SET processed_at = datetime('now') WHERE id = ?;`
	if _, err := s.db.ExecContext(ctx, query, id); err != nil {
		return fmt.Errorf("mark ad processed %q: %w", id, err)
	}
	return nil
}

