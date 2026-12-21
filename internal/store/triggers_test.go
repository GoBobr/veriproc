package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestTriggerRepo_StateAndSlotIdempotency(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	slot := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)

	if _, err := s.Triggers().GetState(ctx, "watch", "scan"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetState missing err = %v, want ErrNotFound", err)
	}
	if err := s.Triggers().SetState(ctx, &TriggerStateRecord{
		StationID: "watch", TriggerID: "scan", LastEvaluatedSlot: slot,
	}); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	st, err := s.Triggers().GetState(ctx, "watch", "scan")
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	if !st.LastEvaluatedSlot.Equal(slot) {
		t.Fatalf("watermark = %v, want %v", st.LastEvaluatedSlot, slot)
	}

	rec := &TriggerSlotRecord{
		StationID: "watch", TriggerID: "scan", Slot: slot,
		Outcome: TriggerSlotCreated, TaskID: "watch-task-1",
	}
	inserted, err := s.Triggers().InsertSlot(ctx, rec)
	if err != nil || !inserted {
		t.Fatalf("first InsertSlot = %v, %v; want true, nil", inserted, err)
	}
	inserted, err = s.Triggers().InsertSlot(ctx, &TriggerSlotRecord{
		StationID: "watch", TriggerID: "scan", Slot: slot,
		Outcome: TriggerSlotCreated, TaskID: "watch-task-2",
	})
	if err != nil || inserted {
		t.Fatalf("duplicate InsertSlot = %v, %v; want false, nil", inserted, err)
	}
	got, err := s.Triggers().GetSlot(ctx, "watch", "scan", slot)
	if err != nil {
		t.Fatalf("GetSlot: %v", err)
	}
	if got.TaskID != "watch-task-1" || got.Outcome != TriggerSlotCreated {
		t.Fatalf("slot = %+v, want original task", got)
	}

	skipped, err := s.Triggers().InsertSlot(ctx, &TriggerSlotRecord{
		StationID: "watch", TriggerID: "scan",
		Slot: slot.Add(10 * time.Second), Outcome: TriggerSlotSkippedOverlap,
	})
	if err != nil || !skipped {
		t.Fatalf("skipped InsertSlot = %v, %v", skipped, err)
	}
	got, err = s.Triggers().GetSlot(ctx, "watch", "scan", slot.Add(10*time.Second))
	if err != nil {
		t.Fatalf("GetSlot skipped: %v", err)
	}
	if got.Outcome != TriggerSlotSkippedOverlap || got.TaskID != "" {
		t.Fatalf("skipped slot = %+v", got)
	}
}

func TestTriggerRepo_TxCommitAndRollback(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	slot := time.Date(2026, 12, 21, 17, 0, 0, 0, time.UTC)
	err := s.InTx(ctx, func(tx *Tx) error {
		if _, err := tx.Triggers().InsertSlot(ctx, &TriggerSlotRecord{
			StationID: "watch", TriggerID: "scan", Slot: slot,
			Outcome: TriggerSlotCreated, TaskID: "t1",
		}); err != nil {
			return err
		}
		return errors.New("force rollback")
	})
	if err == nil {
		t.Fatal("expected rollback error")
	}
	if _, err := s.Triggers().GetSlot(ctx, "watch", "scan", slot); !errors.Is(err, ErrNotFound) {
		t.Fatalf("slot after rollback err = %v, want ErrNotFound", err)
	}
}

func TestMigrate_ScheduleTriggersPreservesExistingRows(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "veriproc.db")
	s, err := Open("sqlite://" + dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	applyMigrationsThrough(t, s, "0006_publication_lifecycle.sql")

	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	if _, err := s.DB().ExecContext(ctx, `INSERT INTO station_revisions
		(revision_id, station_id, station_name, content_hash, schema_version, effective_at, created_at)
		VALUES ('rev-1', 'station-a', 'Station A', 'hash-1', 'v1', ?, ?)`, now, now); err != nil {
		t.Fatalf("seed revision: %v", err)
	}
	if _, err := s.DB().ExecContext(ctx, `INSERT INTO tasks
		(task_id, schema_version, destination_station_id, window_start, window_end, routing_content, routing_content_hash, submission_origin, state, created_at)
		VALUES ('task-1', 'v1', 'station-a', ?, ?, '{}', 'hash', 'client', 'accepted', ?)`, now, now, now); err != nil {
		t.Fatalf("seed task: %v", err)
	}

	if err := Migrate(ctx, s); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	rev, err := s.Stations().Get(ctx, "rev-1")
	if err != nil {
		t.Fatalf("station revision after migrate: %v", err)
	}
	if rev.DeclaredTriggers != "" {
		t.Fatalf("declared_triggers = %q, want empty", rev.DeclaredTriggers)
	}
	task, err := s.Tasks().Get(ctx, "task-1")
	if err != nil {
		t.Fatalf("task after migrate: %v", err)
	}
	if task.TriggerID != "" || task.ScheduledSlot.Valid {
		t.Fatalf("task trigger provenance = %q/%v, want empty", task.TriggerID, task.ScheduledSlot)
	}
	var states, slots int
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM trigger_state`).Scan(&states); err != nil {
		t.Fatalf("count trigger_state: %v", err)
	}
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM trigger_slots`).Scan(&slots); err != nil {
		t.Fatalf("count trigger_slots: %v", err)
	}
	if states != 0 || slots != 0 {
		t.Fatalf("trigger tables rows = %d/%d, want 0/0", states, slots)
	}
}
