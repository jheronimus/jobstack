CREATE INDEX IF NOT EXISTS idx_pipeline_runs_user_id
ON pipeline_runs (user_id, id);
