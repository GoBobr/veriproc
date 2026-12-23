package retention_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/cleanup"
	"github.com/gobobr/veriproc/internal/config"
	"github.com/gobobr/veriproc/internal/retention"
	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
)

type fakeStations struct {
	overrides map[string]stations.StationRetention
	ids       []string
}

func (f *fakeStations) RetentionOverrides() map[string]stations.StationRetention {
	return f.overrides
}
func (f *fakeStations) StationIDs() []string { return f.ids }

type testEnv struct {
	t      *testing.T
	st     *store.Store
	cfg    *config.Config
	now    time.Time
	base   string
	logDir string
	svc    *retention.Service
}

func newEnv(t *testing.T, cfg *config.Config, stationsSrc *fakeStations, now time.Time) *testEnv {
	return newEnvWithScannerAndLogger(t, cfg, stationsSrc, now, nil, zerolog.Nop())
}

func newEnvWithScanner(t *testing.T, cfg *config.Config, stationsSrc *fakeStations, now time.Time, scanner retention.Scanner) *testEnv {
	return newEnvWithScannerAndLogger(t, cfg, stationsSrc, now, scanner, zerolog.Nop())
}

func newEnvWithScannerAndLogger(t *testing.T, cfg *config.Config, stationsSrc *fakeStations, now time.Time, scanner retention.Scanner, logger zerolog.Logger) *testEnv {
	t.Helper()
	st, err := store.Open("sqlite://" + filepath.Join(t.TempDir(), "ret.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := retention.New(retention.Config{
		Store:    st,
		Config:   cfg,
		Stations: stationsSrc,
		Scanner:  scanner,
		Logger:   logger,
		Clock:    func() time.Time { return now },
	})
	return &testEnv{t: t, st: st, cfg: cfg, now: now, base: cfg.Storage.WorkingRootBase, logDir: cfg.Storage.LogDir, svc: svc}
}

func boolPtr(v bool) *bool { return &v }

func (e *testEnv) seedTask(stationID, taskID, state string, created time.Time, runID, root, runState, parentID string) {
	e.t.Helper()
	ctx := context.Background()
	revID := "rev-" + stationID
	var existing string
	err := e.st.DB().QueryRow(`SELECT revision_id FROM station_revisions WHERE revision_id = ?`, revID).Scan(&existing)
	if errors.Is(err, store.ErrNotFound) || existing == "" {
		if ierr := e.st.Stations().Insert(ctx, &store.StationRevisionRecord{
			RevisionID: revID, StationID: stationID, StationName: stationID,
			ContentHash: "h-" + stationID, SchemaVersion: "v1",
		}); ierr != nil && !strings.Contains(ierr.Error(), "conflict") {
			e.t.Fatalf("station: %v", ierr)
		}
	}
	if err := e.st.Tasks().Insert(ctx, &store.TaskRecord{
		TaskID: taskID, SchemaVersion: "v1", DestinationStationID: stationID,
		WindowStart: created.Add(-time.Hour), WindowEnd: created,
		ClientMetadata: json.RawMessage(`{}`), RoutingContent: json.RawMessage(`{}`),
		RoutingContentHash: "rh-" + taskID, SubmissionOrigin: "client", State: state,
		ParentTaskID: parentID, CreatedAt: created,
	}); err != nil {
		e.t.Fatalf("task %s: %v", taskID, err)
	}
	if runID != "" {
		if root != "" {
			if err := os.MkdirAll(root, 0o755); err != nil {
				e.t.Fatalf("mkdir root: %v", err)
			}
		}
		if err := e.st.Runs().Insert(ctx, &store.RunRecord{
			RunID: runID, TaskID: taskID, StationRevisionID: revID,
			RetryIndex: 0, WorkingRoot: root, State: runState, Canonicality: "canonical",
		}); err != nil {
			e.t.Fatalf("run %s: %v", runID, err)
		}
	}
}

func (e *testEnv) drainCleanup() int {
	e.t.Helper()
	adapter := retention.NewStoreCleanupAdapter(e.st, e.cfg, retention.NewAuditLogger(e.logDir), zerolog.Nop())
	w := cleanup.New(cleanup.Config{
		WorkSource: adapter, ResultSink: adapter,
		AllowedRoots: retention.CleanupAllowedRoots(e.cfg),
		Logger:       zerolog.Nop(),
	})
	n, err := w.Tick(context.Background())
	if err != nil {
		e.t.Fatalf("cleanup tick: %v", err)
	}
	return n
}

func (e *testEnv) intents() []store.CleanupIntentRecord {
	e.t.Helper()
	list, err := e.st.CleanupIntents().List(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

func TestRetention_WorkingRootsOverridesAndAtomicCleanup(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	logDir := filepath.Join(t.TempDir(), "logs")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: logDir},
		Retention: &config.RetentionConfig{
			Schedule:     "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{Period: "14d"},
		},
	}
	src := &fakeStations{
		ids: []string{"fast", "keep", "slow"},
		overrides: map[string]stations.StationRetention{
			"fast": {Period: "24h"},
			"keep": {Enabled: boolPtr(false)},
		},
	}
	e := newEnv(t, cfg, src, now)
	fastOldRoot := filepath.Join(base, "fast-old")
	fastActiveRoot := filepath.Join(base, "fast-active")
	slowOldRoot := filepath.Join(base, "slow-old")
	keepRoot := filepath.Join(base, "keep-old")
	e.seedTask("fast", "t-fast-old", "completed", now.Add(-48*time.Hour), "r-fast-old", fastOldRoot, "complete", "")
	e.seedTask("fast", "t-fast-active", "running", now.Add(-48*time.Hour), "r-fast-active", fastActiveRoot, "running", "")
	e.seedTask("fast", "t-fast-young", "completed", now.Add(-time.Hour), "r-fast-young", filepath.Join(base, "fast-young"), "complete", "")
	e.seedTask("keep", "t-keep-old", "completed", now.Add(-30*24*time.Hour), "r-keep-old", keepRoot, "complete", "")
	e.seedTask("slow", "t-slow-old", "completed", now.Add(-20*24*time.Hour), "r-slow-old", slowOldRoot, "complete", "")
	e.seedTask("slow", "t-slow-young", "completed", now.Add(-time.Hour), "r-slow-young", filepath.Join(base, "slow-young"), "complete", "")
	e.seedTask("slow", "t-child", "accepted", now.Add(-time.Hour), "", "", "", "t-fast-old")

	// Dry run is strictly side-effect free.
	dry, err := e.svc.RunNow(context.Background(), retention.RunOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dry.TasksRemoved != 2 || dry.RunsRemoved != 2 || len(dry.WorkingRoots) != 2 {
		t.Fatalf("dry report = %+v", dry)
	}
	if len(dry.Skipped) != 1 || dry.Skipped[0].TaskID != "t-fast-active" {
		t.Fatalf("skipped = %+v", dry.Skipped)
	}
	if len(e.intents()) != 0 {
		t.Fatalf("dry run created intents: %+v", e.intents())
	}
	if _, err := os.Stat(filepath.Join(logDir, "retention.log")); !os.IsNotExist(err) {
		t.Fatalf("dry run created retention.log: %v", err)
	}
	if _, err := e.st.Tasks().Get(context.Background(), "t-fast-old"); err != nil {
		t.Fatalf("dry run removed task: %v", err)
	}

	rep, err := e.svc.RunNow(context.Background(), retention.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.TasksRemoved != 2 || rep.RunsRemoved != 2 || len(rep.WorkingRoots) != 2 {
		t.Fatalf("report = %+v", rep)
	}
	intents := e.intents()
	if len(intents) != 2 {
		t.Fatalf("intents = %+v", intents)
	}
	if _, err := e.st.Tasks().Get(context.Background(), "t-fast-old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("fast old task err = %v", err)
	}
	if _, err := e.st.Tasks().Get(context.Background(), "t-slow-old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("slow old task err = %v", err)
	}
	if _, err := e.st.Tasks().Get(context.Background(), "t-keep-old"); err != nil {
		t.Fatalf("keep task removed: %v", err)
	}
	if _, err := e.st.Tasks().Get(context.Background(), "t-fast-active"); err != nil {
		t.Fatalf("active task removed: %v", err)
	}
	child, err := e.st.Tasks().Get(context.Background(), "t-child")
	if err != nil || child.ParentTaskID != "" {
		t.Fatalf("child = %+v err=%v", child, err)
	}

	// Retention.log has working-root lines with station and task/run ids.
	logData, err := os.ReadFile(filepath.Join(logDir, "retention.log"))
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logData)
	for _, want := range []string{"station_id=fast", "task_id=t-fast-old", "run_id=r-fast-old", "station_id=slow"} {
		if !strings.Contains(logText, want) {
			t.Fatalf("retention.log missing %q:\n%s", want, logText)
		}
	}

	// Worker removes queued roots and records results.
	if n := e.drainCleanup(); n != 2 {
		t.Fatalf("cleanup processed = %d, want 2", n)
	}
	for _, root := range []string{fastOldRoot, slowOldRoot} {
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("root still exists %s: %v", root, err)
		}
	}
	if _, err := os.Stat(fastActiveRoot); err != nil {
		t.Fatalf("active root removed: %v", err)
	}
	if _, err := os.Stat(keepRoot); err != nil {
		t.Fatalf("opt-out root removed: %v", err)
	}
	for _, it := range e.intents() {
		if it.State != store.CleanupIntentCompleted {
			t.Fatalf("intent state = %+v", it)
		}
	}
	logData, _ = os.ReadFile(filepath.Join(logDir, "retention.log"))
	if !strings.Contains(string(logData), "result=removed") {
		t.Fatalf("retention.log missing worker result:\n%s", logData)
	}
}

func TestRetention_OrphanSweepAndWatcherStatePreserved(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: filepath.Join(t.TempDir(), "logs")},
		Retention: &config.RetentionConfig{
			Schedule:     "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{Period: "14d"},
		},
	}
	src := &fakeStations{ids: []string{"s"}}
	e := newEnv(t, cfg, src, now)
	oldOrphan := filepath.Join(base, "orphan-old")
	youngOrphan := filepath.Join(base, "orphan-young")
	refRoot := filepath.Join(base, "referenced")
	for _, d := range []string{oldOrphan, youngOrphan, refRoot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := now.Add(-20 * 24 * time.Hour)
	_ = os.Chtimes(oldOrphan, oldTime, oldTime)
	_ = os.Chtimes(refRoot, oldTime, oldTime)
	e.seedTask("s", "t-active", "running", now.Add(-48*time.Hour), "r-active", refRoot, "running", "")
	watcher := filepath.Join(t.TempDir(), "state", "watcher", "done")
	if err := os.MkdirAll(filepath.Dir(watcher), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(watcher, []byte("state"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(watcher, oldTime, oldTime)

	rep, err := e.svc.RunNow(context.Background(), retention.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.OrphanRoots) != 1 || normalize(rep.OrphanRoots[0]) != normalize(oldOrphan) {
		t.Fatalf("orphan roots = %+v", rep.OrphanRoots)
	}
	intents := e.intents()
	if len(intents) != 1 || intents[0].Kind != store.CleanupKindOrphanRoot {
		t.Fatalf("intents = %+v", intents)
	}
	if n := e.drainCleanup(); n != 1 {
		t.Fatalf("processed = %d", n)
	}
	if _, err := os.Stat(oldOrphan); !os.IsNotExist(err) {
		t.Fatalf("old orphan still exists: %v", err)
	}
	for _, p := range []string{youngOrphan, refRoot, watcher} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("preserved path removed %s: %v", p, err)
		}
	}
}

func normalize(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func oldTimes(t *testing.T, path string, when time.Time) {
	t.Helper()
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func TestRetention_RollingArchiveAndMetadataPreserved(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	raRoot := filepath.Join(t.TempDir(), "ra")
	unconfiguredRoot := filepath.Join(t.TempDir(), "unconfigured")
	disabledRoot := filepath.Join(t.TempDir(), "disabled")
	missingRoot := filepath.Join(t.TempDir(), "missing")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: filepath.Join(t.TempDir(), "logs")},
		Retention: &config.RetentionConfig{
			Schedule:     "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{Period: "24h"},
		},
		RollingArchives: map[string]config.RollingArchive{
			"ra":           {Path: raRoot, Mode: "read_write", Retention: config.RollingArchiveRetention{Period: "24h"}},
			"unconfigured": {Path: unconfiguredRoot, Mode: "read_write", Retention: config.RollingArchiveRetention{LegacyLabel: "keep-fixtures"}},
			"disabled":     {Path: disabledRoot, Mode: "read_write", Retention: config.RollingArchiveRetention{Enabled: boolPtr(false), Period: "24h"}},
			"missing":      {Path: missingRoot, Mode: "read_write", Retention: config.RollingArchiveRetention{Period: "24h"}},
		},
	}
	src := &fakeStations{ids: []string{"s"}}
	e := newEnv(t, cfg, src, now)
	oldFile := filepath.Join(raRoot, "old.tar")
	oldDir := filepath.Join(raRoot, "old-dir")
	youngDir := filepath.Join(raRoot, "young-dir")
	nestedOld := filepath.Join(youngDir, "nested.tar")
	unconfFile := filepath.Join(unconfiguredRoot, "keep.tar")
	disabledFile := filepath.Join(disabledRoot, "disabled.tar")
	for _, d := range []string{raRoot, unconfiguredRoot, disabledRoot, oldDir, youngDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{oldFile, nestedOld, unconfFile, disabledFile} {
		if err := os.WriteFile(f, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(oldDir, "a"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-48 * time.Hour)
	oldTimes(t, oldFile, old)
	oldTimes(t, oldDir, old)
	oldTimes(t, nestedOld, old)
	oldTimes(t, unconfFile, old)
	oldTimes(t, disabledFile, old)
	oldTimes(t, youngDir, now)

	// Live task/run/artifact/publication for metadata preservation.
	workRoot := filepath.Join(base, "live-root")
	e.seedTask("s", "t-live", "completed", now.Add(-time.Hour), "r-live", workRoot, "complete", "")
	ctx := context.Background()
	if _, err := e.st.DB().ExecContext(ctx, `
		INSERT INTO artifacts (artifact_id, producing_run_id, logical_type, object_kind, file_type, path, size, created_at)
		VALUES ('art-old', 'r-live', 'output', 'regular_file', 'TAR', ?, 4, ?)`, oldFile, old); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().ExecContext(ctx, `
		INSERT INTO rolling_archive_publications
			(publication_id, artifact_id, producing_run_id, archive_id, target_path, object_kind, publication_mode, publication_state, size, created_at)
		VALUES ('pub-old', 'art-old', 'r-live', 'ra', 'old.tar', 'regular_file', 'copy', 'published', 4, ?)`, old); err != nil {
		t.Fatal(err)
	}
	// An old working-root task too, to verify scope isolation when archive fails.
	oldTaskRoot := filepath.Join(base, "old-root")
	e.seedTask("s", "t-old", "completed", now.Add(-48*time.Hour), "r-old", oldTaskRoot, "complete", "")

	rep, err := e.svc.RunNow(context.Background(), retention.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	foundMissingErr := false
	for _, msg := range rep.Errors {
		if strings.Contains(msg, "archive missing") {
			foundMissingErr = true
		}
	}
	if !foundMissingErr {
		t.Fatalf("missing archive error not reported: %+v", rep.Errors)
	}
	if len(rep.ArchiveEntries) != 2 {
		t.Fatalf("archive entries = %+v", rep.ArchiveEntries)
	}
	for _, ae := range rep.ArchiveEntries {
		if ae.ArchiveID != "ra" || (ae.Path != "old.tar" && ae.Path != "old-dir") {
			t.Fatalf("unexpected archive entry %+v", ae)
		}
	}
	if rep.TasksRemoved != 1 {
		t.Fatalf("working-root scope did not run despite archive error: %+v", rep)
	}
	if n := e.drainCleanup(); n != 3 {
		t.Fatalf("cleanup processed = %d, want 3", n)
	}
	for _, p := range []string{oldFile, oldDir, oldTaskRoot} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected removed %s: %v", p, err)
		}
	}
	for _, p := range []string{youngDir, nestedOld, unconfFile, disabledFile, raRoot} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected preserved %s: %v", p, err)
		}
	}
	var artifacts, pubs int
	if err := e.st.DB().QueryRow(`SELECT COUNT(*) FROM artifacts WHERE artifact_id='art-old'`).Scan(&artifacts); err != nil || artifacts != 1 {
		t.Fatalf("artifact metadata count=%d err=%v", artifacts, err)
	}
	if err := e.st.DB().QueryRow(`SELECT COUNT(*) FROM rolling_archive_publications WHERE publication_id='pub-old'`).Scan(&pubs); err != nil || pubs != 1 {
		t.Fatalf("publication metadata count=%d err=%v", pubs, err)
	}
	logText, _ := os.ReadFile(filepath.Join(cfg.Storage.LogDir, "retention.log"))
	for _, want := range []string{"archive_id=ra", "path=old.tar"} {
		if !strings.Contains(string(logText), want) {
			t.Fatalf("retention.log missing %q:\n%s", want, logText)
		}
	}
}

func intPtr(v int) *int { return &v }

func TestRetention_RollingArchiveOverridesAndKeepLast(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	raRoot := filepath.Join(t.TempDir(), "ra")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: filepath.Join(t.TempDir(), "logs")},
		Retention: &config.RetentionConfig{
			Schedule:     "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{Period: "24h"},
		},
		RollingArchives: map[string]config.RollingArchive{
			"ra": {
				Path: raRoot,
				Mode: "read_write",
				Retention: config.RollingArchiveRetention{
					Period:   "14d",
					KeepLast: intPtr(0),
					Overrides: []config.RollingArchiveRetentionOverride{
						{Glob: "*SRFMAP_AX*", Period: "400d", KeepLast: intPtr(1)},
						{Glob: "*WATREF_AX*", KeepLast: intPtr(1)},
						{Glob: "*ZERO_AX*", KeepLast: intPtr(0)},
					},
				},
			},
		},
	}
	e := newEnv(t, cfg, &fakeStations{ids: []string{"s"}}, now)
	if err := os.MkdirAll(raRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]time.Time{
		"s_old_SRFMAP_AX.tar": now.Add(-10000 * time.Hour), // expired even under 400d
		"s_mid_SRFMAP_AX.tar": now.Add(-5000 * time.Hour),  // kept by 400d period deviation
		"w_old_WATREF_AX.tar": now.Add(-40 * 24 * time.Hour),
		"w_new_WATREF_AX.tar": now.Add(-20 * 24 * time.Hour), // kept by keep_last floor
		"z_old_ZERO_AX.tar":   now.Add(-40 * 24 * time.Hour), // keep_last 0 disables floor
		"unmatched_old.tar":   now.Add(-40 * 24 * time.Hour), // top-level policy
	}
	for name, when := range files {
		p := filepath.Join(raRoot, name)
		if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
		oldTimes(t, p, when)
	}

	dry, err := e.svc.RunNow(context.Background(), retention.RunOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.ArchiveEntries) != 4 {
		t.Fatalf("dry archive entries = %+v, want 4", dry.ArchiveEntries)
	}
	if len(dry.ArchiveKept) != 1 || dry.ArchiveKept[0].Path != "w_new_WATREF_AX.tar" || dry.ArchiveKept[0].Reason != "keep_last" {
		t.Fatalf("dry archive kept = %+v", dry.ArchiveKept)
	}
	if len(e.intents()) != 0 {
		t.Fatalf("dry run created intents: %+v", e.intents())
	}

	rep, err := e.svc.RunNow(context.Background(), retention.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ArchiveEntries) != 4 || len(rep.ArchiveKept) != 1 {
		t.Fatalf("report entries=%+v kept=%+v", rep.ArchiveEntries, rep.ArchiveKept)
	}
	wantRemoved := map[string]bool{
		"s_old_SRFMAP_AX.tar": true,
		"w_old_WATREF_AX.tar": true,
		"z_old_ZERO_AX.tar":   true,
		"unmatched_old.tar":   true,
	}
	for _, ae := range rep.ArchiveEntries {
		if !wantRemoved[ae.Path] {
			t.Fatalf("unexpected removal %q", ae.Path)
		}
	}
	if n := e.drainCleanup(); n != 4 {
		t.Fatalf("cleanup processed = %d, want 4", n)
	}
	for name := range wantRemoved {
		if _, err := os.Stat(filepath.Join(raRoot, name)); !os.IsNotExist(err) {
			t.Fatalf("expected removed %s: %v", name, err)
		}
	}
	for _, name := range []string{"s_mid_SRFMAP_AX.tar", "w_new_WATREF_AX.tar"} {
		if _, err := os.Stat(filepath.Join(raRoot, name)); err != nil {
			t.Fatalf("expected preserved %s: %v", name, err)
		}
	}
}

func TestRetention_OnDemandFiltersDryRunAndSchedulerDisabled(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	raRoot := filepath.Join(t.TempDir(), "ra")
	logDir := filepath.Join(t.TempDir(), "logs")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: logDir},
		Retention: &config.RetentionConfig{
			SchedulerEnabled: boolPtr(false),
			WorkingRoots:     &config.WorkingRootsRetention{Period: "24h"},
		},
		RollingArchives: map[string]config.RollingArchive{
			"ra": {Path: raRoot, Mode: "read_write", Retention: config.RollingArchiveRetention{Period: "24h"}},
		},
	}
	src := &fakeStations{ids: []string{"a", "b"}}
	e := newEnv(t, cfg, src, now)
	e.seedTask("a", "t-a", "completed", now.Add(-48*time.Hour), "r-a", filepath.Join(base, "r-a"), "complete", "")
	e.seedTask("b", "t-b", "completed", now.Add(-48*time.Hour), "r-b", filepath.Join(base, "r-b"), "complete", "")
	oldFile := filepath.Join(raRoot, "old.tar")
	if err := os.MkdirAll(raRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-48 * time.Hour)
	oldTimes(t, oldFile, old)
	orphan := filepath.Join(base, "orphan")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	oldTimes(t, orphan, old)

	if e.svc.SchedulerEnabled() {
		t.Fatal("scheduler should be inactive when scheduler_enabled=false")
	}
	done := make(chan struct{})
	go func() { e.svc.Run(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Run should return immediately when scheduler is disabled")
	}

	dry, err := e.svc.RunNow(context.Background(), retention.RunOptions{DryRun: true, StationID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if dry.TasksRemoved != 1 || len(dry.ArchiveEntries) != 0 || len(dry.OrphanRoots) != 0 {
		t.Fatalf("station dry report = %+v", dry)
	}
	if len(e.intents()) != 0 {
		t.Fatal("dry run created intents")
	}
	if _, err := os.Stat(filepath.Join(logDir, "retention.log")); !os.IsNotExist(err) {
		t.Fatalf("dry run created log: %v", err)
	}

	unknown, err := e.svc.RunNow(context.Background(), retention.RunOptions{StationID: "nope"})
	if err != nil || unknown.TasksRemoved != 0 || len(unknown.ArchiveEntries) != 0 {
		t.Fatalf("unknown station report = %+v err=%v", unknown, err)
	}

	filtered, err := e.svc.RunNow(context.Background(), retention.RunOptions{StationID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.TasksRemoved != 1 || len(filtered.ArchiveEntries) != 0 || len(filtered.OrphanRoots) != 0 {
		t.Fatalf("filtered report = %+v", filtered)
	}
	if _, err := e.st.Tasks().Get(context.Background(), "t-a"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("station a task err = %v", err)
	}
	if _, err := e.st.Tasks().Get(context.Background(), "t-b"); err != nil {
		t.Fatalf("station b task removed by station filter: %v", err)
	}
	if _, err := os.Stat(oldFile); err != nil {
		t.Fatalf("station filter touched archive: %v", err)
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatalf("station filter touched orphan: %v", err)
	}

	// Full on-demand sweep works with scheduler disabled.
	all, err := e.svc.RunNow(context.Background(), retention.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if all.TasksRemoved != 1 || len(all.ArchiveEntries) != 1 || len(all.OrphanRoots) != 1 {
		t.Fatalf("full sweep report = %+v", all)
	}
}

func TestRetention_AbsentPolicyAndNoEnabledScopeNoop(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	logDir := filepath.Join(t.TempDir(), "logs")
	cfg := &config.Config{Storage: config.PathsConfig{LogDir: logDir}}
	e := newEnv(t, cfg, &fakeStations{ids: []string{"s"}}, now)
	ctx := context.Background()
	e.seedTask("s", "t", "completed", now.Add(-1000*time.Hour), "r", filepath.Join(t.TempDir(), "root"), "complete", "")
	for _, dry := range []bool{true, false} {
		rep, err := e.svc.RunNow(ctx, retention.RunOptions{DryRun: dry})
		if err != nil || rep.TasksRemoved != 0 || len(rep.Errors) != 0 {
			t.Fatalf("absent policy report=%+v err=%v", rep, err)
		}
	}
	if _, err := os.Stat(filepath.Join(logDir, "retention.log")); !os.IsNotExist(err) {
		t.Fatalf("absent policy created retention.log: %v", err)
	}
	if _, err := e.st.Tasks().Get(ctx, "t"); err != nil {
		t.Fatalf("absent policy removed task: %v", err)
	}

	cfg2 := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: filepath.Join(t.TempDir(), "working2"), LogDir: logDir},
		Retention: &config.RetentionConfig{
			Schedule:     "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{Enabled: boolPtr(false)},
		},
	}
	e2 := newEnv(t, cfg2, &fakeStations{ids: []string{"s"}}, now)
	root2 := filepath.Join(cfg2.Storage.WorkingRootBase, "root2")
	e2.seedTask("s", "t2", "completed", now.Add(-1000*time.Hour), "r2", root2, "complete", "")
	rep, err := e2.svc.RunNow(ctx, retention.RunOptions{})
	if err != nil || rep.TasksRemoved != 0 || len(rep.Errors) != 0 {
		t.Fatalf("disabled scope report=%+v err=%v", rep, err)
	}
	if _, err := e2.st.Tasks().Get(ctx, "t2"); err != nil {
		t.Fatalf("disabled working-root scope removed task: %v", err)
	}
	if _, err := os.Stat(root2); err != nil {
		t.Fatalf("disabled working-root scope removed root: %v", err)
	}
	if len(e2.intents()) != 0 {
		t.Fatal("disabled scope created intents")
	}
	if _, err := os.Stat(filepath.Join(logDir, "retention.log")); !os.IsNotExist(err) {
		t.Fatalf("disabled scope created retention.log: %v", err)
	}
}

func TestRetention_WorkingRootPeriodOverridesAndOptOut(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	logDir := filepath.Join(t.TempDir(), "logs")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: logDir},
		Retention: &config.RetentionConfig{
			Schedule: "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{
				Period: "10d",
				Overrides: []config.WorkingRootRetentionOverride{
					{StationID: "watch", Period: "2d"},
				},
			},
		},
	}
	src := &fakeStations{
		ids: []string{"camsp", "keep", "plain", "watch"},
		overrides: map[string]stations.StationRetention{
			"watch": {Period: "5d"},
			"camsp": {Period: "5d"},
			"keep":  {Enabled: boolPtr(false)},
		},
	}
	// camsp has a station period (5d) but a keep_last-only central override,
	// so period falls back to the station period. keep is opted out locally but
	// has a central override that must not re-enable it.
	cfg.Retention.WorkingRoots.Overrides = append(cfg.Retention.WorkingRoots.Overrides,
		config.WorkingRootRetentionOverride{StationID: "camsp", KeepLast: intPtr(1)},
		config.WorkingRootRetentionOverride{StationID: "keep", Period: "1d", KeepLast: intPtr(1)},
	)
	e := newEnv(t, cfg, src, now)
	for _, seed := range []struct {
		station, task string
		age           time.Duration
	}{
		{"watch", "watch-expired", 72 * time.Hour},
		{"watch", "watch-young", 24 * time.Hour},
		{"camsp", "camsp-expired", 6 * 24 * time.Hour},
		{"camsp", "camsp-young", 4 * 24 * time.Hour},
		{"plain", "plain-expired", 11 * 24 * time.Hour},
		{"plain", "plain-young", 5 * 24 * time.Hour},
		{"keep", "keep-old", 30 * 24 * time.Hour},
	} {
		e.seedTask(seed.station, seed.task, "completed", now.Add(-seed.age), "r-"+seed.task, filepath.Join(base, "r-"+seed.task), "complete", "")
	}
	oldOrphan := filepath.Join(base, "orphan-old")
	youngOrphan := filepath.Join(base, "orphan-young")
	for _, d := range []string{oldOrphan, youngOrphan} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldTimes(t, oldOrphan, now.Add(-11*24*time.Hour))
	oldTimes(t, youngOrphan, now.Add(-5*24*time.Hour))

	ctx := context.Background()
	dry, err := e.svc.RunNow(ctx, retention.RunOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	periods := map[string]string{}
	for _, sr := range dry.Stations {
		periods[sr.StationID] = sr.Period
	}
	for station, want := range map[string]string{
		"watch": "48h0m0s",
		"camsp": "120h0m0s",
		"plain": "240h0m0s",
	} {
		if periods[station] != want {
			t.Fatalf("station %s period = %q, want %q (all=%v)", station, periods[station], want, periods)
		}
	}
	if dry.TasksRemoved != 3 || dry.RunsRemoved != 3 {
		t.Fatalf("dry report = %+v, want watch/camsp/plain expired tasks only", dry)
	}
	if len(dry.OrphanRoots) != 1 || dry.OrphanRoots[0] != oldOrphan {
		t.Fatalf("orphan roots = %v, want only central-period-expired %s", dry.OrphanRoots, oldOrphan)
	}
	if len(e.intents()) != 0 {
		t.Fatalf("dry-run created intents: %+v", e.intents())
	}

	rep, err := e.svc.RunNow(ctx, retention.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.TasksRemoved != 3 || rep.RunsRemoved != 3 {
		t.Fatalf("report = %+v", rep)
	}
	for _, id := range []string{"watch-expired", "camsp-expired", "plain-expired"} {
		if _, err := e.st.Tasks().Get(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("task %s not removed: %v", id, err)
		}
	}
	for _, id := range []string{"watch-young", "camsp-young", "plain-young", "keep-old"} {
		if _, err := e.st.Tasks().Get(ctx, id); err != nil {
			t.Fatalf("task %s unexpectedly removed: %v", id, err)
		}
	}
	if len(e.intents()) != 4 {
		t.Fatalf("intents = %+v, want 3 working roots + 1 orphan", e.intents())
	}
	if n := e.drainCleanup(); n != 4 {
		t.Fatalf("cleanup processed = %d, want 4", n)
	}
	if _, err := os.Stat(oldOrphan); !os.IsNotExist(err) {
		t.Fatalf("old orphan not removed: %v", err)
	}
	if _, err := os.Stat(youngOrphan); err != nil {
		t.Fatalf("young orphan removed despite central 10d period: %v", err)
	}
}

func TestRetention_WorkingRootKeepLastFloorAndReporting(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	logDir := filepath.Join(t.TempDir(), "logs")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: logDir},
		Retention: &config.RetentionConfig{
			Schedule: "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{
				Period: "24h",
				Overrides: []config.WorkingRootRetentionOverride{
					{StationID: "watch", Period: "24h", KeepLast: intPtr(2)},
					{StationID: "busy", KeepLast: intPtr(2)},
					{StationID: "camsp", KeepLast: intPtr(1)},
					{StationID: "zero", KeepLast: intPtr(0)},
				},
			},
		},
	}
	src := &fakeStations{ids: []string{"busy", "camsp", "watch", "zero"}}
	var logBuf strings.Builder
	logger := zerolog.New(&logBuf)
	e := newEnvWithScannerAndLogger(t, cfg, src, now, nil, logger)

	// watch: 4 expired eligible tasks + a newer active task. keep_last=2 protects
	// the two newest eligible expired tasks; active task is skipped and does not
	// consume a floor slot.
	for i, age := range []time.Duration{5 * 24 * time.Hour, 10 * 24 * time.Hour, 20 * 24 * time.Hour, 30 * 24 * time.Hour} {
		id := []string{"watch-keep-1", "watch-keep-2", "watch-drop-1", "watch-drop-2"}[i]
		e.seedTask("watch", id, "completed", now.Add(-age), "r-"+id, filepath.Join(base, id), "complete", "")
	}
	e.seedTask("watch", "watch-active", "running", now.Add(-3*24*time.Hour), "r-watch-active", filepath.Join(base, "watch-active"), "running", "")

	// busy: two unexpired eligible tasks consume both floor slots, leaving two
	// expired tasks removable.
	e.seedTask("busy", "busy-young-1", "completed", now.Add(-1*time.Hour), "r-busy-young-1", filepath.Join(base, "busy-young-1"), "complete", "")
	e.seedTask("busy", "busy-young-2", "completed", now.Add(-2*time.Hour), "r-busy-young-2", filepath.Join(base, "busy-young-2"), "complete", "")
	e.seedTask("busy", "busy-old-1", "completed", now.Add(-48*time.Hour), "r-busy-old-1", filepath.Join(base, "busy-old-1"), "complete", "")
	e.seedTask("busy", "busy-old-2", "completed", now.Add(-72*time.Hour), "r-busy-old-2", filepath.Join(base, "busy-old-2"), "complete", "")

	// camsp: one floor slot protects its newest expired task; zero explicitly
	// disables the floor despite central overrides being present.
	e.seedTask("camsp", "camsp-keep", "completed", now.Add(-48*time.Hour), "r-camsp-keep", filepath.Join(base, "camsp-keep"), "complete", "")
	e.seedTask("camsp", "camsp-drop", "completed", now.Add(-72*time.Hour), "r-camsp-drop", filepath.Join(base, "camsp-drop"), "complete", "")
	e.seedTask("zero", "zero-drop", "completed", now.Add(-72*time.Hour), "r-zero-drop", filepath.Join(base, "zero-drop"), "complete", "")

	ctx := context.Background()
	dry, err := e.svc.RunNow(ctx, retention.RunOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dry.TasksRemoved != 6 || dry.RunsRemoved != 6 {
		t.Fatalf("dry report = %+v, want 6 tasks removed", dry)
	}
	expectedRemoved := []string{"watch-drop-1", "watch-drop-2", "busy-old-1", "busy-old-2", "camsp-drop", "zero-drop"}
	expectedSkipped := map[string]string{
		"watch-keep-1": "keep_last",
		"watch-keep-2": "keep_last",
		"camsp-keep":   "keep_last",
		"watch-active": "active_task",
	}
	if len(dry.Skipped) != len(expectedSkipped) {
		t.Fatalf("dry skipped = %+v, want %d entries", dry.Skipped, len(expectedSkipped))
	}
	for _, item := range dry.Skipped {
		if expectedSkipped[item.TaskID] != item.Reason {
			t.Fatalf("dry skipped item = %+v, want reason %q", item, expectedSkipped[item.TaskID])
		}
	}
	// Station summary skipped counts include floor skips.
	stationSkipped := map[string]int{}
	for _, sr := range dry.Stations {
		stationSkipped[sr.StationID] = sr.Skipped
	}
	if stationSkipped["watch"] != 3 || stationSkipped["camsp"] != 1 || stationSkipped["busy"] != 0 || stationSkipped["zero"] != 0 {
		t.Fatalf("station skipped counts = %v", stationSkipped)
	}

	// Station filter applies the same floor only to the requested station.
	filtered, err := e.svc.RunNow(ctx, retention.RunOptions{DryRun: true, StationID: "watch"})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.TasksRemoved != 2 || len(filtered.Skipped) != 3 {
		t.Fatalf("filtered dry report = %+v", filtered)
	}
	if len(e.intents()) != 0 {
		t.Fatalf("dry-run created intents: %+v", e.intents())
	}

	rep, err := e.svc.RunNow(ctx, retention.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.TasksRemoved != 6 || rep.RunsRemoved != 6 {
		t.Fatalf("report = %+v", rep)
	}
	if len(rep.Skipped) != len(dry.Skipped) {
		t.Fatalf("real skipped = %+v, want same as dry %+v", rep.Skipped, dry.Skipped)
	}
	for _, id := range expectedRemoved {
		if _, err := e.st.Tasks().Get(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("task %s not removed: %v", id, err)
		}
	}
	for id := range expectedSkipped {
		if _, err := e.st.Tasks().Get(ctx, id); err != nil {
			t.Fatalf("skipped task %s removed: %v", id, err)
		}
	}
	if len(e.intents()) != 6 {
		t.Fatalf("intents = %+v, want 6", e.intents())
	}
	intentTargets := map[string]bool{}
	for _, intent := range e.intents() {
		intentTargets[intent.TaskID] = true
	}
	for _, id := range []string{"watch-keep-1", "watch-keep-2", "camsp-keep"} {
		if intentTargets[id] {
			t.Fatalf("protected task %s has cleanup intent", id)
		}
	}
	logData, err := os.ReadFile(filepath.Join(logDir, "retention.log"))
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logData)
	for _, id := range []string{"watch-keep-1", "watch-keep-2", "camsp-keep"} {
		if strings.Contains(logText, id) {
			t.Fatalf("retention.log contains protected task %s:\n%s", id, logText)
		}
	}
	if !strings.Contains(logBuf.String(), `"reason":"keep_last"`) {
		t.Fatalf("stdout log missing keep_last skip reason: %s", logBuf.String())
	}
	if n := e.drainCleanup(); n != 6 {
		t.Fatalf("cleanup processed = %d, want 6", n)
	}
	for _, id := range []string{"watch-keep-1", "watch-keep-2", "camsp-keep"} {
		if _, err := os.Stat(filepath.Join(base, id)); err != nil {
			t.Fatalf("protected root %s removed: %v", id, err)
		}
	}
}

func TestRetention_PreflightFailureAbortsBeforeCleanup(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	raRoot := filepath.Join(t.TempDir(), "ra")
	blocked := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: blocked},
		Retention: &config.RetentionConfig{
			Schedule:     "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{Period: "24h"},
		},
		RollingArchives: map[string]config.RollingArchive{
			"ra": {Path: raRoot, Mode: "read_write", Retention: config.RollingArchiveRetention{Period: "24h"}},
		},
	}
	e := newEnv(t, cfg, &fakeStations{ids: []string{"s"}}, now)
	root := filepath.Join(base, "r-old")
	e.seedTask("s", "t-old", "completed", now.Add(-48*time.Hour), "r-old", root, "complete", "")
	if err := os.MkdirAll(raRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	oldArchive := filepath.Join(raRoot, "old.tar")
	if err := os.WriteFile(oldArchive, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := now.Add(-48 * time.Hour)
	if err := os.Chtimes(oldArchive, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	// Dry-run must not touch log infrastructure and still reports planned work.
	dry, err := e.svc.RunNow(ctx, retention.RunOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry run failed on unwritable log dir: %v", err)
	}
	if dry.TasksRemoved != 1 || len(dry.ArchiveEntries) != 1 {
		t.Fatalf("dry report = %+v", dry)
	}

	rep, err := e.svc.RunNow(ctx, retention.RunOptions{})
	if !errors.Is(err, retention.ErrInfrastructure) {
		t.Fatalf("err = %v, want ErrInfrastructure", err)
	}
	if !strings.Contains(err.Error(), "audit log") || !strings.Contains(err.Error(), "not writable") {
		t.Fatalf("error lacks actionable log diagnostic: %v", err)
	}
	if rep == nil || len(rep.CleanupIntents) != 0 {
		t.Fatalf("report after preflight failure = %+v", rep)
	}
	if _, err := e.st.Tasks().Get(ctx, "t-old"); err != nil {
		t.Fatalf("preflight failure removed task: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("preflight failure removed working root: %v", err)
	}
	if _, err := os.Stat(oldArchive); err != nil {
		t.Fatalf("preflight failure removed archive entry: %v", err)
	}
	if len(e.intents()) != 0 {
		t.Fatalf("preflight failure created intents: %+v", e.intents())
	}
}

type sabotageAuditScanner struct {
	retention.LocalScanner
	logDir    string
	sabotaged bool
}

func (s *sabotageAuditScanner) ScanArchiveEntries(ctx context.Context, archiveID, root string) ([]retention.ArchiveEntry, error) {
	if !s.sabotaged {
		path := filepath.Join(s.logDir, "retention.log")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err := os.Mkdir(path, 0o755); err != nil {
			return nil, err
		}
		s.sabotaged = true
	}
	return s.LocalScanner.ScanArchiveEntries(ctx, archiveID, root)
}

func TestRetention_PostPreflightLogWriteFailureDoesNotReverseCleanup(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	raRoot := filepath.Join(t.TempDir(), "ra")
	logDir := filepath.Join(t.TempDir(), "logs")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: logDir},
		Retention: &config.RetentionConfig{
			Schedule:     "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{Period: "24h"},
		},
		RollingArchives: map[string]config.RollingArchive{
			"ra": {Path: raRoot, Mode: "read_write", Retention: config.RollingArchiveRetention{Period: "24h"}},
		},
	}
	scanner := &sabotageAuditScanner{LocalScanner: retention.LocalScanner{}, logDir: logDir}
	e := newEnvWithScanner(t, cfg, &fakeStations{ids: []string{"s"}}, now, scanner)
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(raRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	oldArchive := filepath.Join(raRoot, "old.tar")
	if err := os.WriteFile(oldArchive, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := now.Add(-48 * time.Hour)
	if err := os.Chtimes(oldArchive, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	rep, err := e.svc.RunNow(context.Background(), retention.RunOptions{})
	if err != nil {
		t.Fatalf("post-preflight log failure returned error: %v", err)
	}
	if len(rep.CleanupIntents) != 1 || len(e.intents()) != 1 {
		t.Fatalf("cleanup intent not persisted: rep=%+v intents=%+v", rep, e.intents())
	}
	if len(rep.Errors) == 0 || !strings.Contains(strings.Join(rep.Errors, "\n"), "retention.log") {
		t.Fatalf("log error not reported: %+v", rep.Errors)
	}
	if n := e.drainCleanup(); n != 1 {
		t.Fatalf("cleanup processed = %d, want 1", n)
	}
	if _, err := os.Stat(oldArchive); !os.IsNotExist(err) {
		t.Fatalf("archive entry not removed despite later log failure: %v", err)
	}
	intents := e.intents()
	if len(intents) != 1 || intents[0].State != store.CleanupIntentCompleted {
		t.Fatalf("cleanup result not recorded durably: %+v", intents)
	}
}

func TestRetention_ScheduledSweepNoSyntheticTask(t *testing.T) {
	now := time.Now().UTC()
	base := filepath.Join(t.TempDir(), "working")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base, LogDir: filepath.Join(t.TempDir(), "logs")},
		Retention: &config.RetentionConfig{
			Schedule:     "* * * * * *",
			WorkingRoots: &config.WorkingRootsRetention{Period: "24h"},
		},
	}
	e := newEnv(t, cfg, &fakeStations{ids: []string{"s"}}, now)
	e.seedTask("s", "t-old", "completed", now.Add(-48*time.Hour), "r-old", filepath.Join(base, "r-old"), "complete", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.svc.Run(ctx)
	deadline := time.Now().Add(4 * time.Second)
	for {
		if _, err := e.st.Tasks().Get(context.Background(), "t-old"); errors.Is(err, store.ErrNotFound) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scheduled sweep did not run")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	var tasks, runs int
	if err := e.st.DB().QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DB().QueryRow(`SELECT COUNT(*) FROM runs`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if tasks != 0 || runs != 0 {
		t.Fatalf("synthetic rows created: tasks=%d runs=%d", tasks, runs)
	}
}

func TestValidateStationRetention_CrossConfig(t *testing.T) {
	overrides := map[string]stations.StationRetention{"fast": {Period: "24h"}}
	cfg := &config.Config{
		Retention: &config.RetentionConfig{
			WorkingRoots: &config.WorkingRootsRetention{Period: "14d"},
		},
	}
	if err := retention.ValidateStationRetention(cfg, overrides); err == nil || !strings.Contains(err.Error(), "retention.schedule") {
		t.Fatalf("missing schedule err = %v", err)
	}
	cfg.Retention.SchedulerEnabled = boolPtr(false)
	if err := retention.ValidateStationRetention(cfg, overrides); err != nil {
		t.Fatalf("scheduler disabled should validate without schedule: %v", err)
	}
	cfg.Retention.SchedulerEnabled = boolPtr(true)
	cfg.Retention.Schedule = "0 0 3 * * *"
	if err := retention.ValidateStationRetention(cfg, overrides); err != nil {
		t.Fatalf("valid cross config rejected: %v", err)
	}
	disabledScope := &config.Config{Retention: &config.RetentionConfig{Schedule: "0 0 3 * * *", WorkingRoots: &config.WorkingRootsRetention{Enabled: boolPtr(false)}}}
	if err := retention.ValidateStationRetention(disabledScope, overrides); err == nil || !strings.Contains(err.Error(), "working_roots") {
		t.Fatalf("disabled central scope override err = %v", err)
	}
}

func TestRetention_NoLogDirUsesStdoutOnly(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := filepath.Join(t.TempDir(), "working")
	cfg := &config.Config{
		Storage: config.PathsConfig{WorkingRootBase: base},
		Retention: &config.RetentionConfig{
			Schedule:     "0 0 3 * * *",
			WorkingRoots: &config.WorkingRootsRetention{Period: "24h"},
		},
	}
	st, err := store.Open("sqlite://" + filepath.Join(t.TempDir(), "stdout.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := store.Migrate(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.Stations().Insert(ctx, &store.StationRevisionRecord{
		RevisionID: "rev-s", StationID: "s", StationName: "s", ContentHash: "h", SchemaVersion: "v1",
	}); err != nil {
		t.Fatal(err)
	}
	created := now.Add(-48 * time.Hour)
	if err := st.Tasks().Insert(ctx, &store.TaskRecord{
		TaskID: "t", SchemaVersion: "v1", DestinationStationID: "s",
		WindowStart: created.Add(-time.Hour), WindowEnd: created,
		ClientMetadata: json.RawMessage(`{}`), RoutingContent: json.RawMessage(`{}`),
		RoutingContentHash: "rh", SubmissionOrigin: "client", State: "completed", CreatedAt: created,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Runs().Insert(ctx, &store.RunRecord{
		RunID: "r", TaskID: "t", StationRevisionID: "rev-s", RetryIndex: 0,
		WorkingRoot: filepath.Join(base, "r"), State: "complete", Canonicality: "canonical",
	}); err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	svc := retention.New(retention.Config{
		Store: st, Config: cfg, Stations: &fakeStations{ids: []string{"s"}},
		Logger: zerolog.New(&buf), Clock: func() time.Time { return now },
	})
	rep, err := svc.RunNow(ctx, retention.RunOptions{})
	if err != nil || rep.TasksRemoved != 1 {
		t.Fatalf("report=%+v err=%v", rep, err)
	}
	if !strings.Contains(buf.String(), "sweep completed") {
		t.Fatalf("stdout summary missing: %s", buf.String())
	}
}

func TestRetention_EndToEndConfigMigrationSweepAndWorker(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	base := filepath.Join(root, "working")
	archive := filepath.Join(root, "archive")
	logDir := filepath.Join(root, "logs")
	cfgYAML := `schema_version: veriproc.instance/v1
instance_id: e2e-retention
storage:
  working_root_base: ` + base + `
  log_dir: ` + logDir + `
retention:
  schedule: "0 0 3 * * *"
  scheduler_enabled: false
  working_roots:
    enabled: true
    period: 24h
rolling_archives:
  ra:
    path: ` + archive + `
    mode: read_write
    retention: {enabled: true, period: 24h, basis: mtime}
executor:
  type: stub
`
	cfgPath := filepath.Join(root, "instance.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load([]string{"--config", cfgPath}, nil)
	if err != nil {
		t.Fatalf("config load: %v", err)
	}
	st, err := store.Open("sqlite://" + filepath.Join(root, "e2e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := store.Migrate(context.Background(), st); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	src := &fakeStations{ids: []string{"a", "b"}}
	var stdout strings.Builder
	svc := retention.New(retention.Config{
		Store: st, Config: cfg, Stations: src,
		Logger: zerolog.New(&stdout), Clock: func() time.Time { return now },
	})
	e := &testEnv{t: t, st: st, cfg: cfg, now: now, base: base, logDir: logDir, svc: svc}
	rootA := filepath.Join(base, "a", "r0")
	rootB := filepath.Join(base, "b", "r0")
	e.seedTask("a", "t-a", "completed", now.Add(-48*time.Hour), "r-a", rootA, "complete", "")
	e.seedTask("b", "t-b", "completed", now.Add(-48*time.Hour), "r-b", rootB, "complete", "")
	orphan := filepath.Join(base, "orphan-old")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(archive, 0o755); err != nil {
		t.Fatal(err)
	}
	oldEntry := filepath.Join(archive, "old.tar")
	if err := os.WriteFile(oldEntry, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-48 * time.Hour)
	oldTimes(t, orphan, old)
	oldTimes(t, oldEntry, old)

	ctx := context.Background()
	dry, err := svc.RunNow(ctx, retention.RunOptions{DryRun: true, StationID: "a"})
	if err != nil || dry.TasksRemoved != 1 || len(dry.ArchiveEntries) != 0 || len(dry.OrphanRoots) != 0 {
		t.Fatalf("station dry report=%+v err=%v", dry, err)
	}
	if len(e.intents()) != 0 {
		t.Fatal("dry-run created intents")
	}
	unknown, err := svc.RunNow(ctx, retention.RunOptions{StationID: "unknown"})
	if err != nil || unknown.TasksRemoved != 0 {
		t.Fatalf("unknown station=%+v err=%v", unknown, err)
	}
	stationRun, err := svc.RunNow(ctx, retention.RunOptions{StationID: "a"})
	if err != nil || stationRun.TasksRemoved != 1 {
		t.Fatalf("station run=%+v err=%v", stationRun, err)
	}
	if _, err := os.Stat(oldEntry); err != nil {
		t.Fatalf("station filter touched archive: %v", err)
	}
	all, err := svc.RunNow(ctx, retention.RunOptions{})
	if err != nil || all.TasksRemoved != 1 || len(all.ArchiveEntries) != 1 || len(all.OrphanRoots) != 1 {
		t.Fatalf("full run=%+v err=%v", all, err)
	}
	if n := e.drainCleanup(); n != 4 {
		t.Fatalf("cleanup processed=%d, want 4", n)
	}
	for _, p := range []string{rootA, rootB, orphan, oldEntry} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected removed %s: %v", p, err)
		}
	}
	logData, err := os.ReadFile(filepath.Join(logDir, "retention.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"station_id=a", "task_id=t-a", "archive_id=ra", "path=old.tar", "result=removed"} {
		if !strings.Contains(string(logData), want) {
			t.Fatalf("retention.log missing %q:\n%s", want, logData)
		}
	}
	if !strings.Contains(stdout.String(), "sweep completed") {
		t.Fatalf("stdout missing sweep summary: %s", stdout.String())
	}
	var tasks, runs int
	_ = st.DB().QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&tasks)
	_ = st.DB().QueryRow(`SELECT COUNT(*) FROM runs`).Scan(&runs)
	if tasks != 0 || runs != 0 {
		t.Fatalf("synthetic rows after retention: tasks=%d runs=%d", tasks, runs)
	}
}
