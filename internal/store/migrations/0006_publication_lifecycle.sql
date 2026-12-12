-- Publication lifecycle: durable staging/async publication, retry attempts,
-- and run finalization/failure stages. Additive only; existing rows keep
-- their meaning and default to the safe `verify` policy.

ALTER TABLE runs ADD COLUMN finalization_stage TEXT;
ALTER TABLE runs ADD COLUMN failure_stage TEXT;

CREATE INDEX idx_runs_finalization_stage ON runs (finalization_stage);
CREATE INDEX idx_runs_failure_stage ON runs (failure_stage);

ALTER TABLE rolling_archive_publications ADD COLUMN on_existing TEXT NOT NULL DEFAULT 'verify';
ALTER TABLE rolling_archive_publications ADD COLUMN attempt_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE rolling_archive_publications ADD COLUMN last_attempt_at TIMESTAMP;
ALTER TABLE rolling_archive_publications ADD COLUMN failure_stage TEXT;
ALTER TABLE rolling_archive_publications ADD COLUMN verification_outcome TEXT;
ALTER TABLE rolling_archive_publications ADD COLUMN previous_target_metadata TEXT;
ALTER TABLE rolling_archive_publications ADD COLUMN requested_at TIMESTAMP;
ALTER TABLE rolling_archive_publications ADD COLUMN requested_by TEXT;
ALTER TABLE rolling_archive_publications ADD COLUMN request_reason TEXT;
ALTER TABLE rolling_archive_publications ADD COLUMN request_force INTEGER NOT NULL DEFAULT 0;

CREATE TABLE publication_attempts (
    attempt_id              TEXT PRIMARY KEY,
    publication_id          TEXT NOT NULL,
    attempt_number          INTEGER NOT NULL,
    claim_token             TEXT NOT NULL,
    state                   TEXT NOT NULL, -- in_progress | succeeded | failed
    on_existing             TEXT NOT NULL DEFAULT 'verify',
    actor                   TEXT,
    reason                  TEXT,
    forced                  INTEGER NOT NULL DEFAULT 0,
    failure_stage           TEXT,
    failure_reason          TEXT,
    verification_outcome    TEXT,
    source_identity         TEXT, -- JSON object
    staging_identity        TEXT, -- JSON object
    target_identity         TEXT, -- JSON object
    previous_target_metadata TEXT, -- JSON object
    new_target_metadata     TEXT, -- JSON object
    downstream_refs         TEXT, -- JSON array
    created_at              TIMESTAMP NOT NULL,
    completed_at            TIMESTAMP,
    UNIQUE (publication_id, attempt_number),
    UNIQUE (claim_token),
    FOREIGN KEY (publication_id) REFERENCES rolling_archive_publications(publication_id)
);

CREATE INDEX idx_publication_attempts_pub ON publication_attempts (publication_id, attempt_number DESC);
CREATE INDEX idx_publication_attempts_state ON publication_attempts (state);
CREATE INDEX idx_publication_attempts_created ON publication_attempts (created_at DESC);