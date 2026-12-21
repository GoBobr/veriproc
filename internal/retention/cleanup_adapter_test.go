package retention_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/cleanup"
	"github.com/gobobr/veriproc/internal/config"
	"github.com/gobobr/veriproc/internal/retention"
	"github.com/gobobr/veriproc/internal/store"
)

func newCleanupTest(t *testing.T) (*store.Store, *config.Config, *retention.StoreCleanupAdapter, *cleanup.Service, string) {
	t.Helper()
	base := filepath.Join(t.TempDir(), "working")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Storage: config.PathsConfig{WorkingRootBase: base}}
	st, err := store.Open("sqlite://" + filepath.Join(t.TempDir(), "cleanup.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	adapter := retention.NewStoreCleanupAdapter(st, cfg, nil, zerolog.Nop())
	w := cleanup.New(cleanup.Config{
		WorkSource: adapter, ResultSink: adapter,
		AllowedRoots: []string{base},
		Logger:       zerolog.Nop(),
	})
	return st, cfg, adapter, w, base
}

func TestCleanupWorker_RemovesMissingRetriesAndRejectsEscapes(t *testing.T) {
	ctx := context.Background()
	st, _, _, w, base := newCleanupTest(t)
	target := filepath.Join(base, "run-1")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	intent, _, err := st.CleanupIntents().Insert(ctx, &store.CleanupIntentRecord{
		DedupeKey: "working_root:r1", Kind: store.CleanupKindWorkingRoot,
		StationID: "s", TaskID: "t1", RunID: "r1", TargetPath: target,
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w.Tick(ctx); err != nil || n != 1 {
		t.Fatalf("tick n=%d err=%v", n, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target remains: %v", err)
	}
	got, _ := st.CleanupIntents().Get(ctx, intent.IntentID)
	if got.State != store.CleanupIntentCompleted {
		t.Fatalf("intent = %+v", got)
	}

	// Missing target succeeds even after an earlier failed attempt.
	intent2, _, err := st.CleanupIntents().Insert(ctx, &store.CleanupIntentRecord{
		DedupeKey: "working_root:r2", Kind: store.CleanupKindWorkingRoot,
		StationID: "s", TaskID: "t2", RunID: "r2", TargetPath: filepath.Join(base, "already-gone"),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, att, err := st.ClaimNextCleanupIntent(ctx, time.Now().UTC(), time.Minute, "tok-fail")
	if err != nil || claimed == nil {
		t.Fatalf("claim: %v %v %v", claimed, att, err)
	}
	if claimed.IntentID != intent2.IntentID {
		t.Fatalf("claimed wrong intent")
	}
	if err := st.CompleteCleanupIntent(ctx, store.CleanupCompletion{
		IntentID: claimed.IntentID, AttemptID: att.AttemptID, ClaimToken: "tok-fail",
		FailureStage: "execute", FailureReason: "simulated previous failure",
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := w.Tick(ctx); err != nil || n != 1 {
		t.Fatalf("missing retry tick n=%d err=%v", n, err)
	}
	got2, _ := st.CleanupIntents().Get(ctx, intent2.IntentID)
	if got2.State != store.CleanupIntentCompleted {
		t.Fatalf("missing target intent = %+v", got2)
	}
	var outcomes []string
	rows, err := st.DB().Query(`SELECT COALESCE(outcome,'') FROM cleanup_attempts WHERE intent_id = ? ORDER BY attempt_no`, intent2.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var o string
		_ = rows.Scan(&o)
		outcomes = append(outcomes, o)
	}
	rows.Close()
	if len(outcomes) != 2 || outcomes[1] != "already_absent" {
		t.Fatalf("outcomes = %v", outcomes)
	}

	// Escaping target is rejected and left untouched.
	outsideDir := t.TempDir()
	victim := filepath.Join(outsideDir, "victim")
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	escapeInt, _, err := st.CleanupIntents().Insert(ctx, &store.CleanupIntentRecord{
		DedupeKey: "working_root:r3", Kind: store.CleanupKindWorkingRoot,
		StationID: "s", TaskID: "t3", RunID: "r3", TargetPath: victim,
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w.Tick(ctx); err != nil || n != 1 {
		t.Fatalf("escape tick n=%d err=%v", n, err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("escaping target was deleted: %v", err)
	}
	got3, _ := st.CleanupIntents().Get(ctx, escapeInt.IntentID)
	if got3.State != store.CleanupIntentPending || got3.LastError == "" {
		t.Fatalf("escape intent = %+v", got3)
	}
}

func TestCleanupWorker_RecoversStaleClaim(t *testing.T) {
	ctx := context.Background()
	st, cfg, adapter, w, base := newCleanupTest(t)
	target := filepath.Join(base, "stale")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	intent, _, err := st.CleanupIntents().Insert(ctx, &store.CleanupIntentRecord{
		DedupeKey: "working_root:stale", Kind: store.CleanupKindWorkingRoot,
		StationID: "s", TaskID: "t", RunID: "r", TargetPath: target,
	})
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-time.Hour)
	claimed, att, err := st.ClaimNextCleanupIntent(ctx, old, time.Minute, "old-worker")
	if err != nil || claimed == nil {
		t.Fatalf("stale claim: %v %v %v", claimed, att, err)
	}
	_ = cfg
	_ = adapter
	if n, err := w.Tick(ctx); err != nil || n != 1 {
		t.Fatalf("tick after stale claim n=%d err=%v", n, err)
	}
	got, _ := st.CleanupIntents().Get(ctx, intent.IntentID)
	if got.State != store.CleanupIntentCompleted || got.Attempts != 2 {
		t.Fatalf("recovered intent = %+v", got)
	}
	var state string
	err = st.DB().QueryRow(`SELECT state FROM cleanup_attempts WHERE attempt_id = ?`, att.AttemptID).Scan(&state)
	if err != nil || state != store.CleanupAttemptFailed {
		t.Fatalf("old attempt state=%q err=%v", state, err)
	}
	_ = errors.Is
}
