CREATE TABLE IF NOT EXISTS user_prefs (
    telegram_id INTEGER PRIMARY KEY REFERENCES users (
        telegram_id
    ) ON DELETE CASCADE,
    custom_prompt TEXT NOT NULL
);
