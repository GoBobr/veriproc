package stations_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
)

// newSummaryTestStore opens a migrated store seeded with one registered
// station and returns a Service with a fixed clock.
func newSummaryTestStore(t *testing.T, now time.Time) (*store.Store, *stations.Service) {
	t.Helper()
	dbPath := t.TempDir() + "/summary.db"
	st, err := store.Open("sqlite://" + dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := store.Migrate(context.Background(), st); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	reg := stations.NewRegistry()
	if err := reg.Seed(context.Background(), st,
		stations.Spec{StationID: "SCE-1", StationName: "Scene One",
			ContentHash: "sha256:sce1", SchemaVersion: "veriproc.station/v1"},
	); err != nil {
		t.Fatalf("seed: %v", err)
	}
	svc := stations.NewService(st, func() time.Time { return now })
	svc.SetConfigSource(reg, reg, nil, nil)
	return st, svc
}

// insertCompletedRun seeds a task and a complete run whose terminal_at is
// the given time, returning the task ID.
func insertCompletedRun(t *testing.T, st *store.Store, taskID string, terminal time.Time) string {
	t.Helper()
	ctx := context.Background()
	if err := st.Tasks().Insert(ctx, &store.TaskRecord{
		TaskID: taskID, SchemaVersion: "veriproc.task/v1",
		DestinationStationID: "SCE-1",
		WindowStart:          terminal.Add(-time.Hour), WindowEnd: terminal,
		State:            "complete",
		LatestRetryIndex: sql.NullInt64{Int64: 0, Valid: true},
		CreatedAt:        terminal.Add(-3 * time.Hour),
	}); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	if err := st.Runs().Insert(ctx, &store.RunRecord{
		RunID: "run-" + taskID, TaskID: taskID, RetryIndex: 0,
		StationRevisionID: revisionID("SCE-1", "sha256:sce1"),
		WorkingRoot:       "/tmp/wr-" + taskID, State: "complete",
		CreatedAt:  terminal.Add(-2 * time.Hour),
		TerminalAt: sql.NullTime{Time: terminal, Valid: true},
	}); err != nil {
		t.Fatalf("insert run: %v", err)
	}
	return taskID
}

// revisionID returns the deterministic revision id the registry derives
// from a spec's content hash (rev-<station>-<last 12 chars of hash>).
func revisionID(stationID, contentHash string) string {
	shortHash := contentHash
	if len(shortHash) > 12 {
		shortHash = shortHash[len(shortHash)-12:]
	}
	return "rev-" + stationID + "-" + shortHash
}

// TestService_SummaryCompletedNeverAgedOut — the upstream summary must
// include completed runs in the slot list regardless of how old their
// terminal_at is; age-based visibility pruning is owned by the console
// gateway (Spec: console / Station Summary Contract — "Visibility timeout
// alignment").
func TestService_SummaryCompletedNeverAgedOut(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	oldTerminal := now.Add(-48 * time.Hour)
	since := now.Add(-7 * 24 * time.Hour)
	st, svc := newSummaryTestStore(t, now)
	insertCompletedRun(t, st, "oldtask", oldTerminal)

	items, err := svc.Summary(context.Background(), since, 12)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("summary items = %d, want 1", len(items))
	}
	station := items[0]
	if station.StationID != "SCE-1" {
		t.Fatalf("station_id = %s, want SCE-1", station.StationID)
	}
	if station.Counts.Success != 1 {
		t.Fatalf("counts.success = %d, want 1 (terminal within since)", station.Counts.Success)
	}
	found := false
	for _, slot := range station.Slots {
		if slot.Kind == "completed" && slot.TaskID == "oldtask" {
			found = true
		}
	}
	if !found {
		t.Fatalf("completed slot for oldtask (terminal 48h ago) missing from summary slots: %+v", station.Slots)
	}
}

// TestService_SummaryCompletedOutsideWindowNotCounted — a completed run
// whose terminal_at precedes the since window is still listed as a slot
// but excluded from the interval success counter.
func TestService_SummaryCompletedOutsideWindowNotCounted(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	oldTerminal := now.Add(-48 * time.Hour)
	since := now.Add(-24 * time.Hour)
	st, svc := newSummaryTestStore(t, now)
	insertCompletedRun(t, st, "oldtask", oldTerminal)

	items, err := svc.Summary(context.Background(), since, 12)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	station := items[0]
	if station.Counts.Success != 0 {
		t.Fatalf("counts.success = %d, want 0 (terminal before since)", station.Counts.Success)
	}
	found := false
	for _, slot := range station.Slots {
		if slot.Kind == "completed" && slot.TaskID == "oldtask" {
			found = true
		}
	}
	if !found {
		t.Fatalf("completed slot for oldtask missing from summary slots: %+v", station.Slots)
	}
}

// A publication failure is a terminal failed run, not active station work.
func TestService_SummaryPublicationFailureIsNotRunning(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	st, svc := newSummaryTestStore(t, now)
	ctx := context.Background()
	if err := st.Tasks().Insert(ctx, &store.TaskRecord{
		TaskID: "pub-fail", SchemaVersion: "veriproc.task/v1",
		DestinationStationID: "SCE-1",
		WindowStart:          now.Add(-time.Hour), WindowEnd: now,
		State:            "failed",
		FailureSummary:   "publication failed at verify",
		LatestRetryIndex: sql.NullInt64{Int64: 0, Valid: true},
		CreatedAt:        now.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	run := &store.RunRecord{
		RunID: "run-pub-fail", TaskID: "pub-fail", RetryIndex: 0,
		StationRevisionID: revisionID("SCE-1", "sha256:sce1"),
		WorkingRoot:       "/tmp/wr-pub-fail",
		State:             "failed",
		FailureReason:     "publication failed at verify",
		CreatedAt:         now.Add(-time.Hour),
		TerminalAt:        sql.NullTime{Time: now, Valid: true},
	}
	if err := st.Runs().Insert(ctx, run); err != nil {
		t.Fatalf("insert run: %v", err)
	}
	if err := st.Runs().SetFinalizationStage(ctx, run.RunID, "publication"); err != nil {
		t.Fatal(err)
	}
	if err := st.Runs().SetFailureStage(ctx, run.RunID, "publication"); err != nil {
		t.Fatal(err)
	}

	items, err := svc.Summary(ctx, now.Add(-24*time.Hour), 12)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	station := items[0]
	if station.RunningCount != 0 || station.Counts.Failure != 1 {
		t.Fatalf("running=%d failure=%d, want 0/1", station.RunningCount, station.Counts.Failure)
	}
	var found bool
	for _, slot := range station.Slots {
		if slot.TaskID == "pub-fail" {
			found = true
			if slot.Kind != "failed" || slot.State != "failed" {
				t.Fatalf("slot = %+v, want terminal failed", slot)
			}
		}
	}
	if !found {
		t.Fatalf("failed publication task missing from slots: %+v", station.Slots)
	}
}

func insertAcceptedNoRunTask(t *testing.T, st *store.Store, taskID string, windowEnd time.Time) {
	t.Helper()
	if err := st.Tasks().Insert(context.Background(), &store.TaskRecord{
		TaskID:               taskID,
		SchemaVersion:        "veriproc.task/v1",
		DestinationStationID: "SCE-1",
		WindowStart:          windowEnd.Add(-time.Hour),
		WindowEnd:            windowEnd,
		State:                "accepted",
	}); err != nil {
		t.Fatalf("insert accepted task: %v", err)
	}
}

// An accepted task which has never created a run must be visible as a
// task-only queued occupant, not only in the scalar queue count.
func TestService_SummaryAcceptedNoRunIsTaskOnlyQueuedSlot(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	st, svc := newSummaryTestStore(t, now)
	insertAcceptedNoRunTask(t, st, "held-task", now)

	items, err := svc.Summary(context.Background(), now.Add(-time.Hour), 12)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	station := items[0]
	if station.QueuedCount != 1 {
		t.Fatalf("queued_count = %d, want 1", station.QueuedCount)
	}
	if len(station.Slots) != 1 {
		t.Fatalf("slots = %+v, want exactly one task-only slot", station.Slots)
	}
	slot := station.Slots[0]
	if slot.Kind != "queued" || slot.State != "accepted" || slot.TaskID != "held-task" {
		t.Fatalf("slot = %+v, want queued accepted held-task", slot)
	}
	if slot.RunID != "" || slot.RetryIndex != nil || slot.TerminalAt != nil {
		t.Fatalf("task-only slot leaked run identity: %+v", slot)
	}
	task, err := st.Tasks().Get(context.Background(), "held-task")
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if slot.TaskCreatedAt == nil || !slot.TaskCreatedAt.Equal(task.CreatedAt) {
		t.Fatalf("task_created_at = %v, want owning task timestamp %s", slot.TaskCreatedAt, task.CreatedAt)
	}
}

// TestService_SummaryRunSlotsShareTaskCreationTime verifies that the
// summary projects the owning task's timestamp for every retry rather than
// exposing each run's different creation/terminal times.
func TestService_SummaryRunSlotsShareTaskCreationTime(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	st, svc := newSummaryTestStore(t, now)
	taskID := insertCompletedRun(t, st, "retry-task", now.Add(-time.Hour))
	task, err := st.Tasks().Get(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if err := st.Runs().Insert(context.Background(), &store.RunRecord{
		RunID: "run-" + taskID + "-r1", TaskID: taskID, RetryIndex: 1,
		StationRevisionID: revisionID("SCE-1", "sha256:sce1"),
		WorkingRoot:       "/tmp/wr-" + taskID + "-r1",
		State:             "failed",
		CreatedAt:         task.CreatedAt.Add(2 * time.Hour),
		TerminalAt:        sql.NullTime{Time: now.Add(-5 * time.Minute), Valid: true},
	}); err != nil {
		t.Fatalf("insert retry: %v", err)
	}

	items, err := svc.Summary(context.Background(), now.Add(-7*24*time.Hour), 12)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	var slots []stations.Slot
	for _, slot := range items[0].Slots {
		if slot.TaskID == taskID {
			slots = append(slots, slot)
		}
	}
	if len(slots) != 2 {
		t.Fatalf("run slots for %s = %d, want 2: %+v", taskID, len(slots), items[0].Slots)
	}
	for _, slot := range slots {
		if slot.TaskCreatedAt == nil || !slot.TaskCreatedAt.Equal(task.CreatedAt) {
			t.Errorf("retry %d task_created_at = %v, want task creation %s", *slot.RetryIndex, slot.TaskCreatedAt, task.CreatedAt)
		}
		if slot.TaskCreatedAt != nil && slot.TerminalAt != nil && slot.TaskCreatedAt.Equal(*slot.TerminalAt) {
			t.Errorf("run %s used terminal time as task creation time: %v", slot.RunID, slot.TaskCreatedAt)
		}
	}
}

// TestService_SummarySlotRetryIndexWirePresence verifies that run identity is
// based on JSON field presence, not Go's zero value: a real r0 must carry
// retry_index=0 while a task-only occupant omits it.
func TestService_SummarySlotRetryIndexWirePresence(t *testing.T) {
	zero := 0
	runJSON, err := json.Marshal(stations.Slot{
		Kind: "queued", RunID: "run-r0", TaskID: "task-r0",
		RetryIndex: &zero, State: "ready",
	})
	if err != nil {
		t.Fatalf("marshal run slot: %v", err)
	}
	var runWire map[string]any
	if err := json.Unmarshal(runJSON, &runWire); err != nil {
		t.Fatalf("decode run slot: %v", err)
	}
	if got, present := runWire["retry_index"]; !present || got != float64(0) {
		t.Fatalf("run-backed r0 retry_index = %#v (present=%v), want 0", got, present)
	}

	taskJSON, err := json.Marshal(stations.Slot{
		Kind: "queued", TaskID: "held", State: "accepted",
	})
	if err != nil {
		t.Fatalf("marshal task-only slot: %v", err)
	}
	var taskWire map[string]any
	if err := json.Unmarshal(taskJSON, &taskWire); err != nil {
		t.Fatalf("decode task-only slot: %v", err)
	}
	if _, present := taskWire["retry_index"]; present {
		t.Fatalf("task-only slot must omit retry_index: %s", taskJSON)
	}
	if _, present := taskWire["run_id"]; present {
		t.Fatalf("task-only slot must omit run_id: %s", taskJSON)
	}
}

// Current held work must survive upstream slot-cap truncation even when
// several completed runs sort before it lexicographically.
func TestService_SummaryHeldTaskPrecedesCompletedUnderCap(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	since := now.Add(-7 * 24 * time.Hour)
	st, svc := newSummaryTestStore(t, now)
	insertCompletedRun(t, st, "a-complete", now.Add(-time.Hour))
	insertCompletedRun(t, st, "b-complete", now.Add(-2*time.Hour))
	insertCompletedRun(t, st, "c-complete", now.Add(-3*time.Hour))
	insertAcceptedNoRunTask(t, st, "z-held", now)

	items, err := svc.Summary(context.Background(), since, 2)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	station := items[0]
	if station.QueuedCount != 1 {
		t.Fatalf("queued_count = %d, want 1", station.QueuedCount)
	}
	if len(station.Slots) != 2 {
		t.Fatalf("slots = %+v, want 2 at cap", station.Slots)
	}
	if station.Slots[0].TaskID != "z-held" || station.Slots[0].Kind != "queued" {
		t.Fatalf("first slot = %+v, want held task before completed history", station.Slots[0])
	}
	if station.Slots[1].Kind != "completed" {
		t.Fatalf("second slot = %+v, want completed history after held work", station.Slots[1])
	}
}
