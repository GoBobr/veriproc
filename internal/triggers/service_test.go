package triggers_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/tasks"
	"github.com/gobobr/veriproc/internal/triggers"
)

type fixture struct {
	t       *testing.T
	st      *store.Store
	reg     *stations.Registry
	taskSvc *tasks.Service
	now     time.Time
	clock   func() time.Time
	seq     int
}

func newFixture(t *testing.T, stationID string, trs ...triggers.Trigger) *fixture {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "triggers.db")
	st, err := store.Open("sqlite://" + dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := store.Migrate(ctx, st); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	reg := stations.NewRegistry()
	def := stations.Definition{
		StationID:   stationID,
		StationName: "Station " + stationID,
		Execution:   stations.Execution{Mode: "local", Executable: "./run.sh"},
		Triggers:    trs,
	}
	spec, err := stations.SpecFromDefinition(def)
	if err != nil {
		t.Fatalf("SpecFromDefinition: %v", err)
	}
	if err := reg.Seed(ctx, st, spec); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	f := &fixture{t: t, st: st, reg: reg}
	f.now = time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC)
	f.clock = func() time.Time { return f.now }
	f.taskSvc = tasks.NewService(st, reg, f.clock, func() string {
		f.seq++
		return fmt.Sprintf("%06x", f.seq)
	})
	return f
}

func (f *fixture) newScheduler() *triggers.Service {
	return triggers.New(triggers.Config{
		Store:    f.st,
		Stations: f.reg,
		Clock:    f.clock,
		Logger:   zerolog.Nop(),
		CreateTask: func(ctx context.Context, req triggers.TaskRequest) (*triggers.TaskCreateResult, error) {
			res, err := f.taskSvc.Submit(ctx, tasks.SubmitInput{
				Destination:       tasks.Destination{StationID: req.StationID},
				Window:            tasks.Window{Start: req.WindowStart, End: req.WindowEnd},
				Force:             req.Force,
				ScheduleTriggerID: req.TriggerID,
				ScheduledSlot:     req.Slot,
				ScheduleWatermark: req.Watermark,
			})
			if errors.Is(err, tasks.ErrTriggerSlotEvaluated) {
				return &triggers.TaskCreateResult{Duplicate: true}, nil
			}
			if err != nil {
				return nil, err
			}
			return &triggers.TaskCreateResult{TaskID: res.Task.TaskID}, nil
		},
	})
}

func (f *fixture) tick(svc *triggers.Service, at time.Time) {
	f.t.Helper()
	f.now = at
	if err := svc.Tick(context.Background()); err != nil {
		f.t.Fatalf("Tick: %v", err)
	}
}

func (f *fixture) tasks() []*store.TaskRecord {
	f.t.Helper()
	page, err := f.st.Tasks().List(context.Background(), store.ListFilter{Limit: 200})
	if err != nil {
		f.t.Fatalf("list tasks: %v", err)
	}
	return page.Items
}

func TestService_DueSlotCreatesOrdinaryTask(t *testing.T) {
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	// First tick initializes the watermark without backfilling.
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	if got := len(f.tasks()); got != 0 {
		t.Fatalf("tasks after initialization = %d, want 0", got)
	}
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	items := f.tasks()
	if len(items) != 1 {
		t.Fatalf("tasks = %d, want 1", len(items))
	}
	task := items[0]
	if !task.WindowStart.Equal(time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)) ||
		!task.WindowEnd.Equal(time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)) {
		t.Fatalf("window = %v..%v", task.WindowStart, task.WindowEnd)
	}
	if !task.Force {
		t.Fatal("trigger force default true not applied")
	}
}

func TestService_NoInputStationCanBeTriggered(t *testing.T) {
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	items := f.tasks()
	if len(items) != 1 {
		t.Fatalf("tasks = %d, want 1 for no-input station", len(items))
	}
	if items[0].DestinationStationID != "watch" || items[0].State != "accepted" {
		t.Fatalf("task = %+v", items[0])
	}
}

func TestService_PausedStationSuppressesTriggeredTasks(t *testing.T) {
	ctx := context.Background()
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	if err := f.st.StationControls().SetPaused(ctx, "watch", true, f.now); err != nil {
		t.Fatalf("pause: %v", err)
	}
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	if got := len(f.tasks()); got != 0 {
		t.Fatalf("tasks while paused = %d, want 0", got)
	}
	st, err := f.st.Triggers().GetState(ctx, "watch", "tick")
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	if !st.LastEvaluatedSlot.Equal(time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)) {
		t.Fatalf("paused watermark = %v, want 16:00:10", st.LastEvaluatedSlot)
	}
	if err := f.st.StationControls().SetPaused(ctx, "watch", false, f.now); err != nil {
		t.Fatalf("unpause: %v", err)
	}
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	if got := len(f.tasks()); got != 0 {
		t.Fatalf("tasks after unpause without new slot = %d, want 0", got)
	}
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 20, 0, time.UTC))
	if got := len(f.tasks()); got != 1 {
		t.Fatalf("tasks after next slot = %d, want 1", got)
	}
}

func TestService_TriggerFailureDoesNotStopOtherTriggers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open("sqlite://" + filepath.Join(t.TempDir(), "fail.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := store.Migrate(ctx, st); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	now := time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC)
	clock := func() time.Time { return now }
	reg := stations.NewRegistry()
	badSpec, _ := stations.SpecFromDefinition(stations.Definition{StationID: "bad", StationName: "Bad"})
	goodSpec, _ := stations.SpecFromDefinition(stations.Definition{
		StationID: "good", StationName: "Good",
		Triggers: []triggers.Trigger{{ID: "tick", Schedule: "*/10 * * * * *"}},
	})
	if err := reg.Seed(ctx, st, badSpec, goodSpec); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Corrupt one station's trigger snapshot to force an evaluation error.
	if _, err := st.DB().ExecContext(ctx, `UPDATE station_revisions SET declared_triggers = 'not-json' WHERE station_id = 'bad'`); err != nil {
		t.Fatalf("corrupt triggers: %v", err)
	}
	// Registry resolves from memory; patch its record via a fresh resolver
	// wrapper returning the corrupted record for "bad".
	revBad, err := st.Stations().Get(ctx, "rev-bad-"+shortHash(badSpec.ContentHash))
	if err != nil {
		t.Fatalf("get bad revision: %v", err)
	}
	revGood, err := st.Stations().Get(ctx, "rev-good-"+shortHash(goodSpec.ContentHash))
	if err != nil {
		t.Fatalf("get good revision: %v", err)
	}
	src := fakeStations{
		ids: []string{"bad", "good"},
		byID: map[string]*store.StationRevisionRecord{
			"bad": revBad, "good": revGood,
		},
	}
	created := 0
	svc := triggers.New(triggers.Config{
		Store: st, Stations: src, Clock: clock, Logger: zerolog.Nop(),
		CreateTask: func(ctx context.Context, req triggers.TaskRequest) (*triggers.TaskCreateResult, error) {
			created++
			return &triggers.TaskCreateResult{TaskID: "t"}, nil
		},
	})
	// Initialization tick then due tick; error from bad must not stop good.
	now = time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC)
	_ = svc.Tick(ctx)
	now = time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)
	err = svc.Tick(ctx)
	if err == nil {
		t.Fatal("expected error from corrupted trigger")
	}
	if created != 1 {
		t.Fatalf("created tasks = %d, want 1 from good trigger", created)
	}
}

type fakeStations struct {
	ids  []string
	byID map[string]*store.StationRevisionRecord
}

func (f fakeStations) StationIDs() []string { return f.ids }
func (f fakeStations) Resolve(_ context.Context, id string) (*store.StationRevisionRecord, error) {
	return f.byID[id], nil
}

func shortHash(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[len(s)-12:]
}

func TestService_ConcurrencySkipRecordsOverlapAndRunsAfterTerminal(t *testing.T) {
	ctx := context.Background()
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	items := f.tasks()
	if len(items) != 1 {
		t.Fatalf("tasks = %d, want 1", len(items))
	}
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 20, 0, time.UTC))
	if got := len(f.tasks()); got != 1 {
		t.Fatalf("tasks while active = %d, want 1", got)
	}
	slotRec, err := f.st.Triggers().GetSlot(ctx, "watch", "tick", time.Date(2026, 12, 21, 16, 0, 20, 0, time.UTC))
	if err != nil {
		t.Fatalf("GetSlot skipped: %v", err)
	}
	if slotRec.Outcome != store.TriggerSlotSkippedOverlap || slotRec.TaskID != "" {
		t.Fatalf("skipped slot = %+v", slotRec)
	}
	if err := f.st.Tasks().SetState(ctx, items[0].TaskID, "completed", ""); err != nil {
		t.Fatalf("complete task: %v", err)
	}
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 30, 0, time.UTC))
	if got := len(f.tasks()); got != 2 {
		t.Fatalf("tasks after terminal = %d, want 2", got)
	}
}

func TestService_ConcurrencyAllowCreatesConcurrentTasks(t *testing.T) {
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *", Concurrency: "allow"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 20, 0, time.UTC))
	if got := len(f.tasks()); got != 2 {
		t.Fatalf("tasks with allow = %d, want 2", got)
	}
}

func TestService_MissedSkipWaitsForNextSlot(t *testing.T) {
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *", Missed: "skip"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	// Simulate restart at 16:00:45 after slots 10/20/30/40 elapsed.
	f.now = time.Date(2026, 12, 21, 16, 0, 45, 0, time.UTC)
	restarted := f.newScheduler()
	if err := restarted.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if got := len(f.tasks()); got != 0 {
		t.Fatalf("missed skip tasks = %d, want 0", got)
	}
	st, _ := f.st.Triggers().GetState(context.Background(), "watch", "tick")
	if !st.LastEvaluatedSlot.Equal(time.Date(2026, 12, 21, 16, 0, 40, 0, time.UTC)) {
		t.Fatalf("watermark = %v, want 16:00:40", st.LastEvaluatedSlot)
	}
	f.tick(restarted, time.Date(2026, 12, 21, 16, 0, 50, 0, time.UTC))
	if got := len(f.tasks()); got != 1 {
		t.Fatalf("next slot tasks = %d, want 1", got)
	}
}

func TestService_MissedOnceCreatesLatestMissedSlotOnly(t *testing.T) {
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *", Missed: "once"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	f.now = time.Date(2026, 12, 21, 16, 0, 45, 0, time.UTC)
	restarted := f.newScheduler()
	if err := restarted.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	items := f.tasks()
	if len(items) != 1 {
		t.Fatalf("missed once tasks = %d, want 1", len(items))
	}
	if !items[0].ScheduledSlot.Valid || !items[0].ScheduledSlot.Time.Equal(time.Date(2026, 12, 21, 16, 0, 40, 0, time.UTC)) {
		t.Fatalf("scheduled slot = %+v, want 16:00:40", items[0].ScheduledSlot)
	}
	if !items[0].WindowEnd.Equal(time.Date(2026, 12, 21, 16, 0, 40, 0, time.UTC)) ||
		!items[0].WindowStart.Equal(time.Date(2026, 12, 21, 16, 0, 30, 0, time.UTC)) {
		t.Fatalf("missed window = %v..%v", items[0].WindowStart, items[0].WindowEnd)
	}
}

func TestService_FreshTriggerDoesNotBackfill(t *testing.T) {
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 45, 0, time.UTC))
	if got := len(f.tasks()); got != 0 {
		t.Fatalf("fresh backfill tasks = %d, want 0", got)
	}
	st, err := f.st.Triggers().GetState(context.Background(), "watch", "tick")
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	if !st.LastEvaluatedSlot.Equal(time.Date(2026, 12, 21, 16, 0, 40, 0, time.UTC)) {
		t.Fatalf("initial watermark = %v, want 16:00:40", st.LastEvaluatedSlot)
	}
}

func TestService_RestartDoesNotDuplicateSlotTask(t *testing.T) {
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	if got := len(f.tasks()); got != 1 {
		t.Fatalf("tasks = %d, want 1", got)
	}
	f.now = time.Date(2026, 12, 21, 16, 0, 11, 0, time.UTC)
	restarted := f.newScheduler()
	if err := restarted.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if got := len(f.tasks()); got != 1 {
		t.Fatalf("tasks after restart = %d, want 1", got)
	}
}

func TestService_DifferentTriggersShareSlotTimestamp(t *testing.T) {
	trA := triggers.Trigger{ID: "a", Schedule: "*/10 * * * * *"}
	trB := triggers.Trigger{ID: "b", Schedule: "*/10 * * * * *"}
	f := newFixture(t, "watch", trA, trB)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	items := f.tasks()
	if len(items) != 2 {
		t.Fatalf("tasks = %d, want 2 (one per trigger)", len(items))
	}
	seen := map[string]bool{}
	for _, it := range items {
		seen[it.TriggerID] = true
		if !it.ScheduledSlot.Valid || !it.ScheduledSlot.Time.Equal(time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)) {
			t.Fatalf("provenance = %q/%v", it.TriggerID, it.ScheduledSlot)
		}
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("trigger ids = %v, want a and b", seen)
	}
}

func TestService_DeletedTaskDoesNotRefireSlot(t *testing.T) {
	ctx := context.Background()
	tr := triggers.Trigger{ID: "tick", Schedule: "*/10 * * * * *"}
	f := newFixture(t, "watch", tr)
	svc := f.newScheduler()
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 5, 0, time.UTC))
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	items := f.tasks()
	if len(items) != 1 {
		t.Fatalf("tasks = %d, want 1", len(items))
	}
	if _, err := f.st.PurgeTasks(ctx, []string{items[0].TaskID}, true); err != nil {
		t.Fatalf("PurgeTasks: %v", err)
	}
	f.tick(svc, time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC))
	if got := len(f.tasks()); got != 0 {
		t.Fatalf("tasks after delete = %d, want 0", got)
	}
	f.now = time.Date(2026, 12, 21, 16, 0, 12, 0, time.UTC)
	restarted := f.newScheduler()
	if err := restarted.Tick(ctx); err != nil {
		t.Fatalf("Tick after restart: %v", err)
	}
	if got := len(f.tasks()); got != 0 {
		t.Fatalf("tasks after restart = %d, want 0 (slot not refired)", got)
	}
}
