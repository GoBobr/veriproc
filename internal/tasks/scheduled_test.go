package tasks_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/tasks"
)

func TestService_ScheduledSlotIdempotencyAndWatermark(t *testing.T) {
	ctx := context.Background()
	svc, st := newSvc(t)
	slot := time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)
	in := validInput()
	in.Force = true
	in.ScheduleTriggerID = "tick"
	in.ScheduledSlot = slot
	in.ScheduleWatermark = slot

	res, err := svc.Submit(ctx, in)
	if err != nil {
		t.Fatalf("first scheduled submit: %v", err)
	}
	if !res.Created {
		t.Fatal("first submit Created = false")
	}
	if res.Task.TriggerID != "tick" || !res.Task.ScheduledSlot.Valid || !res.Task.ScheduledSlot.Time.Equal(slot) {
		t.Fatalf("provenance = %q/%v", res.Task.TriggerID, res.Task.ScheduledSlot)
	}
	// Re-evaluating the same slot, even with force, must not create a task.
	if _, err := svc.Submit(ctx, in); !errors.Is(err, tasks.ErrTriggerSlotEvaluated) {
		t.Fatalf("duplicate slot err = %v, want ErrTriggerSlotEvaluated", err)
	}
	page, err := st.Tasks().List(ctx, store.ListFilter{Limit: 50})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("tasks = %d, want 1", len(page.Items))
	}
	slotRec, err := st.Triggers().GetSlot(ctx, "SCENE-L2", "tick", slot)
	if err != nil {
		t.Fatalf("GetSlot: %v", err)
	}
	if slotRec.TaskID != res.Task.TaskID || slotRec.Outcome != store.TriggerSlotCreated {
		t.Fatalf("slot record = %+v", slotRec)
	}
	state, err := st.Triggers().GetState(ctx, "SCENE-L2", "tick")
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	if !state.LastEvaluatedSlot.Equal(slot) {
		t.Fatalf("watermark = %v, want %v", state.LastEvaluatedSlot, slot)
	}
}

func TestService_ScheduledTaskAndSlotCommitAtomically(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "atomic.db")
	st, err := store.Open("sqlite://" + dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := store.Migrate(ctx, st); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	reg := stations.NewRegistry()
	if err := reg.Seed(ctx, st, stations.Spec{
		StationID: "SCENE-L2", StationName: "SCE_2",
		ContentHash: "sha256:scene-l2", SchemaVersion: "veriproc.station/v1",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	now := time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)
	svc := tasks.NewService(st, reg, fixedClock(now), func() string { return "abcdef" })
	slot1 := now
	slot2 := now.Add(10 * time.Second)
	base := tasks.SubmitInput{
		Destination:       tasks.Destination{StationID: "SCENE-L2"},
		Window:            tasks.Window{Start: time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)},
		Force:             true,
		ScheduleTriggerID: "tick",
	}
	in1 := base
	in1.ScheduledSlot = slot1
	in1.ScheduleWatermark = slot1
	res, err := svc.Submit(ctx, in1)
	if err != nil {
		t.Fatalf("submit slot1: %v", err)
	}
	if res.Task.TriggerID != "tick" {
		t.Fatalf("manual provenance missing: %+v", res.Task)
	}
	// Second slot gets the same task id (fixed clock + id factory) so the task
	// insert collides; the slot and watermark must roll back with the task.
	in2 := base
	in2.ScheduledSlot = slot2
	in2.ScheduleWatermark = slot2
	if _, err := svc.Submit(ctx, in2); err == nil {
		t.Fatal("expected task id conflict for second slot")
	}
	if _, err := st.Triggers().GetSlot(ctx, "SCENE-L2", "tick", slot2); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("slot2 err = %v, want ErrNotFound after rollback", err)
	}
	state, err := st.Triggers().GetState(ctx, "SCENE-L2", "tick")
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	if !state.LastEvaluatedSlot.Equal(slot1) {
		t.Fatalf("watermark = %v, want slot1 %v", state.LastEvaluatedSlot, slot1)
	}
}

func TestService_ManualTaskHasNoTriggerProvenance(t *testing.T) {
	ctx := context.Background()
	svc, _ := newSvc(t)
	res, err := svc.Submit(ctx, validInput())
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if res.Task.TriggerID != "" || res.Task.ScheduledSlot.Valid {
		t.Fatalf("manual provenance = %q/%v, want empty", res.Task.TriggerID, res.Task.ScheduledSlot)
	}
}
