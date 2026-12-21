-- +migrate Up 0007 schedule triggers
--
-- Station-declared cron triggers: frozen trigger snapshot on station
-- revisions, trigger provenance on tasks, per-trigger watermarks, and an
-- idempotent slot ledger.

ALTER TABLE station_revisions ADD COLUMN declared_triggers TEXT NOT NULL DEFAULT '';

ALTER TABLE tasks ADD COLUMN trigger_id TEXT;
ALTER TABLE tasks ADD COLUMN scheduled_slot TIMESTAMP;

CREATE TABLE trigger_state (
    station_id          TEXT NOT NULL,
    trigger_id          TEXT NOT NULL,
    last_evaluated_slot TIMESTAMP NOT NULL,
    updated_at          TIMESTAMP NOT NULL,
    PRIMARY KEY (station_id, trigger_id)
);

CREATE TABLE trigger_slots (
    station_id  TEXT NOT NULL,
    trigger_id  TEXT NOT NULL,
    slot        TIMESTAMP NOT NULL,
    outcome     TEXT NOT NULL,
    task_id     TEXT,
    recorded_at TIMESTAMP NOT NULL,
    PRIMARY KEY (station_id, trigger_id, slot)
);

CREATE INDEX idx_trigger_slots_task ON trigger_slots (task_id);
