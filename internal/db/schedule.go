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
	SELECT task_name, period, interval_hours, first_run_time, last_run_at, COALESCE(last_status, ''), COALESCE(last_result, ''), COALESCE(last_count, 0), is_enabled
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
		&item.LastStatus,
		&item.LastResult,
		&item.LastCount,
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

// GetAllScheduleTasks retrieves all schedule records mapped by task_name.
func (s *Store) GetAllScheduleTasks(ctx context.Context) (map[string]ScheduleItem, error) {
	const query = `
	SELECT task_name, period, interval_hours, first_run_time, last_run_at, COALESCE(last_status, ''), COALESCE(last_result, ''), COALESCE(last_count, 0), is_enabled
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
			isEnabled  int
		)
		if err := rows.Scan(
			&item.TaskName,
			&item.Period,
			&item.IntervalHours,
			&item.FirstRunTime,
			&lastRunStr,
			&item.LastStatus,
			&item.LastResult,
			&item.LastCount,
			&isEnabled,
		); err != nil {
			return nil, fmt.Errorf("scan schedule task: %w", err)
		}
		item.IsEnabled = isEnabled == 1
		if lastRunStr.Valid && lastRunStr.String != "" {
			if t, err := time.Parse(time.RFC3339, lastRunStr.String); err == nil {
				item.LastRunAt = &t
			}
		}
		items[item.TaskName] = item
	}
	return items, nil
}

// RecordTaskRun persists the execution outcome, timestamp, and processed item count for a task.
func (s *Store) RecordTaskRun(ctx context.Context, taskName string, runAt time.Time, status string, result string, count int) error {
	timeStr := runAt.UTC().Format(time.RFC3339)
	const query = `
	INSERT INTO schedule (task_name, period, interval_hours, first_run_time, last_run_at, last_status, last_result, last_count, is_enabled)
	VALUES (?, 'interval', 1, '00:00', ?, ?, ?, ?, 1)
	ON CONFLICT(task_name) DO UPDATE SET
		last_run_at = excluded.last_run_at,
		last_status = excluded.last_status,
		last_result = excluded.last_result,
		last_count = excluded.last_count;
	`
	_, err := s.db.ExecContext(ctx, query, taskName, timeStr, status, result, count)
	if err != nil {
		return fmt.Errorf("record task run %q: %w", taskName, err)
	}
	return nil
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
