CREATE TABLE IF NOT EXISTS global_settings (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    openai_endpoint TEXT NOT NULL,
    openai_api_key TEXT NOT NULL,
    openai_model TEXT NOT NULL,
    filter_prompt TEXT NOT NULL,
    classify_prompt TEXT NOT NULL,
    collection_run_at TEXT NOT NULL DEFAULT '00:05',
    collection_repeat_hours INTEGER DEFAULT 1,
    pipeline_run_at TEXT NOT NULL DEFAULT '10:00',
    pipeline_repeat_hours INTEGER,
    hh_collection_run_at TEXT NOT NULL DEFAULT '08:00',
    hh_collection_repeat_hours INTEGER,
    hh_raise_run_at TEXT NOT NULL DEFAULT '07:00',
    hh_raise_repeat_hours INTEGER,
    hh_refresh_run_at TEXT NOT NULL DEFAULT '12:00',
    hh_refresh_repeat_hours INTEGER,
    hh_search_queries_json TEXT NOT NULL DEFAULT '[]'
);
