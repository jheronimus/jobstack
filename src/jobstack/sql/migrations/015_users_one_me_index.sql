CREATE UNIQUE INDEX IF NOT EXISTS idx_users_one_me
ON users (is_me)
WHERE is_me = 1;
