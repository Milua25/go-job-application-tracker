CREATE TABLE IF NOT EXISTS autopilot_jobs (
    id                    UUID          PRIMARY KEY,
    source                VARCHAR(32)   NOT NULL,
    external_id           VARCHAR(1024) NOT NULL,
    title                 TEXT          NOT NULL,
    company               TEXT          NOT NULL DEFAULT '',
    location              TEXT          NOT NULL DEFAULT '',
    is_remote             BOOLEAN       NOT NULL DEFAULT FALSE,
    url                   TEXT          NOT NULL DEFAULT '',
    apply_url             TEXT          NOT NULL DEFAULT '',
    publisher             TEXT          NOT NULL DEFAULT '',
    description           TEXT          NOT NULL DEFAULT '',
    description_status    VARCHAR(32)   NOT NULL
        CHECK (description_status IN ('full', 'needs_description')),
    description_is_manual BOOLEAN       NOT NULL DEFAULT FALSE,
    content_hash          CHAR(64)      NOT NULL,
    fingerprint           VARCHAR(64)   NOT NULL DEFAULT '',
    possible_duplicate_of UUID          REFERENCES autopilot_jobs(id) ON DELETE SET NULL,
    posted_at             TIMESTAMPTZ,
    last_seen_at          TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    created_at            TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    UNIQUE (source, external_id)
);

-- Cross-source duplicate lookup.
CREATE INDEX IF NOT EXISTS idx_autopilot_jobs_fingerprint ON autopilot_jobs (fingerprint)
    WHERE fingerprint <> '';
CREATE INDEX IF NOT EXISTS idx_autopilot_jobs_description_status ON autopilot_jobs (description_status);
