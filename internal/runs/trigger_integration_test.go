package runs_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/executor"
	"github.com/gobobr/veriproc/internal/runs"
	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/tasks"
	"github.com/gobobr/veriproc/internal/triggers"
)

func TestTriggerScheduler_EndToEndNoInputStationTaskOutAndRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open("sqlite://" + filepath.Join(dir, "e2e.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := store.Migrate(ctx, st); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	watcherScript := writeExecutable(t, dir, "watch.sh", `#!/bin/sh
set -eu
if [ "${VERIPROC_TRIGGER_ID:-}" = "a" ]; then
  DAY="2026-12-21"
else
  DAY="2026-12-22"
fi
cat > "$VERIPROC_WORKING_ROOT/task-out.yaml" <<EOF
schema_version: veriproc.task-out/v1
downstream:
  - key: "slot-$DAY"
    station_id: SINK
    window:
      start: "${DAY}T00:00:00Z"
      end: "${DAY}T23:59:59Z"
EOF
`)
	sinkScript := writeExecutable(t, dir, "sink.sh", "#!/bin/sh\nset -eu\nexit 0\n")

	reg := stations.NewRegistry()
	watchSpec, err := stations.SpecFromDefinition(stations.Definition{
		StationID:   "WATCH",
		StationName: "Watcher",
		Execution:   stations.Execution{Mode: "local", Executable: watcherScript},
		JobOrder:    stations.JobOrderConfig{Format: "none"},
		Inputs:      []stations.InputDefinition{},
		Outputs:     stations.OutputDefinitions{},
		Downstream:  []stations.DownstreamTarget{{StationID: "SINK", Mode: "task_out"}},
		Triggers: []triggers.Trigger{
			{ID: "a", Schedule: "* * * * * *", Concurrency: "allow"},
			{ID: "b", Schedule: "* * * * * *", Concurrency: "allow"},
		},
	})
	if err != nil {
		t.Fatalf("watch definition: %v", err)
	}
	sinkSpec, err := stations.SpecFromDefinition(stations.Definition{
		StationID:   "SINK",
		StationName: "Sink",
		Execution:   stations.Execution{Mode: "local", Executable: sinkScript},
		JobOrder:    stations.JobOrderConfig{Format: "none"},
	})
	if err != nil {
		t.Fatalf("sink definition: %v", err)
	}
	if err := reg.Seed(ctx, st, watchSpec, sinkSpec); err != nil {
		t.Fatalf("seed: %v", err)
	}

	now := time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC)
	clock := func() time.Time { return now }
	taskSeq := 0
	tsvc := tasks.NewService(st, reg, clock, func() string {
		taskSeq++
		return fmt.Sprintf("%06x", taskSeq)
	})
	runSeq := 0
	rsvc := runs.NewService(runs.Config{
		Store:           st,
		Executors:       executor.NewSingleExecutorRegistry(executor.NewLocalExecutor(nil)),
		Resolver:        reg,
		WorkingRootBase: filepath.Join(dir, "work"),
		Clock:           clock,
		Logger:          zerolog.Nop(),
		IDFactory:       func() string { runSeq++; return fmt.Sprintf("run-e2e-%d", runSeq) },
	})
	disp := runs.NewDispatcher(rsvc, time.Millisecond, zerolog.Nop())

	createTask := func(ctx context.Context, req triggers.TaskRequest) (*triggers.TaskCreateResult, error) {
		res, err := tsvc.Submit(ctx, tasks.SubmitInput{
			Destination:       tasks.Destination{StationID: req.StationID},
			Window:            tasks.Window{Start: req.WindowStart, End: req.WindowEnd},
			Force:             req.Force,
			ScheduleTriggerID: req.TriggerID,
			ScheduledSlot:     req.Slot,
			ScheduleWatermark: req.Watermark,
			TriggerID:         "schedule:" + req.TriggerID,
		})
		if errors.Is(err, tasks.ErrTriggerSlotEvaluated) {
			return &triggers.TaskCreateResult{Duplicate: true}, nil
		}
		if err != nil {
			return nil, err
		}
		return &triggers.TaskCreateResult{TaskID: res.Task.TaskID}, nil
	}
	newScheduler := func() *triggers.Service {
		return triggers.New(triggers.Config{
			Store: st, Stations: reg, Clock: clock, Logger: zerolog.Nop(), CreateTask: createTask,
		})
	}
	sched := newScheduler()
	if err := sched.Tick(ctx); err != nil { // initialize watermark
		t.Fatalf("init tick: %v", err)
	}
	now = time.Date(2026, 12, 21, 16, 0, 6, 0, time.UTC)
	if err := sched.Tick(ctx); err != nil {
		t.Fatalf("due tick: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := disp.Tick(ctx); err != nil {
			t.Fatalf("dispatcher tick: %v", err)
		}
		watch, sink, sinkDone := taskCounts(ctx, t, st)
		if watch >= 2 && sink >= 2 && sinkDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	watchCount, sinkCount, sinkDone := taskCounts(ctx, t, st)
	if watchCount != 2 || sinkCount != 2 || !sinkDone {
		t.Fatalf("watch tasks=%d sink tasks=%d sinkDone=%v, want 2/2/true", watchCount, sinkCount, sinkDone)
	}
	// Both watcher tasks used force=true and an identical window/fingerprint;
	// both completing proves the duplicate-fingerprint guard was bypassed.
	page, _ := st.Tasks().List(ctx, store.ListFilter{Limit: 50})
	for _, tk := range page.Items {
		if tk.DestinationStationID == "WATCH" {
			if tk.State != "completed" {
				t.Fatalf("watch task %s state = %q, want completed", tk.TaskID, tk.State)
			}
			if !tk.Force {
				t.Fatalf("triggered task %s force = false, want true", tk.TaskID)
			}
			if tk.TriggerID == "" || !tk.ScheduledSlot.Valid {
				t.Fatalf("triggered task %s missing provenance", tk.TaskID)
			}
		}
	}

	// Restart the scheduler at the same time: existing slots must not be
	// duplicated.
	restarted := newScheduler()
	if err := restarted.Tick(ctx); err != nil {
		t.Fatalf("restart tick: %v", err)
	}
	for i := 0; i < 5; i++ {
		if _, err := disp.Tick(ctx); err != nil {
			t.Fatalf("post-restart dispatcher tick: %v", err)
		}
	}
	watchCount2, sinkCount2, _ := taskCounts(ctx, t, st)
	if watchCount2 != 2 || sinkCount2 != 2 {
		t.Fatalf("after restart watch=%d sink=%d, want 2/2", watchCount2, sinkCount2)
	}
}

func taskCounts(ctx context.Context, t *testing.T, st *store.Store) (watch, sink int, sinkDone bool) {
	t.Helper()
	page, err := st.Tasks().List(ctx, store.ListFilter{Limit: 200})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	sinkDone = true
	for _, tk := range page.Items {
		switch tk.DestinationStationID {
		case "WATCH":
			watch++
		case "SINK":
			sink++
			if tk.State != "completed" {
				sinkDone = false
			}
		}
	}
	if sink == 0 {
		sinkDone = false
	}
	return
}
