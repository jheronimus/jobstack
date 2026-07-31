CREATE TABLE IF NOT EXISTS hh_collection_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL,
    started_at TEXT NOT NULL,
    completed_at TEXT,
    status TEXT NOT NULL,
    jobs_collected INTEGER DEFAULT 0,
    error_message TEXT
);
