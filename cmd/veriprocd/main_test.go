package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/tasks"
	"github.com/gobobr/veriproc/internal/triggers"
)

func TestDaemonTriggerScheduler_WiringAndShutdown(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open("sqlite://" + filepath.Join(t.TempDir(), "daemon.db"))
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
		Execution:   stations.Execution{Mode: "local", Executable: "./run.sh"},
		Triggers:    []triggers.Trigger{{ID: "tick", Schedule: "* * * * * *"}},
	})
	if err != nil {
		t.Fatalf("SpecFromDefinition: %v", err)
	}
	if err := reg.Seed(ctx, st, spec); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	taskSvc := tasks.NewService(st, reg, nil, nil)
	sched := newTriggerScheduler(st, reg, taskSvc, zerolog.Nop())

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		sched.Run(runCtx)
		close(done)
	}()

	deadline := time.Now().Add(4 * time.Second)
	var taskCount int
	for time.Now().Before(deadline) {
		page, err := st.Tasks().List(ctx, store.ListFilter{Limit: 10})
		if err != nil {
			t.Fatalf("list tasks: %v", err)
		}
		taskCount = len(page.Items)
		if taskCount > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if taskCount == 0 {
		t.Fatal("scheduler loop did not create a triggered task")
	}
	task := pageFirst(t, st)
	if task.TriggerID != "tick" || !task.ScheduledSlot.Valid {
		t.Fatalf("triggered task provenance = %q/%v", task.TriggerID, task.ScheduledSlot)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("scheduler Run did not exit cleanly on context cancellation")
	}
}

func pageFirst(t *testing.T, st *store.Store) *store.TaskRecord {
	t.Helper()
	page, err := st.Tasks().List(context.Background(), store.ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(page.Items) == 0 {
		t.Fatal("no tasks")
	}
	return page.Items[0]
}
