-- Split the single sessions table into a long-lived "family" (sessions)
-- and a per-token rotation chain (refresh_tokens). This is required to
-- detect refresh token reuse: each issued token is recorded and marked
-- used_at when rotated, so a token presented again after being consumed
-- can be recognised as a replay instead of a plain invalid token.

DROP INDEX IF EXISTS idx_sessions_refresh_token;

ALTER TABLE sessions DROP COLUMN IF EXISTS refresh_token;

CREATE TABLE IF NOT EXISTS refresh_tokens (
    id          UUID         PRIMARY KEY,
    session_id  UUID         NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    token_hash  VARCHAR(512) NOT NULL UNIQUE,
    used_at     TIMESTAMPTZ,
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    expires_at  TIMESTAMPTZ  NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_refresh_tokens_session_id ON refresh_tokens (session_id);
CREATE INDEX IF NOT EXISTS idx_refresh_tokens_expires_at ON refresh_tokens (expires_at);
