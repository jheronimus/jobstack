package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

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

	if t, err := time.Parse(time.RFC3339, timeStr); err == nil {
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
