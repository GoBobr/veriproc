package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/cleanup"
	"github.com/gobobr/veriproc/internal/config"
	"github.com/gobobr/veriproc/internal/retention"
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

func TestDaemonRetentionSchedulerAndCleanupWorker_WiringAndShutdown(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open("sqlite://" + filepath.Join(t.TempDir(), "ret-daemon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := store.Migrate(ctx, st); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(t.TempDir(), "working")
	cfg := &config.Config{
		InstanceID: "test",
		Storage:    config.PathsConfig{WorkingRootBase: base, LogDir: filepath.Join(t.TempDir(), "logs")},
		Retention: &config.RetentionConfig{
			Schedule:     "* * * * * *",
			WorkingRoots: &config.WorkingRootsRetention{Period: "24h"},
		},
	}
	reg := stations.NewRegistry()
	spec, err := stations.SpecFromDefinition(stations.Definition{StationID: "S", StationName: "S"})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Seed(ctx, st, spec); err != nil {
		t.Fatal(err)
	}
	created := time.Now().UTC().Add(-48 * time.Hour)
	if err := st.Tasks().Insert(ctx, &store.TaskRecord{
		TaskID: "t-old", SchemaVersion: "v1", DestinationStationID: "S",
		WindowStart: created.Add(-time.Hour), WindowEnd: created,
		ClientMetadata: json.RawMessage(`{}`), RoutingContent: json.RawMessage(`{}`),
		RoutingContentHash: "rh", SubmissionOrigin: "client", State: "completed", CreatedAt: created,
	}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "r-old")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := st.Runs().Insert(ctx, &store.RunRecord{
		RunID: "r-old", TaskID: "t-old", StationRevisionID: "rev-S-" + spec.ContentHash[len(spec.ContentHash)-12:],
		RetryIndex: 0, WorkingRoot: root, State: "complete", Canonicality: "canonical",
	}); err != nil {
		t.Fatalf("run insert: %v", err)
	}

	audit := retention.NewAuditLogger(cfg.Storage.LogDir)
	svc := retention.New(retention.Config{Store: st, Config: cfg, Stations: reg, Audit: audit, Logger: zerolog.Nop()})
	adapter := retention.NewStoreCleanupAdapter(st, cfg, audit, zerolog.Nop())
	worker := cleanup.New(cleanup.Config{
		WorkSource: adapter, ResultSink: adapter,
		AllowedRoots: retention.CleanupAllowedRoots(cfg), Interval: 20 * time.Millisecond,
		Logger: zerolog.Nop(),
	})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{}, 2)
	go func() { _ = worker.Run(runCtx); done <- struct{}{} }()
	go func() { svc.Run(runCtx); done <- struct{}{} }()

	deadline := time.Now().Add(4 * time.Second)
	for {
		_, terr := st.Tasks().Get(ctx, "t-old")
		_, serr := os.Stat(root)
		if terr == store.ErrNotFound && os.IsNotExist(serr) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retention sweep/worker did not remove task/root: taskErr=%v rootErr=%v", terr, serr)
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("retention goroutine did not exit cleanly")
		}
	}
	// No synthetic task/run rows were created by retention.
	var tasks, runs int
	_ = st.DB().QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&tasks)
	_ = st.DB().QueryRow(`SELECT COUNT(*) FROM runs`).Scan(&runs)
	if tasks != 0 || runs != 0 {
		t.Fatalf("synthetic rows after retention: tasks=%d runs=%d", tasks, runs)
	}
}
