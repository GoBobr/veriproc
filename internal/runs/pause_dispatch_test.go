package runs_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/tasks"
)

func TestDispatcher_PausedStationSkipsDispatchUntilUnpaused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	if err := f.st.StationControls().SetPaused(ctx, "SCENE-L2", true, time.Date(2025, 7, 3, 11, 50, 0, 0, time.UTC)); err != nil {
		t.Fatalf("pause station: %v", err)
	}
	taskID := submitTask(t, f)
	if _, err := f.dispatch.Tick(ctx); err != nil {
		t.Fatalf("tick while paused: %v", err)
	}
	taskRec, err := f.st.Tasks().Get(ctx, taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if taskRec.State != "accepted" {
		t.Fatalf("task state while paused = %s, want accepted", taskRec.State)
	}
	if taskRec.LatestRetryIndex.Valid {
		t.Fatalf("task acquired retry index %d while paused, want no run", taskRec.LatestRetryIndex.Int64)
	}
	if taskRec.FailureSummary != "" {
		t.Fatalf("task failure summary while paused = %q, want empty", taskRec.FailureSummary)
	}
	entries, err := os.ReadDir(f.workingRootBase)
	if err != nil {
		t.Fatalf("read working-root base: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("working roots created while paused: %v", entries)
	}

	if err := f.st.StationControls().SetPaused(ctx, "SCENE-L2", false, time.Date(2025, 7, 3, 11, 51, 0, 0, time.UTC)); err != nil {
		t.Fatalf("unpause station: %v", err)
	}
	if _, err := f.dispatch.Tick(ctx); err != nil {
		t.Fatalf("tick after unpause: %v", err)
	}
	taskRec, err = f.st.Tasks().Get(ctx, taskID)
	if err != nil {
		t.Fatalf("get task after unpause: %v", err)
	}
	if !taskRec.LatestRetryIndex.Valid {
		t.Fatalf("task has no run after unpause")
	}
	runRec, err := f.st.Runs().Get(ctx, taskRec.LatestRunID)
	if err != nil {
		t.Fatalf("get run after unpause: %v", err)
	}
	if runRec.State == "ready" {
		t.Fatalf("run stayed ready after unpause")
	}
}

func TestDispatcher_PausedStationDoesNotFailMissingInputs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pauseAt := time.Date(2025, 7, 3, 11, 50, 0, 0, time.UTC)

	if err := f.st.StationControls().SetPaused(ctx, "SCENE-L2", true, pauseAt); err != nil {
		t.Fatalf("pause station: %v", err)
	}
	if err := os.Remove(filepath.Join(f.archiveDir, "20250703_PRIMARY_INPUT_v1.dat")); err != nil {
		t.Fatalf("remove mandatory input: %v", err)
	}
	taskID := submitTask(t, f)

	for i := 0; i < 3; i++ {
		if _, err := f.dispatch.Tick(ctx); err != nil {
			t.Fatalf("paused tick %d: %v", i+1, err)
		}
	}
	taskRec, err := f.st.Tasks().Get(ctx, taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if taskRec.State != "accepted" {
		t.Fatalf("task state = %s, want accepted while paused", taskRec.State)
	}
	if taskRec.LatestRetryIndex.Valid {
		t.Fatalf("task acquired run while paused: retry index %d", taskRec.LatestRetryIndex.Int64)
	}
	if taskRec.FailureSummary != "" {
		t.Fatalf("task failure summary = %q, want empty", taskRec.FailureSummary)
	}
}

func TestDispatcher_PausedDownstreamTaskHeldUntilUnpause(t *testing.T) {
	f := newFixtureWithSpecs(t,
		stations.Spec{
			StationID:     "UPSTREAM",
			StationName:   "UPSTREAM",
			ContentHash:   "sha256:pause-upstream",
			SchemaVersion: "veriproc.station/v1",
			Downstream:    []stations.DownstreamTarget{{StationID: "HELD-DOWNSTREAM"}},
		},
		stations.Spec{
			StationID:     "HELD-DOWNSTREAM",
			StationName:   "HELD_DOWNSTREAM",
			ContentHash:   "sha256:pause-downstream",
			SchemaVersion: "veriproc.station/v1",
		},
	)
	ctx := context.Background()
	pauseAt := time.Date(2025, 7, 3, 11, 50, 0, 0, time.UTC)
	if err := f.st.StationControls().SetPaused(ctx, "HELD-DOWNSTREAM", true, pauseAt); err != nil {
		t.Fatalf("pause downstream: %v", err)
	}

	res, err := f.tasks.Submit(ctx, tasks.SubmitInput{
		Destination: tasks.Destination{StationID: "UPSTREAM"},
		Window: tasks.Window{
			Start: time.Date(2025, 7, 3, 11, 15, 0, 0, time.UTC),
			End:   time.Date(2025, 7, 3, 11, 30, 0, 0, time.UTC),
		},
	})
	if err != nil {
		t.Fatalf("submit upstream: %v", err)
	}
	waitForTaskState(t, ctx, f.st, f.dispatch, res.Task.TaskID, "completed")
	for i := 0; i < 3; i++ {
		if _, err := f.dispatch.Tick(ctx); err != nil {
			t.Fatalf("tick with held downstream %d: %v", i+1, err)
		}
	}

	page, err := f.st.Tasks().List(ctx, store.ListFilter{ParentTaskID: res.Task.TaskID, Limit: 10})
	if err != nil {
		t.Fatalf("list downstream tasks: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("downstream task count = %d, want 1", len(page.Items))
	}
	child := page.Items[0]
	if child.DestinationStationID != "HELD-DOWNSTREAM" || child.State != "accepted" {
		t.Fatalf("downstream task = station %s state %s, want paused destination accepted", child.DestinationStationID, child.State)
	}
	if child.LatestRetryIndex.Valid {
		t.Fatalf("downstream task acquired run while paused: retry index %d", child.LatestRetryIndex.Int64)
	}
	links, err := f.st.Provenance().ListByTarget(ctx, "task", child.TaskID)
	if err != nil {
		t.Fatalf("list downstream provenance: %v", err)
	}
	if len(links) != 1 || links[0].SourceType != "run" || links[0].RelationshipType != "produced_downstream" {
		t.Fatalf("downstream provenance = %#v, want one produced_downstream run link", links)
	}

	if err := f.st.StationControls().SetPaused(ctx, "HELD-DOWNSTREAM", false, time.Date(2025, 7, 3, 11, 51, 0, 0, time.UTC)); err != nil {
		t.Fatalf("unpause downstream: %v", err)
	}
	if _, err := f.dispatch.Tick(ctx); err != nil {
		t.Fatalf("tick after unpause: %v", err)
	}
	child, err = f.st.Tasks().Get(ctx, child.TaskID)
	if err != nil {
		t.Fatalf("get downstream task after unpause: %v", err)
	}
	if !child.LatestRetryIndex.Valid {
		t.Fatalf("downstream task has no run after unpause")
	}
}

func TestDispatcher_PauseDoesNotStopActiveRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	taskID := submitTask(t, f)

	runRec, err := f.runs.PrepareRun(ctx, taskID)
	if err != nil {
		t.Fatalf("prepare run: %v", err)
	}
	runRec, err = f.runs.Dispatch(ctx, runRec.RunID)
	if err != nil {
		t.Fatalf("dispatch run: %v", err)
	}
	if runRec.State != "dispatched" {
		t.Fatalf("run state before pause = %s, want dispatched", runRec.State)
	}
	if err := f.st.StationControls().SetPaused(ctx, "SCENE-L2", true, time.Date(2025, 7, 3, 11, 51, 0, 0, time.UTC)); err != nil {
		t.Fatalf("pause station: %v", err)
	}

	for i := 0; i < 6; i++ {
		if _, err := f.dispatch.Tick(ctx); err != nil {
			t.Fatalf("tick after pause %d: %v", i+1, err)
		}
	}
	runRec, err = f.st.Runs().Get(ctx, runRec.RunID)
	if err != nil {
		t.Fatalf("get active run after pause: %v", err)
	}
	if runRec.State != "complete" {
		t.Fatalf("active run state after pause = %s, want complete", runRec.State)
	}
	taskRec, err := f.st.Tasks().Get(ctx, taskID)
	if err != nil {
		t.Fatalf("get active task after pause: %v", err)
	}
	if taskRec.State != "completed" {
		t.Fatalf("active task state after pause = %s, want completed", taskRec.State)
	}
}

func TestDispatcher_PausedWorkDoesNotStarveEligibleStation(t *testing.T) {
	f := newFixtureWithSpecs(t,
		stations.Spec{StationID: "PAUSED-A", StationName: "PAUSED_A", ContentHash: "sha256:fairness-a", SchemaVersion: "veriproc.station/v1"},
		stations.Spec{StationID: "PAUSED-B", StationName: "PAUSED_B", ContentHash: "sha256:fairness-b", SchemaVersion: "veriproc.station/v1"},
		stations.Spec{StationID: "ELIGIBLE", StationName: "ELIGIBLE", ContentHash: "sha256:fairness-eligible", SchemaVersion: "veriproc.station/v1"},
	)
	ctx := context.Background()
	pauseAt := time.Date(2025, 7, 3, 11, 50, 0, 0, time.UTC)
	for _, stationID := range []string{"PAUSED-A", "PAUSED-B"} {
		if err := f.st.StationControls().SetPaused(ctx, stationID, true, pauseAt); err != nil {
			t.Fatalf("pause %s: %v", stationID, err)
		}
	}
	window := tasks.Window{
		Start: time.Date(2025, 7, 3, 11, 15, 0, 0, time.UTC),
		End:   time.Date(2025, 7, 3, 11, 30, 0, 0, time.UTC),
	}

	// Submit the eligible task first so it sorts after the full paused batch
	// under the fixture's fixed-clock, task-id-descending ordering.
	eligible, err := f.tasks.Submit(ctx, tasks.SubmitInput{Destination: tasks.Destination{StationID: "ELIGIBLE"}, Window: window})
	if err != nil {
		t.Fatalf("submit eligible task: %v", err)
	}
	for i := 0; i < 105; i++ {
		stationID := "PAUSED-A"
		if i%2 == 1 {
			stationID = "PAUSED-B"
		}
		if _, err := f.tasks.Submit(ctx, tasks.SubmitInput{Destination: tasks.Destination{StationID: stationID}, Window: window}); err != nil {
			t.Fatalf("submit paused task %d: %v", i, err)
		}
	}

	busy, err := f.dispatch.Tick(ctx)
	if err != nil {
		t.Fatalf("fairness tick: %v", err)
	}
	if !busy {
		t.Fatalf("tick with admissible work reported idle")
	}
	eligibleTask, err := f.st.Tasks().Get(ctx, eligible.Task.TaskID)
	if err != nil {
		t.Fatalf("get eligible task: %v", err)
	}
	if !eligibleTask.LatestRetryIndex.Valid {
		t.Fatalf("eligible task was not admitted behind paused backlog")
	}
}

func TestDispatcher_PausedOnlyWorkIsIdle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pauseAt := time.Date(2025, 7, 3, 11, 50, 0, 0, time.UTC)
	if err := f.st.StationControls().SetPaused(ctx, "SCENE-L2", true, pauseAt); err != nil {
		t.Fatalf("pause station: %v", err)
	}
	submitTask(t, f)

	busy, err := f.dispatch.Tick(ctx)
	if err != nil {
		t.Fatalf("paused-only tick: %v", err)
	}
	if busy {
		t.Fatalf("tick with only paused work reported busy")
	}
	if err := f.st.StationControls().SetPaused(ctx, "SCENE-L2", false, time.Date(2025, 7, 3, 11, 51, 0, 0, time.UTC)); err != nil {
		t.Fatalf("unpause station: %v", err)
	}
	busy, err = f.dispatch.Tick(ctx)
	if err != nil {
		t.Fatalf("unpaused tick: %v", err)
	}
	if !busy {
		t.Fatalf("tick after unpause reported idle")
	}
}
