CREATE TABLE IF NOT EXISTS users (
    telegram_id INTEGER PRIMARY KEY,
    telegram_name TEXT,
    full_name TEXT,
    status TEXT NOT NULL CHECK (status IN ('pending', 'approved', 'blocked')),
    is_me INTEGER NOT NULL DEFAULT 0 CHECK (is_me IN (0, 1))
);
