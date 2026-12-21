package runs_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

type triggerRunFixture struct {
	t        *testing.T
	st       *store.Store
	reg      *stations.Registry
	taskSvc  *tasks.Service
	runSvc   *runs.Service
	now      time.Time
	seqRun   int
	seqTask  int
	execBase string
}

func newTriggerRunFixture(t *testing.T, script string, stationArgs []string, triggerDefs []triggers.Trigger, execEnv map[string]string) *triggerRunFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open("sqlite://" + filepath.Join(dir, "runs.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := store.Migrate(ctx, st); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	reg := stations.NewRegistry()
	spec, err := stations.SpecFromDefinition(stations.Definition{
		StationID:   "WATCH",
		StationName: "Watcher",
		Execution:   stations.Execution{Mode: "local", Executable: script, Args: stationArgs},
		Triggers:    triggerDefs,
	})
	if err != nil {
		t.Fatalf("SpecFromDefinition: %v", err)
	}
	if err := reg.Seed(ctx, st, spec); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	f := &triggerRunFixture{t: t, st: st, reg: reg, now: time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)}
	clock := func() time.Time { return f.now }
	f.taskSvc = tasks.NewService(st, reg, clock, func() string {
		f.seqTask++
		return fmt.Sprintf("%06x", f.seqTask)
	})
	f.runSvc = runs.NewService(runs.Config{
		Store:           st,
		Executors:       executor.NewSingleExecutorRegistry(executor.NewLocalExecutor(nil)),
		Resolver:        reg,
		WorkingRootBase: filepath.Join(dir, "work"),
		Clock:           clock,
		InstanceRoot:    dir,
		ExecutionEnv:    execEnv,
		Logger:          zerolog.Nop(),
		IDFactory: func() string {
			f.seqRun++
			return fmt.Sprintf("run-trigger-%d", f.seqRun)
		},
	})
	f.execBase = dir
	return f
}

func (f *triggerRunFixture) submitScheduled(triggerID string, slot time.Time, windowStart, windowEnd time.Time) *store.TaskRecord {
	f.t.Helper()
	res, err := f.taskSvc.Submit(context.Background(), tasks.SubmitInput{
		Destination:       tasks.Destination{StationID: "WATCH"},
		Window:            tasks.Window{Start: windowStart, End: windowEnd},
		Force:             true,
		ScheduleTriggerID: triggerID,
		ScheduledSlot:     slot,
		ScheduleWatermark: slot,
	})
	if err != nil {
		f.t.Fatalf("submit scheduled: %v", err)
	}
	return res.Task
}

func (f *triggerRunFixture) submitManual(windowStart, windowEnd time.Time) *store.TaskRecord {
	f.t.Helper()
	res, err := f.taskSvc.Submit(context.Background(), tasks.SubmitInput{
		Destination: tasks.Destination{StationID: "WATCH"},
		Window:      tasks.Window{Start: windowStart, End: windowEnd},
	})
	if err != nil {
		f.t.Fatalf("submit manual: %v", err)
	}
	return res.Task
}

func waitForFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			return string(b)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", path)
	return ""
}

const observeScript = `#!/bin/sh
set -eu
{
  printf 'args:'
  for a in "$@"; do printf ' [%s]' "$a"; done
  printf '\n'
  printf 'SCAN_MODE=%s\n' "${SCAN_MODE:-}"
  printf 'OTHER=%s\n' "${OTHER:-}"
  printf 'TRIGGER_ID=%s\n' "${VERIPROC_TRIGGER_ID:-}"
  printf 'TRIGGER_SLOT=%s\n' "${VERIPROC_TRIGGER_SLOT:-}"
} > "$VERIPROC_RUN_DIR/observed.txt"
`

func TestRuns_TriggerArgsEnvAndRuntimeProvenance(t *testing.T) {
	ctx := context.Background()
	script := writeExecutable(t, t.TempDir(), "observe.sh", observeScript)
	tr := triggers.Trigger{
		ID: "tick", Schedule: "*/10 * * * * *",
		Args: []string{"--soft", "semi;colon $HOME"},
		Env:  map[string]string{"SCAN_MODE": "scheduled"},
	}
	f := newTriggerRunFixture(t, script, []string{"--station"}, []triggers.Trigger{tr}, map[string]string{"SCAN_MODE": "strict", "OTHER": "keep"})
	winStart := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)
	task := f.submitScheduled("tick", winEnd, winStart, winEnd)
	run, err := f.runSvc.PrepareRun(ctx, task.TaskID)
	if err != nil {
		t.Fatalf("PrepareRun: %v", err)
	}
	if _, err := f.runSvc.Dispatch(ctx, run.RunID); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	out := waitForFile(t, filepath.Join(run.WorkingRoot, "output", "observed.txt"))
	if !strings.Contains(out, "args: [--station] [--soft] [semi;colon $HOME]") {
		t.Fatalf("args line missing/incorrect in:\n%s", out)
	}
	if !strings.Contains(out, "SCAN_MODE=scheduled") {
		t.Fatalf("trigger env did not override execution env:\n%s", out)
	}
	if !strings.Contains(out, "OTHER=keep") {
		t.Fatalf("execution env lost:\n%s", out)
	}
	if !strings.Contains(out, "TRIGGER_ID=tick") {
		t.Fatalf("VERIPROC_TRIGGER_ID missing:\n%s", out)
	}
	if !strings.Contains(out, "TRIGGER_SLOT=2026-12-21T16:00:10Z") {
		t.Fatalf("VERIPROC_TRIGGER_SLOT missing:\n%s", out)
	}
}

func TestRuns_ManualRunLacksTriggerProvenance(t *testing.T) {
	ctx := context.Background()
	script := writeExecutable(t, t.TempDir(), "observe.sh", observeScript)
	f := newTriggerRunFixture(t, script, nil, nil, nil)
	winStart := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)
	task := f.submitManual(winStart, winEnd)
	run, err := f.runSvc.PrepareRun(ctx, task.TaskID)
	if err != nil {
		t.Fatalf("PrepareRun: %v", err)
	}
	if _, err := f.runSvc.Dispatch(ctx, run.RunID); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	out := waitForFile(t, filepath.Join(run.WorkingRoot, "output", "observed.txt"))
	if !strings.Contains(out, "TRIGGER_ID=\n") || !strings.Contains(out, "TRIGGER_SLOT=\n") {
		t.Fatalf("manual run should not receive trigger provenance:\n%s", out)
	}
}

func TestRuns_TriggerEnvParticipatesInFingerprint(t *testing.T) {
	ctx := context.Background()
	script := writeExecutable(t, t.TempDir(), "observe.sh", observeScript)
	trs := []triggers.Trigger{
		{ID: "a", Schedule: "*/10 * * * * *", Env: map[string]string{"SCAN_MODE": "a"}},
		{ID: "b", Schedule: "*/10 * * * * *", Env: map[string]string{"SCAN_MODE": "b"}},
	}
	f := newTriggerRunFixture(t, script, nil, trs, nil)
	winStart := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)
	taskA := f.submitScheduled("a", winEnd, winStart, winEnd)
	taskB := f.submitScheduled("b", winEnd, winStart, winEnd)
	runA, err := f.runSvc.PrepareRun(ctx, taskA.TaskID)
	if err != nil {
		t.Fatalf("PrepareRun A: %v", err)
	}
	runB, err := f.runSvc.PrepareRun(ctx, taskB.TaskID)
	if err != nil {
		t.Fatalf("PrepareRun B: %v", err)
	}
	if runA.ProcessingFingerprint == "" || runB.ProcessingFingerprint == "" {
		t.Fatal("fingerprints not set")
	}
	if runA.ProcessingFingerprint == runB.ProcessingFingerprint {
		t.Fatal("trigger env difference did not change processing fingerprint")
	}
}
