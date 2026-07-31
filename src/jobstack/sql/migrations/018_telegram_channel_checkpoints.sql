CREATE TABLE IF NOT EXISTS telegram_channel_checkpoints (
    channel_id INTEGER PRIMARY KEY,
    last_message_id INTEGER NOT NULL,
    updated_at TEXT NOT NULL
);
