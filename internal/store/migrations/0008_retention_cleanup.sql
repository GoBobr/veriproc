-- +migrate Up 0008 retention cleanup
--
-- Scoped retention: station retention overrides snapshot, durable cleanup
-- intents/attempts for filesystem deletion behind a worker boundary.

ALTER TABLE station_revisions ADD COLUMN declared_retention TEXT NOT NULL DEFAULT '';

CREATE TABLE cleanup_intents (
    intent_id        TEXT PRIMARY KEY,
    dedupe_key       TEXT NOT NULL,
    kind             TEXT NOT NULL CHECK (kind IN ('working_root', 'orphan_root', 'archive_entry')),
    station_id       TEXT,
    archive_id       TEXT,
    task_id          TEXT,
    run_id           TEXT,
    target_path      TEXT NOT NULL,
    state            TEXT NOT NULL CHECK (state IN ('pending', 'claimed', 'completed')),
    attempts         INTEGER NOT NULL DEFAULT 0,
    claim_token      TEXT,
    claim_expires_at TIMESTAMP,
    last_error       TEXT,
    created_at       TIMESTAMP NOT NULL,
    updated_at       TIMESTAMP NOT NULL,
    completed_at     TIMESTAMP
);

CREATE UNIQUE INDEX idx_cleanup_intents_active_dedupe
    ON cleanup_intents (dedupe_key)
    WHERE state IN ('pending', 'claimed');
CREATE INDEX idx_cleanup_intents_state ON cleanup_intents (state, created_at);
CREATE INDEX idx_cleanup_intents_station ON cleanup_intents (station_id);
CREATE INDEX idx_cleanup_intents_archive ON cleanup_intents (archive_id);

CREATE TABLE cleanup_attempts (
    attempt_id     TEXT PRIMARY KEY,
    intent_id      TEXT NOT NULL REFERENCES cleanup_intents (intent_id) ON DELETE CASCADE,
    attempt_no     INTEGER NOT NULL,
    claim_token    TEXT NOT NULL,
    state          TEXT NOT NULL CHECK (state IN ('claimed', 'succeeded', 'failed')),
    failure_stage  TEXT,
    failure_reason TEXT,
    outcome        TEXT,
    recorded_at    TIMESTAMP NOT NULL,
    completed_at   TIMESTAMP,
    UNIQUE (intent_id, attempt_no)
);

CREATE INDEX idx_cleanup_attempts_intent ON cleanup_attempts (intent_id);
CREATE INDEX idx_cleanup_attempts_state ON cleanup_attempts (state);
