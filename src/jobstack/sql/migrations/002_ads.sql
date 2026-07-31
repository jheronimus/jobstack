CREATE TABLE IF NOT EXISTS ads (
    fingerprint TEXT PRIMARY KEY,
    source_fingerprint TEXT,
    source TEXT NOT NULL,
    title TEXT,
    published_at TEXT NOT NULL,
    added_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    body TEXT NOT NULL,
    channel TEXT,
    employer TEXT,
    location TEXT,
    work_mode TEXT NOT NULL,
    salary TEXT,
    contacts TEXT NOT NULL,
    url TEXT,
    responsibilities TEXT
);
