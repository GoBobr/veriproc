package runs_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gobobr/veriproc/internal/runs"
	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/tasks"
)

func publicationFixture(t *testing.T, onExisting string) (*fixture, string) {
	t.Helper()
	f := newFixtureWithSpecs(t, stations.Spec{
		StationID:     "SCENE-L2",
		StationName:   "SCE_2",
		ContentHash:   "sha256:publication-it",
		SchemaVersion: "veriproc.station/v1",
		Outputs: []stations.OutputDefinition{{
			Name: "result.json", FileType: "RESULT", Required: true,
			Publish: &stations.OutputPublish{RollingArchive: "hot", Mode: "copy", OnExisting: onExisting},
		}},
	})
	return f, "SCENE-L2"
}

// prepareFinalizingPublication drives a run to finalizing with output bytes in
// its working root, then runs finalization only far enough to persist the
// publication intent. No archive target is created by this helper.
func prepareFinalizingPublication(t *testing.T, ctx context.Context, f *fixture, payload string) *store.RunRecord {
	t.Helper()
	submitted, err := f.tasks.Submit(ctx, tasks.SubmitInput{
		Destination: tasks.Destination{StationID: "SCENE-L2"},
		Window: tasks.Window{
			Start: time.Date(2025, 7, 3, 11, 15, 0, 0, time.UTC),
			End:   time.Date(2025, 7, 3, 11, 30, 0, 0, time.UTC),
		},
		Force: true,
	})
	if err != nil {
		t.Fatalf("submit task: %v", err)
	}
	run, err := f.runs.PrepareRun(ctx, submitted.Task.TaskID)
	if err != nil {
		t.Fatalf("prepare run: %v", err)
	}
	outDir := filepath.Join(run.WorkingRoot, "output")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "result.json"), []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := f.st.Runs().MarkDispatched(ctx, run.RunID, now); err != nil {
		t.Fatal(err)
	}
	if err := f.st.Runs().MarkRunning(ctx, run.RunID, now); err != nil {
		t.Fatal(err)
	}
	if err := f.st.Runs().MarkReadyForFinalization(ctx, run.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.runs.Finalize(ctx, run.RunID); !errors.Is(err, runs.ErrPublicationPending) {
		t.Fatalf("finalize error = %v, want ErrPublicationPending", err)
	}
	return run
}

func TestPublication_FinalizePersistsIntentWithoutCopyAndWorkerCompletes(t *testing.T) {
	ctx := context.Background()
	f, _ := publicationFixture(t, store.OnExistingVerify)
	run := prepareFinalizingPublication(t, ctx, f, `{"run":1}`)

	pubs, err := f.st.Publications().ListByRun(ctx, run.RunID)
	if err != nil || len(pubs) != 1 {
		t.Fatalf("publications = %#v, err=%v", pubs, err)
	}
	if pubs[0].PublicationState != store.PublicationStatePending {
		t.Fatalf("publication state = %q", pubs[0].PublicationState)
	}
	target := filepath.Join(f.archiveDir, "result.json")
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("finalization created archive target: %v", err)
	}
	blocked, _ := f.st.Runs().Get(ctx, run.RunID)
	if blocked.State != "finalizing" || blocked.FinalizationStage != "publication" {
		t.Fatalf("run = state %q stage %q", blocked.State, blocked.FinalizationStage)
	}
	// A second finalization must use the persisted stage rather than duplicate
	// output artifacts or re-run validation.
	if _, err := f.runs.Finalize(ctx, run.RunID); !errors.Is(err, runs.ErrPublicationPending) {
		t.Fatalf("second finalize = %v, want pending", err)
	}
	arts, _ := f.st.Artifacts().ListByRun(ctx, run.RunID, "output")
	if len(arts) != 1 {
		t.Fatalf("validated output artifacts = %d, want 1", len(arts))
	}

	pub := newTestPublisher(f.runs, map[string]string{"hot": f.archiveDir})
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatalf("publisher tick: %v", err)
	}
	got, _ := f.st.Publications().Get(ctx, pubs[0].PublicationID)
	if got.PublicationState != store.PublicationStatePublished {
		t.Fatalf("publication state = %q reason=%q", got.PublicationState, got.FailureReason)
	}
	body, err := os.ReadFile(target)
	if err != nil || string(body) != `{"run":1}` {
		t.Fatalf("published bytes = %q err=%v", body, err)
	}
	done, _ := f.st.Runs().Get(ctx, run.RunID)
	if done.State != "complete" || done.FinalizationStage != "complete" || done.FailureStage != "" {
		t.Fatalf("run after worker = state %q stage %q failure_stage %q", done.State, done.FinalizationStage, done.FailureStage)
	}
}

func TestPublication_VerifyConflictAndOverwriteResumeFinalizationOnce(t *testing.T) {
	ctx := context.Background()
	f, _ := publicationFixture(t, store.OnExistingVerify)
	first := prepareFinalizingPublication(t, ctx, f, "first-long")
	pub := newTestPublisher(f.runs, map[string]string{"hot": f.archiveDir})
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}

	// Second run targets the same archive name with different bytes.
	second := prepareFinalizingPublication(t, ctx, f, "x")
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	pubs, _ := f.st.Publications().ListByRun(ctx, second.RunID)
	if len(pubs) != 1 || pubs[0].PublicationState != store.PublicationStateFailed {
		t.Fatalf("second publication = %#v", pubs)
	}
	if pubs[0].VerificationOutcome != "mismatch" {
		t.Errorf("verification outcome = %q, want mismatch", pubs[0].VerificationOutcome)
	}
	blocked, _ := f.st.Runs().Get(ctx, second.RunID)
	if blocked.State != "finalizing" || blocked.FinalizationStage != "publication" || blocked.FailureStage != "publication" {
		t.Fatalf("blocked run = state %q stage %q failure_stage %q reason=%q",
			blocked.State, blocked.FinalizationStage, blocked.FailureStage, blocked.FailureReason)
	}
	target := filepath.Join(f.archiveDir, "result.json")
	if body, _ := os.ReadFile(target); string(body) != "first-long" {
		t.Fatalf("conflicting publication changed target: %q", body)
	}
	tasksBefore, _ := f.st.Tasks().List(ctx, store.ListFilter{Limit: 100})
	runsBefore, _ := f.st.Runs().List(ctx, store.RunListFilter{TaskID: second.TaskID})

	out, err := f.runs.Republish(ctx, second.RunID, runs.RepublishRequest{
		PublicationIDs: []string{pubs[0].PublicationID},
		OnExisting:     store.OnExistingOverwrite,
		Actor:          "test-operator",
		Reason:         "repair stale target",
	})
	if err != nil {
		t.Fatalf("republish: %v", err)
	}
	if len(out.Publications) != 1 || out.Publications[0].State != store.PublicationStatePending {
		t.Fatalf("accepted = %#v", out.Publications)
	}
	if body, _ := os.ReadFile(target); string(body) != "first-long" {
		t.Fatalf("enqueue performed file movement: %q", body)
	}
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(target); string(body) != "x" {
		t.Fatalf("overwrite did not replace target: %q", body)
	}
	done, _ := f.st.Runs().Get(ctx, second.RunID)
	if done.State != "complete" || done.FinalizationStage != "complete" || done.FailureStage != "" {
		t.Fatalf("repaired run = state %q stage %q failure %q", done.State, done.FinalizationStage, done.FailureStage)
	}
	tasksAfter, _ := f.st.Tasks().List(ctx, store.ListFilter{Limit: 100})
	runsAfter, _ := f.st.Runs().List(ctx, store.RunListFilter{TaskID: second.TaskID})
	if len(tasksAfter.Items) != len(tasksBefore.Items) || len(runsAfter.Items) != len(runsBefore.Items) {
		t.Fatalf("republish created tasks/runs: tasks %d/%d runs %d/%d",
			len(tasksBefore.Items), len(tasksAfter.Items), len(runsBefore.Items), len(runsAfter.Items))
	}
	attempts, _ := f.st.Publications().ListAttempts(ctx, pubs[0].PublicationID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	latest, _ := f.st.Publications().LatestAttempt(ctx, pubs[0].PublicationID)
	if latest.VerificationOutcome != "verified" || latest.PreviousTargetMetadata == "" {
		t.Errorf("latest attempt = %#v", latest)
	}
	_ = first
}

func TestPublication_SameSizeUnverifiedAndSkipPreservesTarget(t *testing.T) {
	ctx := context.Background()
	f, _ := publicationFixture(t, store.OnExistingVerify)
	_ = prepareFinalizingPublication(t, ctx, f, "AAAA")
	pub := newTestPublisher(f.runs, map[string]string{"hot": f.archiveDir})
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}

	second := prepareFinalizingPublication(t, ctx, f, "BBBB")
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	pubs, _ := f.st.Publications().ListByRun(ctx, second.RunID)
	if len(pubs) != 1 || pubs[0].VerificationOutcome != "unverified" {
		t.Fatalf("same-size publication = %#v", pubs)
	}
	if pubs[0].PublicationState != store.PublicationStateFailed {
		t.Fatalf("same-size unverified must fail conservatively: %#v", pubs[0])
	}

	if _, err := f.runs.Republish(ctx, second.RunID, runs.RepublishRequest{
		PublicationIDs: []string{pubs[0].PublicationID},
		OnExisting:     store.OnExistingSkip,
		Actor:          "test-operator",
		Reason:         "legacy first-writer-wins",
	}); err != nil {
		t.Fatalf("republish skip: %v", err)
	}
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(f.archiveDir, "result.json")
	if body, _ := os.ReadFile(target); string(body) != "AAAA" {
		t.Fatalf("skip replaced existing target: %q", body)
	}
	got, _ := f.st.Publications().Get(ctx, pubs[0].PublicationID)
	if got.PublicationState != store.PublicationStatePublished || got.VerificationOutcome != "skipped_existing" {
		t.Fatalf("skip publication = state %q outcome %q", got.PublicationState, got.VerificationOutcome)
	}
	done, _ := f.st.Runs().Get(ctx, second.RunID)
	if done.State != "complete" {
		t.Fatalf("skip did not unblock run: %q", done.State)
	}
}

func TestPublication_RepublishValidationHasNoEffects(t *testing.T) {
	ctx := context.Background()
	f, _ := publicationFixture(t, store.OnExistingVerify)
	run := prepareFinalizingPublication(t, ctx, f, "payload")
	pubs, _ := f.st.Publications().ListByRun(ctx, run.RunID)
	validID := pubs[0].PublicationID

	if _, err := f.runs.Republish(ctx, run.RunID, runs.RepublishRequest{
		PublicationIDs: []string{validID, "pub-unknown"},
		OnExisting:     store.OnExistingOverwrite,
	}); !errors.Is(err, runs.ErrPublicationSelection) {
		t.Fatalf("unknown ID error = %v", err)
	}
	got, _ := f.st.Publications().Get(ctx, validID)
	if got.PublicationState != store.PublicationStatePending {
		t.Fatalf("invalid request changed publication: %#v", got)
	}
	if _, err := f.runs.Republish(ctx, run.RunID, runs.RepublishRequest{
		PublicationIDs: []string{validID}, Force: true, Reason: "",
	}); !errors.Is(err, runs.ErrInvalidRepublishRequest) {
		t.Fatalf("force without reason error = %v", err)
	}
	// A live claim rejects a second enqueue before effects.
	attempt, won, err := f.st.Publications().Claim(ctx, store.ClaimRequest{PublicationID: validID, At: time.Now().UTC()})
	if err != nil || !won {
		t.Fatalf("claim: won=%v err=%v", won, err)
	}
	defer f.st.Publications().FailAttempt(ctx, attempt.AttemptID, attempt.ClaimToken, "test", "cleanup", time.Now().UTC())
	if _, err := f.runs.Republish(ctx, run.RunID, runs.RepublishRequest{
		PublicationIDs: []string{validID}, OnExisting: store.OnExistingOverwrite,
	}); !errors.Is(err, runs.ErrPublicationAttemptLive) {
		t.Fatalf("live claim error = %v", err)
	}
	if got, _ := f.st.Publications().Get(ctx, validID); got.PublicationState != store.PublicationStatePublishing {
		t.Fatalf("live publication state changed: %q", got.PublicationState)
	}
}

func TestPublication_OverwriteGuardChecksDownstreamInputsAndForceAudits(t *testing.T) {
	ctx := context.Background()
	f, _ := publicationFixture(t, store.OnExistingVerify)
	producer := prepareFinalizingPublication(t, ctx, f, "original")
	pub := newTestPublisher(f.runs, map[string]string{"hot": f.archiveDir})
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	pubs, _ := f.st.Publications().ListByRun(ctx, producer.RunID)
	if len(pubs) != 1 {
		t.Fatalf("publications = %d", len(pubs))
	}
	publicationID := pubs[0].PublicationID
	target := filepath.Join(f.archiveDir, "result.json")

	// Create a downstream run which recorded the published archive object as
	// an input, then exercise the control-plane claim guard.
	submitted, err := f.tasks.Submit(ctx, tasks.SubmitInput{
		Destination: tasks.Destination{StationID: "SCENE-L2"},
		Window: tasks.Window{
			Start: time.Date(2025, 7, 3, 12, 15, 0, 0, time.UTC),
			End:   time.Date(2025, 7, 3, 12, 30, 0, 0, time.UTC),
		},
		Force: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	consumerRun, err := f.runs.PrepareRun(ctx, submitted.Task.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB().ExecContext(ctx, `DELETE FROM resolved_input_manifests WHERE run_id = ?`, consumerRun.RunID); err != nil {
		t.Fatal(err)
	}
	if err := f.st.Manifests().Insert(ctx, &store.ManifestRecord{
		ManifestID: "manifest-consumer",
		RunID:      consumerRun.RunID,
		Entries: []store.ManifestEntry{{
			EntryID:         "entry-consumer",
			ObjectKind:      store.ObjectKindRegularFile,
			FileType:        "RESULT",
			Path:            target,
			Present:         true,
			SourceArchiveID: "hot",
		}},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := f.runs.Republish(ctx, producer.RunID, runs.RepublishRequest{
		PublicationIDs: []string{publicationID},
		OnExisting:     store.OnExistingOverwrite,
		Actor:          "op-default",
	}); err != nil {
		t.Fatalf("enqueue guarded overwrite: %v", err)
	}
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.Publications().Get(ctx, publicationID)
	if got.PublicationState != store.PublicationStateFailed || got.FailureStage != "guard" {
		t.Fatalf("guarded publication = state %q stage %q reason %q",
			got.PublicationState, got.FailureStage, got.FailureReason)
	}
	if body, _ := os.ReadFile(target); string(body) != "original" {
		t.Fatalf("guarded overwrite changed target: %q", body)
	}
	blocked, _ := f.st.Publications().LatestAttempt(ctx, publicationID)
	if blocked.DownstreamRefs == "" || !strings.Contains(blocked.DownstreamRefs, consumerRun.RunID) {
		t.Errorf("guard refs = %q, want consumer %s", blocked.DownstreamRefs, consumerRun.RunID)
	}

	if _, err := f.runs.Republish(ctx, producer.RunID, runs.RepublishRequest{
		PublicationIDs: []string{publicationID},
		OnExisting:     store.OnExistingOverwrite,
		Force:          true,
		Actor:          "op-force",
		Reason:         "approved replacement of consumed product",
	}); err != nil {
		t.Fatalf("enqueue forced overwrite: %v", err)
	}
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ = f.st.Publications().Get(ctx, publicationID)
	if got.PublicationState != store.PublicationStatePublished {
		t.Fatalf("forced publication = state %q reason %q", got.PublicationState, got.FailureReason)
	}
	latest, _ := f.st.Publications().LatestAttempt(ctx, publicationID)
	if !latest.Forced || latest.Actor != "op-force" || latest.Reason == "" || !strings.Contains(latest.DownstreamRefs, consumerRun.RunID) {
		t.Errorf("forced audit = %#v", latest)
	}
}
