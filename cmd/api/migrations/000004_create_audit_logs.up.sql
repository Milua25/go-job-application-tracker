CREATE TABLE IF NOT EXISTS audit_logs (
    id            UUID         PRIMARY KEY,
    actor_user_id UUID         REFERENCES users(id) ON DELETE SET NULL,
    actor_email   VARCHAR(254) NOT NULL DEFAULT '',
    method        VARCHAR(10)  NOT NULL,
    route         VARCHAR(255) NOT NULL,
    path          VARCHAR(2048) NOT NULL,
    resource_id   VARCHAR(255),
    status_code   INT          NOT NULL,
    ip_address    VARCHAR(64)  NOT NULL DEFAULT '',
    user_agent    VARCHAR(512) NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_actor_user_id ON audit_logs (actor_user_id);
CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs (created_at);
CREATE INDEX IF NOT EXISTS idx_audit_logs_route ON audit_logs (route);
