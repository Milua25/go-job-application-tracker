CREATE TABLE IF NOT EXISTS users (
    id                UUID        PRIMARY KEY,
    email             VARCHAR(254) NOT NULL,
    password_hash     TEXT         NOT NULL,
    first_name        VARCHAR(50)  NOT NULL,
    last_name         VARCHAR(50)  NOT NULL,
    timezone          TEXT        NOT NULL DEFAULT 'UTC',
    is_active         BOOLEAN     NOT NULL DEFAULT TRUE,
    email_verified_at TIMESTAMPTZ,
    is_admin          BOOLEAN     NOT NULL DEFAULT FALSE,
    last_login_at     TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at        TIMESTAMPTZ
);

-- Enforce uniqueness only on active (non-deleted) rows so soft-deleted
-- emails can be re-registered.
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_active ON users (email)
    WHERE deleted_at IS NULL;
