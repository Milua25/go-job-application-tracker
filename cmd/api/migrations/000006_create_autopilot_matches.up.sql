CREATE TABLE IF NOT EXISTS autopilot_matches (
    id              UUID        PRIMARY KEY,
    job_id          UUID        NOT NULL REFERENCES autopilot_jobs(id) ON DELETE CASCADE,
    job_hash        CHAR(64)    NOT NULL,
    resume_hash     CHAR(64)    NOT NULL,
    model           VARCHAR(64) NOT NULL,
    score           SMALLINT    NOT NULL CHECK (score BETWEEN 0 AND 100),
    reasons         JSONB       NOT NULL,
    requirements    JSONB       NOT NULL,
    changes         JSONB,
    resume_md_path  TEXT        NOT NULL DEFAULT '',
    resume_pdf_path TEXT        NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- A job is scored again only when the posting or the resume changes.
    UNIQUE (job_id, job_hash, resume_hash)
);
