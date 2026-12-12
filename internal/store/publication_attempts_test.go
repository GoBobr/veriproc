package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

type publicationFixture struct {
	store      *Store
	runID      string
	pubID      string
	artifactID string
}

func newPublicationFixture(t *testing.T) publicationFixture {
	t.Helper()
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.DB().ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec fixture: %v", err)
		}
	}
	exec(`INSERT INTO station_revisions (revision_id, station_id, station_name, content_hash, schema_version, effective_at, created_at)
	      VALUES ('rev-1', 'station-a', 'Station A', 'hash-1', 'v1', ?, ?)`, now, now)
	exec(`INSERT INTO tasks (task_id, schema_version, destination_station_id, window_start, window_end, routing_content, routing_content_hash, submission_origin, state, created_at)
	      VALUES ('task-1', 'v1', 'station-a', ?, ?, '{}', 'hash', 'client', 'accepted', ?)`, now, now, now)
	exec(`INSERT INTO runs (run_id, task_id, station_revision_id, retry_index, working_root, state, canonicality, created_at)
	      VALUES ('run-1', 'task-1', 'rev-1', 0, '/work/run-1', 'finalizing', 'pending', ?)`, now)
	exec(`INSERT INTO artifacts (artifact_id, producing_run_id, logical_type, object_kind, file_type, path, size, created_at)
	      VALUES ('art-1', 'run-1', 'output', 'regular_file', 'CSM', '/work/run-1/output/a.nc', 42, ?)`, now)
	pub := &PublicationRecord{
		PublicationID:    "pub-1",
		ArtifactID:       "art-1",
		ProducingRunID:   "run-1",
		ArchiveID:        "hot",
		TargetPath:       "a.nc",
		ObjectKind:       ObjectKindRegularFile,
		PublicationMode:  "copy",
		PublicationState: PublicationStatePending,
		OnExisting:       OnExistingVerify,
		Size:             42,
		CreatedAt:        now,
	}
	if err := s.Publications().Insert(ctx, pub); err != nil {
		t.Fatalf("insert publication: %v", err)
	}
	return publicationFixture{store: s, runID: "run-1", pubID: "pub-1", artifactID: "art-1"}
}

func TestPublications_EnsureIdempotentAndConflictingIdentity(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	p := &PublicationRecord{
		PublicationID: "pub-1", ArtifactID: "art-1", ProducingRunID: "run-1",
		ArchiveID: "hot", TargetPath: "a.nc", ObjectKind: ObjectKindRegularFile,
		PublicationMode: "copy",
	}
	if err := f.store.Publications().Ensure(ctx, p); err != nil {
		t.Fatalf("ensure same intent: %v", err)
	}
	conflict := &PublicationRecord{
		PublicationID: "pub-2", ArtifactID: "art-1", ProducingRunID: "run-1",
		ArchiveID: "hot", TargetPath: "a.nc", ObjectKind: ObjectKindRegularFile,
		PublicationMode: "copy",
	}
	if err := f.store.Publications().Ensure(ctx, conflict); !errors.Is(err, ErrConflict) {
		t.Fatalf("ensure conflicting target error = %v, want ErrConflict", err)
	}
}

func TestPublicationAttempts_ClaimCompleteAndRetry(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	repo := f.store.Publications()
	at := time.Date(2026, 12, 11, 10, 1, 0, 0, time.UTC)

	attempt, won, err := repo.Claim(ctx, ClaimRequest{PublicationID: f.pubID, ClaimToken: "token-1", AttemptID: "attempt-1", Actor: "alice", At: at})
	if err != nil || !won {
		t.Fatalf("first claim = won %v err %v", won, err)
	}
	if attempt.AttemptNumber != 1 {
		t.Fatalf("attempt number = %d, want 1", attempt.AttemptNumber)
	}
	if _, won, err := repo.Claim(ctx, ClaimRequest{PublicationID: f.pubID, ClaimToken: "token-2", At: at}); err != nil || won {
		t.Fatalf("competing claim = won %v err %v, want false/nil", won, err)
	}
	parent, err := repo.Get(ctx, f.pubID)
	if err != nil {
		t.Fatal(err)
	}
	if parent.PublicationState != PublicationStatePublishing || parent.AttemptCount != 1 {
		t.Fatalf("parent = state %q attempts %d", parent.PublicationState, parent.AttemptCount)
	}
	if err := repo.RecordStagedIdentity(ctx, "attempt-1", "wrong", `{"inode":1}`); !errors.Is(err, ErrPublicationClaimMismatch) {
		t.Fatalf("wrong checkpoint token error = %v", err)
	}
	if err := repo.RecordStagedIdentity(ctx, "attempt-1", "token-1", `{"inode":1}`); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if err := repo.CompleteAttempt(ctx, CompletionRequest{
		AttemptID: "attempt-1", ClaimToken: "wrong", Success: true, At: at,
	}); !errors.Is(err, ErrPublicationClaimMismatch) {
		t.Fatalf("wrong completion token error = %v", err)
	}
	completion := CompletionRequest{
		AttemptID: "attempt-1", ClaimToken: "token-1", Success: true,
		VerificationOutcome: "verified", TargetIdentity: `{"inode":1}`, At: at,
	}
	if err := repo.CompleteAttempt(ctx, completion); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if err := repo.CompleteAttempt(ctx, completion); err != nil {
		t.Fatalf("duplicate complete: %v", err)
	}
	parent, _ = repo.Get(ctx, f.pubID)
	if parent.PublicationState != PublicationStatePublished || parent.VerificationOutcome != "verified" || !parent.PublishedAt.Valid {
		t.Fatalf("completed parent = state %q outcome %q published_at %v", parent.PublicationState, parent.VerificationOutcome, parent.PublishedAt)
	}
	attempts, err := repo.ListAttempts(ctx, f.pubID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts = %d, err %v", len(attempts), err)
	}
	if attempts[0].State != AttemptStateSucceeded || attempts[0].StagingIdentity != `{"inode":1}` {
		t.Fatalf("attempt = %+v", attempts[0])
	}

	queued, err := repo.EnqueueRetry(ctx, EnqueueRetryRequest{PublicationID: f.pubID, OnExisting: OnExistingOverwrite, Actor: "bob", Reason: "repair", At: at})
	if err != nil {
		t.Fatalf("enqueue retry: %v", err)
	}
	if queued.PublicationState != PublicationStatePending || queued.OnExisting != OnExistingOverwrite || queued.RequestedBy != "bob" {
		t.Fatalf("queued = %+v", queued)
	}
	second, won, err := repo.Claim(ctx, ClaimRequest{PublicationID: f.pubID, ClaimToken: "token-3", AttemptID: "attempt-2", At: at})
	if err != nil || !won || second.AttemptNumber != 2 {
		t.Fatalf("second generation claim = %+v won %v err %v", second, won, err)
	}
	if err := repo.FailAttempt(ctx, "attempt-2", "token-3", "execute", "disk full", at); err != nil {
		t.Fatalf("fail attempt: %v", err)
	}
	parent, _ = repo.Get(ctx, f.pubID)
	if parent.PublicationState != PublicationStateFailed || parent.FailureStage != "execute" || parent.FailureReason != "disk full" {
		t.Fatalf("failed parent = %+v", parent)
	}
	if _, err := repo.EnqueueRetry(ctx, EnqueueRetryRequest{PublicationID: f.pubID, At: at}); err != nil {
		t.Fatalf("enqueue failed publication: %v", err)
	}
	parent, _ = repo.Get(ctx, f.pubID)
	if parent.PublicationState != PublicationStatePending {
		t.Fatalf("state after retry = %q", parent.PublicationState)
	}
	// Last failure detail remains available until a later terminal outcome.
	if parent.FailureReason != "disk full" {
		t.Fatalf("failure reason was not retained: %q", parent.FailureReason)
	}
}

func TestPublicationAttempts_CompleteReportsActualTransition(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	repo := f.store.Publications()
	at := time.Date(2026, 12, 11, 10, 2, 30, 0, time.UTC)
	attempt, won, err := repo.Claim(ctx, ClaimRequest{
		PublicationID: f.pubID, AttemptID: "attempt-transition", ClaimToken: "token-transition", At: at,
	})
	if err != nil || !won {
		t.Fatalf("claim = won %v err %v", won, err)
	}
	req := CompletionRequest{
		AttemptID: attempt.AttemptID, ClaimToken: attempt.ClaimToken,
		Success: true, VerificationOutcome: "verified", At: at,
	}
	transitioned, err := repo.CompleteAttemptWithTransition(ctx, req)
	if err != nil {
		t.Fatalf("first complete: %v", err)
	}
	if !transitioned {
		t.Fatal("first completion did not report a transition")
	}
	transitioned, err = repo.CompleteAttemptWithTransition(ctx, req)
	if err != nil {
		t.Fatalf("duplicate complete: %v", err)
	}
	if transitioned {
		t.Fatal("duplicate completion must report no transition")
	}
}

func TestPublicationAttempts_SkipCompletesWithoutTargetMutation(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	repo := f.store.Publications()
	at := time.Date(2026, 12, 11, 10, 2, 0, 0, time.UTC)
	if _, err := repo.EnqueueRetry(ctx, EnqueueRetryRequest{PublicationID: f.pubID, OnExisting: OnExistingSkip, Actor: "alice", At: at}); err != nil {
		t.Fatal(err)
	}
	attempt, won, err := repo.Claim(ctx, ClaimRequest{PublicationID: f.pubID, AttemptID: "attempt-skip", ClaimToken: "token-skip", At: at})
	if err != nil || !won {
		t.Fatalf("claim = %v %v", won, err)
	}
	if attempt.OnExisting != OnExistingSkip {
		t.Fatalf("attempt policy = %q", attempt.OnExisting)
	}
	if err := repo.CompleteAttempt(ctx, CompletionRequest{
		AttemptID: "attempt-skip", ClaimToken: "token-skip", Success: true,
		VerificationOutcome: "skipped_existing", PreviousTargetMetadata: `{"size":99}`, At: at,
	}); err != nil {
		t.Fatal(err)
	}
	parent, _ := repo.Get(ctx, f.pubID)
	if parent.PublicationState != PublicationStatePublished || parent.VerificationOutcome != "skipped_existing" || parent.PreviousTargetMetadata != `{"size":99}` {
		t.Fatalf("skip parent = %+v", parent)
	}
}

func TestPublicationAttempts_RecoverStaleClaims(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	repo := f.store.Publications()
	at := time.Date(2026, 12, 11, 10, 3, 0, 0, time.UTC)
	if _, won, err := repo.Claim(ctx, ClaimRequest{PublicationID: f.pubID, AttemptID: "attempt-stale", ClaimToken: "token-stale", At: at}); err != nil || !won {
		t.Fatalf("claim = %v %v", won, err)
	}
	claims, err := repo.RecoverStaleClaimDetails(ctx, at)
	if err != nil || len(claims) != 1 {
		t.Fatalf("recover claims = %#v, %v", claims, err)
	}
	if claims[0].PublicationID != f.pubID || claims[0].AttemptID != "attempt-stale" || claims[0].AttemptNumber != 1 || claims[0].OnExisting != OnExistingVerify {
		t.Fatalf("recovered claim = %+v", claims[0])
	}
	if n, err := repo.RecoverStaleClaims(ctx, at); err != nil || n != 0 {
		t.Fatalf("second recovery = %d, %v; want no repeated terminalization", n, err)
	}
	parent, _ := repo.Get(ctx, f.pubID)
	if parent.PublicationState != PublicationStatePending || parent.FailureStage != "recovery" {
		t.Fatalf("recovered parent = %+v", parent)
	}
	if err := repo.CompleteAttempt(ctx, CompletionRequest{AttemptID: "attempt-stale", ClaimToken: "token-stale", Success: true, At: at}); err != nil {
		t.Fatalf("duplicate/late result should be harmless: %v", err)
	}
	parent, _ = repo.Get(ctx, f.pubID)
	if parent.PublicationState != PublicationStatePending {
		t.Fatalf("late result changed recovered publication to %q", parent.PublicationState)
	}
}

func TestRunFinalizationAndFailureStages(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	if err := f.store.Runs().SetFinalizationStage(ctx, f.runID, "publication"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Runs().SetFailureStage(ctx, f.runID, "publication"); err != nil {
		t.Fatal(err)
	}
	run, err := f.store.Runs().Get(ctx, f.runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.FinalizationStage != "publication" || run.FailureStage != "publication" {
		t.Fatalf("stages = %q/%q", run.FinalizationStage, run.FailureStage)
	}
	at := time.Date(2026, 12, 11, 10, 4, 0, 0, time.UTC)
	if err := f.store.Runs().MarkComplete(ctx, f.runID, "canonical", at); err != nil {
		t.Fatal(err)
	}
	run, _ = f.store.Runs().Get(ctx, f.runID)
	if run.State != "complete" || run.FinalizationStage != "complete" || run.FailureStage != "" {
		t.Fatalf("completed run = state %q finalization %q failure %q", run.State, run.FinalizationStage, run.FailureStage)
	}
}
