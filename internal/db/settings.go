package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// SetSetting writes or updates a setting in the settings table.
func (s *Store) SetSetting(ctx context.Context, key, val string) error {
	const query = `
	INSERT INTO settings (key, value, updated_at)
	VALUES (?, ?, ?)
	ON CONFLICT(key) DO UPDATE SET
		value = excluded.value,
		updated_at = excluded.updated_at;
	`
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, query, key, val, now); err != nil {
		return fmt.Errorf("set setting %q: %w", key, err)
	}
	return nil
}

// GetSetting retrieves a setting value by key.
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var val string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?;", key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get setting %q: %w", key, err)
	}
	return val, nil
}

// GetAllSettings returns all key-value pairs from the settings table.
func (s *Store) GetAllSettings(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key, value FROM settings;")
	if err != nil {
		return nil, fmt.Errorf("query settings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("scan setting: %w", err)
		}
		result[k] = v
	}
	return result, rows.Err()
}

// SaveProvider inserts or updates an LLM provider configuration.
func (s *Store) SaveProvider(ctx context.Context, p Provider) error {
	now := time.Now().UTC().Format(time.RFC3339)
	isActive := 1
	if !p.IsActive {
		isActive = 0
	}

	var targetID int64
	if p.ID > 0 {
		targetID = p.ID
	}

	// Check if a provider with this name already exists
	var existingID int64
	err := s.db.QueryRowContext(ctx, "SELECT id FROM providers WHERE name = ?", p.Name).Scan(&existingID)
	if err == nil && existingID > 0 {
		targetID = existingID
	}

	if targetID > 0 {
		const query = `
		UPDATE providers SET name = ?, endpoint = ?, model = ?, api_key = ?, priority = ?, is_active = ?, updated_at = ?
		WHERE id = ?;
		`
		_, err := s.db.ExecContext(ctx, query, p.Name, p.Endpoint, p.Model, p.APIKey, p.Priority, isActive, now, targetID)
		if err != nil {
			return fmt.Errorf("update provider: %w", err)
		}
	} else {
		const query = `
		INSERT INTO providers (name, endpoint, model, api_key, priority, is_active, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?);
		`
		res, err := s.db.ExecContext(ctx, query, p.Name, p.Endpoint, p.Model, p.APIKey, p.Priority, isActive, now)
		if err != nil {
			return fmt.Errorf("insert provider: %w", err)
		}
		targetID, _ = res.LastInsertId()
	}

	// If saving an active provider with priority 1 (primary), demote other active providers that have priority <= 1
	if p.IsActive && p.Priority == 1 && targetID > 0 {
		const demoteQuery = `
		UPDATE providers SET priority = priority + 1, updated_at = ?
		WHERE id != ? AND priority <= 1 AND is_active = 1;
		`
		_, _ = s.db.ExecContext(ctx, demoteQuery, now, targetID)
	}

	return nil
}

// GetActiveProviders returns all active providers ordered by priority.
func (s *Store) GetActiveProviders(ctx context.Context) ([]Provider, error) {
	const query = `
	SELECT id, name, endpoint, model, api_key, priority, is_active, updated_at
	FROM providers
	WHERE is_active = 1
	ORDER BY priority ASC, updated_at DESC, id DESC;
	`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query active providers: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var providers []Provider
	for rows.Next() {
		var (
			p        Provider
			isActive int
			updStr   string
		)
		if err := rows.Scan(&p.ID, &p.Name, &p.Endpoint, &p.Model, &p.APIKey, &p.Priority, &isActive, &updStr); err != nil {
			return nil, fmt.Errorf("scan provider: %w", err)
		}
		p.IsActive = isActive == 1
		if t, err := time.Parse(time.RFC3339, updStr); err == nil {
			p.UpdatedAt = t
		}
		providers = append(providers, p)
	}
	return providers, rows.Err()
}
