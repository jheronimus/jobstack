package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// GetScheduleTask retrieves the schedule record for the given task name.
func (s *Store) GetScheduleTask(ctx context.Context, taskName string) (*ScheduleItem, error) {
	const query = `
	SELECT task_name, period, interval_hours, first_run_time, last_run_at, is_enabled
	FROM schedule
	WHERE task_name = ?
	LIMIT 1;
	`
	var (
		item       ScheduleItem
		lastRunStr sql.NullString
		isEnabled  int
	)

	err := s.db.QueryRowContext(ctx, query, taskName).Scan(
		&item.TaskName,
		&item.Period,
		&item.IntervalHours,
		&item.FirstRunTime,
		&lastRunStr,
		&isEnabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query schedule task %q: %w", taskName, err)
	}

	item.IsEnabled = isEnabled == 1
	if lastRunStr.Valid && lastRunStr.String != "" {
		if t, err := time.Parse(time.RFC3339, lastRunStr.String); err == nil {
			item.LastRunAt = &t
		}
	}

	return &item, nil
}

// UpdateScheduleLastRun updates the last_run_at timestamp for a scheduled task.
func (s *Store) UpdateScheduleLastRun(ctx context.Context, taskName string, lastRun time.Time) error {
	timeStr := lastRun.UTC().Format(time.RFC3339)
	const query = `
	INSERT INTO schedule (task_name, period, interval_hours, first_run_time, last_run_at, is_enabled)
	VALUES (?, 'daily', 24, '11:00', ?, 1)
	ON CONFLICT(task_name) DO UPDATE SET
		last_run_at = excluded.last_run_at;
	`
	_, err := s.db.ExecContext(ctx, query, taskName, timeStr)
	if err != nil {
		return fmt.Errorf("update schedule last run %q: %w", taskName, err)
	}
	return nil
}
