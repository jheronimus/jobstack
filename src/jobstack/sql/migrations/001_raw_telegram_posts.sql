CREATE TABLE IF NOT EXISTS raw_telegram_posts (
    channel_id INTEGER,
    message_id INTEGER,
    folder TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    fetched_at TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    PRIMARY KEY (channel_id, message_id)
);
