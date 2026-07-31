CREATE TABLE IF NOT EXISTS hh_sessions (
    telegram_id INTEGER PRIMARY KEY REFERENCES users (
        telegram_id
    ) ON DELETE CASCADE,
    cookies_json TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
