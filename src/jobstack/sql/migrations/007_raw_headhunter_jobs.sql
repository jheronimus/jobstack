CREATE TABLE IF NOT EXISTS raw_headhunter_jobs (
    vacancy_id TEXT PRIMARY KEY,
    payload_json TEXT NOT NULL,
    fetched_at TEXT NOT NULL,
    fingerprint TEXT NOT NULL
);
