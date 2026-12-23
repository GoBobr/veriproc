package store

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"
)

func TestMigrate_RetentionCleanupAdditive(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "pre.db")
	s, err := Open("sqlite://" + dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	applyMigrationsThrough(t, s, "0007_schedule_triggers.sql")
	now := time.Now().UTC()
	if _, err := s.DB().ExecContext(ctx, `INSERT INTO station_revisions (revision_id, station_id, station_name, content_hash, schema_version, effective_at, created_at)
		VALUES ('rev-1','s','S','h','v1',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	body, err := fs.ReadFile(migrationsFS, "migrations/0008_retention_cleanup.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := applyOne(ctx, s.DB(), "0008_retention_cleanup.sql", string(body)); err != nil {
		t.Fatalf("apply 0008: %v", err)
	}
	for _, tbl := range []string{"cleanup_intents", "cleanup_attempts"} {
		var name string
		if err := s.DB().QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name); err != nil {
			t.Fatalf("missing %s: %v", tbl, err)
		}
	}
	var declared string
	if err := s.DB().QueryRow(`SELECT declared_retention FROM station_revisions WHERE revision_id='rev-1'`).Scan(&declared); err != nil || declared != "" {
		t.Fatalf("declared_retention = %q err=%v", declared, err)
	}
}

func TestCleanupIntentLifecycle(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	rec := &CleanupIntentRecord{
		DedupeKey: "working_root:r1", Kind: CleanupKindWorkingRoot,
		StationID: "s", TaskID: "t", RunID: "r1", TargetPath: "/tmp/base/r1",
	}
	inserted, created, err := s.CleanupIntents().Insert(ctx, rec)
	if err != nil || !created || inserted.IntentID == "" {
		t.Fatalf("insert = %+v created=%v err=%v", inserted, created, err)
	}
	// Active dedupe returns the existing intent.
	again, created, err := s.CleanupIntents().Insert(ctx, &CleanupIntentRecord{
		DedupeKey: "working_root:r1", Kind: CleanupKindWorkingRoot, TargetPath: "/tmp/base/r1",
	})
	if err != nil || created || again.IntentID != inserted.IntentID {
		t.Fatalf("dedupe = %+v created=%v err=%v", again, created, err)
	}

	intent, att, err := s.ClaimNextCleanupIntent(ctx, now, time.Minute, "tok1")
	if err != nil || intent == nil || att == nil {
		t.Fatalf("claim: intent=%+v att=%+v err=%v", intent, att, err)
	}
	if intent.State != CleanupIntentClaimed || intent.Attempts != 1 || att.AttemptNo != 1 {
		t.Fatalf("claimed intent=%+v att=%+v", intent, att)
	}
	// Failure returns intent to pending for retry.
	if err := s.CompleteCleanupIntent(ctx, CleanupCompletion{
		IntentID: intent.IntentID, AttemptID: att.AttemptID, ClaimToken: "tok1",
		FailureStage: "execute", FailureReason: "boom",
	}); err != nil {
		t.Fatal(err)
	}
	intent, err = s.CleanupIntents().Get(ctx, intent.IntentID)
	if err != nil || intent.State != CleanupIntentPending || intent.LastError != "boom" {
		t.Fatalf("after failure = %+v err=%v", intent, err)
	}
	failedAtt, _ := s.CleanupIntents().GetAttempt(ctx, att.AttemptID)
	if failedAtt.State != CleanupAttemptFailed || failedAtt.FailureReason != "boom" {
		t.Fatalf("failed attempt = %+v", failedAtt)
	}

	// Retry then recover a stale claim on restart.
	intent, att, err = s.ClaimNextCleanupIntent(ctx, now.Add(time.Second), time.Minute, "tok2")
	if err != nil || intent == nil || att.AttemptNo != 2 {
		t.Fatalf("second claim = %+v %+v err=%v", intent, att, err)
	}
	if err := s.RecoverCleanupClaims(ctx, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	intent, err = s.CleanupIntents().Get(ctx, intent.IntentID)
	if err != nil || intent.State != CleanupIntentPending {
		t.Fatalf("after recovery = %+v err=%v", intent, err)
	}
	recoveredAtt, _ := s.CleanupIntents().GetAttempt(ctx, att.AttemptID)
	if recoveredAtt.State != CleanupAttemptFailed || recoveredAtt.FailureStage != "recovery" {
		t.Fatalf("recovered attempt = %+v", recoveredAtt)
	}

	intent, att, err = s.ClaimNextCleanupIntent(ctx, now.Add(2*time.Minute+time.Second), time.Minute, "tok3")
	if err != nil || intent == nil || att.AttemptNo != 3 {
		t.Fatalf("third claim = %+v %+v err=%v", intent, att, err)
	}
	if err := s.CompleteCleanupIntent(ctx, CleanupCompletion{
		IntentID: intent.IntentID, AttemptID: att.AttemptID, ClaimToken: "tok3",
		Success: true, Outcome: "removed",
	}); err != nil {
		t.Fatal(err)
	}
	// Duplicate completion is idempotent.
	if err := s.CompleteCleanupIntent(ctx, CleanupCompletion{
		IntentID: intent.IntentID, AttemptID: att.AttemptID, ClaimToken: "tok3",
		Success: true, Outcome: "removed",
	}); err != nil {
		t.Fatal(err)
	}
	final, _ := s.CleanupIntents().Get(ctx, intent.IntentID)
	if final.State != CleanupIntentCompleted || !final.CompletedAt.Valid {
		t.Fatalf("final = %+v", final)
	}
}

func seedRetentionTask(t *testing.T, s *Store, stationID, taskID string, state string, created time.Time) {
	t.Helper()
	ctx := context.Background()
	revID := "rev-" + stationID
	if err := s.Stations().Insert(ctx, &StationRevisionRecord{
		RevisionID: revID, StationID: stationID, StationName: stationID,
		ContentHash: "hash-" + stationID, SchemaVersion: "v1",
	}); err != nil && !isConflict(err) {
		t.Fatalf("station insert: %v", err)
	}
	if err := s.Tasks().Insert(ctx, &TaskRecord{
		TaskID: taskID, SchemaVersion: "v1", DestinationStationID: stationID,
		WindowStart: created.Add(-time.Hour), WindowEnd: created,
		RoutingContent: json.RawMessage(`{}`), RoutingContentHash: "rh-" + taskID,
		SubmissionOrigin: "client", State: state, CreatedAt: created,
	}); err != nil {
		t.Fatalf("task insert: %v", err)
	}
}

func seedRetentionRun(t *testing.T, s *Store, stationID, taskID, runID, root, state string) {
	t.Helper()
	if err := s.Runs().Insert(context.Background(), &RunRecord{
		RunID: runID, TaskID: taskID, StationRevisionID: "rev-" + stationID,
		RetryIndex: 0, WorkingRoot: root, State: state, Canonicality: "canonical",
	}); err != nil {
		t.Fatalf("run insert: %v", err)
	}
}

func TestPurgeTasksForRetention_AtomicIntentAndSkipActive(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	seedRetentionTask(t, s, "fast", "old", "completed", now.Add(-48*time.Hour))
	seedRetentionRun(t, s, "fast", "old", "r-old", "/tmp/base/r-old", "complete")
	seedRetentionTask(t, s, "fast", "active", "running", now.Add(-48*time.Hour))
	seedRetentionRun(t, s, "fast", "active", "r-active", "/tmp/base/r-active", "running")
	seedRetentionTask(t, s, "fast", "child", "accepted", now.Add(-time.Hour))
	if _, err := s.DB().ExecContext(ctx, `UPDATE tasks SET parent_task_id = 'old' WHERE task_id = 'child'`); err != nil {
		t.Fatal(err)
	}

	terminal, skipped, err := s.RetentionTaskCandidates(ctx, "fast", now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(terminal) != 1 || terminal[0].TaskID != "old" {
		t.Fatalf("terminal = %+v", terminal)
	}
	if len(skipped) != 1 || skipped[0].TaskID != "active" {
		t.Fatalf("skipped = %+v", skipped)
	}

	res, err := s.PurgeTasksForRetention(ctx, []string{"old", "active", "child"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts.Tasks != 1 || res.Counts.Runs != 1 {
		t.Fatalf("counts = %+v", res.Counts)
	}
	if _, err := s.Tasks().Get(ctx, "old"); err != ErrNotFound {
		t.Fatalf("old task err = %v", err)
	}
	if _, err := s.Runs().Get(ctx, "r-old"); err != ErrNotFound {
		t.Fatalf("old run err = %v", err)
	}
	if _, err := s.Tasks().Get(ctx, "active"); err != nil {
		t.Fatalf("active task removed: %v", err)
	}
	child, err := s.Tasks().Get(ctx, "child")
	if err != nil {
		t.Fatalf("child removed: %v", err)
	}
	if child.ParentTaskID != "" {
		t.Fatalf("child parent_task_id = %q, want nullified", child.ParentTaskID)
	}
	intents, err := s.CleanupIntents().List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(intents) != 1 || intents[0].RunID != "r-old" || intents[0].TargetPath != "/tmp/base/r-old" || intents[0].StationID != "fast" {
		t.Fatalf("intents = %+v", intents)
	}
}

func TestRetentionTaskSelection_KeepLast(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-24 * time.Hour)

	seedRetentionTask(t, s, "watch", "old-a", "completed", now.Add(-120*time.Hour))
	seedRetentionTask(t, s, "watch", "old-b", "completed", now.Add(-100*time.Hour))
	seedRetentionTask(t, s, "watch", "old-c", "completed", now.Add(-80*time.Hour))
	seedRetentionTask(t, s, "watch", "old-d", "completed", now.Add(-60*time.Hour))
	seedRetentionRun(t, s, "watch", "old-d", "r-old-d", "/tmp/base/old-d", "complete")
	seedRetentionTask(t, s, "watch", "active-old", "running", now.Add(-70*time.Hour))
	seedRetentionRun(t, s, "watch", "active-old", "r-active-old", "/tmp/base/active-old", "running")
	seedRetentionTask(t, s, "watch", "young", "completed", now.Add(-time.Hour))
	seedRetentionRun(t, s, "watch", "young", "r-young", "/tmp/base/young", "complete")

	sel, err := s.RetentionTaskSelection(ctx, "watch", cutoff, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Terminal) != 3 {
		t.Fatalf("terminal = %+v, want 3 oldest expired tasks", sel.Terminal)
	}
	for _, task := range sel.Terminal {
		if task.TaskID != "old-a" && task.TaskID != "old-b" && task.TaskID != "old-c" {
			t.Fatalf("unexpected terminal task %+v", task)
		}
	}
	if len(sel.Skipped) != 1 || sel.Skipped[0].TaskID != "active-old" {
		t.Fatalf("skipped = %+v, want active-old", sel.Skipped)
	}
	if len(sel.KeptByFloor) != 1 || sel.KeptByFloor[0].TaskID != "old-d" {
		t.Fatalf("keptByFloor = %+v, want expired old-d", sel.KeptByFloor)
	}
	// Unexpired young task consumed the other floor slot and is not reported as
	// an expired keep_last skip.
	for _, task := range sel.KeptByFloor {
		if task.TaskID == "young" {
			t.Fatalf("unexpired task reported as floor skip: %+v", sel.KeptByFloor)
		}
	}

	// Deterministic task_id DESC tie-break at the same created_at.
	seedRetentionTask(t, s, "tie", "tie-a", "completed", now.Add(-48*time.Hour))
	seedRetentionTask(t, s, "tie", "tie-b", "completed", now.Add(-48*time.Hour))
	tie, err := s.RetentionTaskSelection(ctx, "tie", cutoff, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(tie.Terminal) != 1 || tie.Terminal[0].TaskID != "tie-a" {
		t.Fatalf("tie terminal = %+v, want tie-a", tie.Terminal)
	}
	if len(tie.KeptByFloor) != 1 || tie.KeptByFloor[0].TaskID != "tie-b" {
		t.Fatalf("tie keptByFloor = %+v, want tie-b", tie.KeptByFloor)
	}
}

func isConflict(err error) bool { return errors.Is(err, ErrConflict) }
