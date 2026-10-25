package db

import (
	"context"
	"fmt"
	"time"
)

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
