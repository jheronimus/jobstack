CREATE TABLE IF NOT EXISTS digests (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    telegram_id INTEGER NOT NULL REFERENCES users (
        telegram_id
    ) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    digest_text TEXT NOT NULL
);
