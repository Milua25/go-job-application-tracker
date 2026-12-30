-- The core of the application tables in the schema design. Links to companies,
-- job types and work modes can be added once those tables exist.
CREATE TABLE application_statuses (
    id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    label       VARCHAR(100) NOT NULL UNIQUE,
    color_hex   CHAR(7)      NOT NULL,
    sort_order  SMALLINT     NOT NULL,
    is_terminal BOOLEAN      NOT NULL DEFAULT FALSE
);

INSERT INTO application_statuses (label, color_hex, sort_order, is_terminal) VALUES
    ('Bookmarked',          '#6B7280', 1, FALSE),
    ('Applied',             '#3B82F6', 2, FALSE),
    ('Phone Screen',        '#06B6D4', 3, FALSE),
    ('Technical Interview', '#8B5CF6', 4, FALSE),
    ('Final Interview',     '#F59E0B', 5, FALSE),
    ('Offer',               '#10B981', 6, TRUE),
    ('Rejected',            '#EF4444', 7, TRUE),
    ('Withdrawn',           '#9CA3AF', 8, TRUE);

CREATE TABLE job_applications (
    id               UUID         PRIMARY KEY,
    user_id          UUID         NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status_id        UUID         NOT NULL REFERENCES application_statuses(id),
    job_title        VARCHAR(300) NOT NULL,
    job_url          VARCHAR(2048),
    salary_min       INTEGER,
    salary_max       INTEGER,
    currency_code    CHAR(3),
    excitement_score SMALLINT     CHECK (excitement_score BETWEEN 1 AND 5),
    notes            TEXT,
    applied_at       DATE,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    deleted_at       TIMESTAMPTZ,
    CHECK (salary_min <= salary_max)
);

CREATE INDEX idx_applications_user_id ON job_applications (user_id);
CREATE INDEX idx_applications_user_status ON job_applications (user_id, status_id);
CREATE INDEX idx_applications_applied_at ON job_applications (user_id, applied_at DESC);
CREATE INDEX idx_applications_deleted_at ON job_applications (deleted_at) WHERE deleted_at IS NULL;

-- Append-only: rows are never updated.
CREATE TABLE application_status_history (
    id             UUID        PRIMARY KEY,
    application_id UUID        NOT NULL REFERENCES job_applications(id) ON DELETE CASCADE,
    status_id      UUID        NOT NULL REFERENCES application_statuses(id),
    notes          TEXT,
    changed_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    changed_by     UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE
);

CREATE INDEX idx_status_history_application ON application_status_history (application_id, changed_at DESC);
CREATE INDEX idx_status_history_status ON application_status_history (status_id);
