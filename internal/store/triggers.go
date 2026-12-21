package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Trigger slot outcomes persisted in trigger_slots.
const (
	TriggerSlotCreated        = "created"
	TriggerSlotSkippedOverlap = "skipped_overlap"
)

// TriggerStateRecord is the persisted watermark for one station trigger.
type TriggerStateRecord struct {
	StationID         string
	TriggerID         string
	LastEvaluatedSlot time.Time
	UpdatedAt         time.Time
}

// TriggerSlotRecord is one evaluated trigger slot outcome.
type TriggerSlotRecord struct {
	StationID  string
	TriggerID  string
	Slot       time.Time
	Outcome    string
	TaskID     string
	RecordedAt time.Time
}

// TriggerRepo persists trigger watermarks and evaluated slot outcomes.
type TriggerRepo struct {
	q       querier
	dialect dialect
}

// Triggers returns the trigger repository on the store.
func (s *Store) Triggers() *TriggerRepo {
	return &TriggerRepo{q: s.db, dialect: s.dialect}
}

// Triggers returns the trigger repository bound to the transaction.
func (t *Tx) Triggers() *TriggerRepo {
	return &TriggerRepo{q: t.tx, dialect: t.dialect}
}

// GetState returns the watermark for (station_id, trigger_id), or ErrNotFound.
func (r *TriggerRepo) GetState(ctx context.Context, stationID, triggerID string) (*TriggerStateRecord, error) {
	var rec TriggerStateRecord
	err := r.q.QueryRowContext(ctx, `
		SELECT station_id, trigger_id, last_evaluated_slot, updated_at
		FROM trigger_state WHERE station_id = ? AND trigger_id = ?`,
		stationID, triggerID).Scan(&rec.StationID, &rec.TriggerID, &rec.LastEvaluatedSlot, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.LastEvaluatedSlot = rec.LastEvaluatedSlot.UTC()
	rec.UpdatedAt = rec.UpdatedAt.UTC()
	return &rec, nil
}

// SetState inserts or updates the watermark for a trigger.
func (r *TriggerRepo) SetState(ctx context.Context, rec *TriggerStateRecord) error {
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = nowUTC()
	}
	_, err := r.q.ExecContext(ctx, `
		INSERT INTO trigger_state (station_id, trigger_id, last_evaluated_slot, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(station_id, trigger_id) DO UPDATE SET
			last_evaluated_slot = excluded.last_evaluated_slot,
			updated_at          = excluded.updated_at`,
		rec.StationID, rec.TriggerID, rec.LastEvaluatedSlot.UTC(), rec.UpdatedAt.UTC())
	return err
}

// InsertSlot records a slot outcome. It returns false without error when a
// row for (station_id, trigger_id, slot) already exists.
func (r *TriggerRepo) InsertSlot(ctx context.Context, rec *TriggerSlotRecord) (bool, error) {
	if rec.RecordedAt.IsZero() {
		rec.RecordedAt = nowUTC()
	}
	_, err := r.q.ExecContext(ctx, `
		INSERT INTO trigger_slots (station_id, trigger_id, slot, outcome, task_id, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		rec.StationID, rec.TriggerID, rec.Slot.UTC(), rec.Outcome,
		nullStr(rec.TaskID), rec.RecordedAt.UTC())
	if err != nil {
		if r.dialect.IsUniqueViolation(err) {
			return false, nil
		}
		return false, fmt.Errorf("insert trigger slot: %w", err)
	}
	return true, nil
}

// HasActiveTask reports whether any non-terminal task exists for the given
// station and trigger provenance.
func (r *TriggerRepo) HasActiveTask(ctx context.Context, stationID, triggerID string) (bool, error) {
	var n int
	err := r.q.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM tasks
		WHERE destination_station_id = ? AND trigger_id = ?
		  AND state NOT IN ('completed', 'failed', 'cancelled')`,
		stationID, triggerID).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// GetSlot returns one slot record, or ErrNotFound.
func (r *TriggerRepo) GetSlot(ctx context.Context, stationID, triggerID string, slot time.Time) (*TriggerSlotRecord, error) {
	var rec TriggerSlotRecord
	var taskID sql.NullString
	err := r.q.QueryRowContext(ctx, `
		SELECT station_id, trigger_id, slot, outcome, task_id, recorded_at
		FROM trigger_slots WHERE station_id = ? AND trigger_id = ? AND slot = ?`,
		stationID, triggerID, slot.UTC()).Scan(
		&rec.StationID, &rec.TriggerID, &rec.Slot, &rec.Outcome, &taskID, &rec.RecordedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if taskID.Valid {
		rec.TaskID = taskID.String
	}
	rec.Slot = rec.Slot.UTC()
	rec.RecordedAt = rec.RecordedAt.UTC()
	return &rec, nil
}
