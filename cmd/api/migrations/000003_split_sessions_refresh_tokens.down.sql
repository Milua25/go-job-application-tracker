DROP TABLE IF EXISTS refresh_tokens;

ALTER TABLE sessions ADD COLUMN IF NOT EXISTS refresh_token VARCHAR(512) NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_refresh_token_unique ON sessions (refresh_token);
ALTER TABLE sessions ALTER COLUMN refresh_token DROP DEFAULT;
