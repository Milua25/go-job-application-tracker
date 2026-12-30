-- The user's decision about a job. A job without a row is still undecided.
CREATE TABLE IF NOT EXISTS autopilot_reviews (
    job_id         UUID        PRIMARY KEY REFERENCES autopilot_jobs(id) ON DELETE CASCADE,
    decision       VARCHAR(16) NOT NULL CHECK (decision IN ('approved', 'skipped', 'applied')),
    application_id UUID        REFERENCES job_applications(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
