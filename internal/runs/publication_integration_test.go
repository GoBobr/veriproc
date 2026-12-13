package runs_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gobobr/veriproc/internal/publication"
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

// prepareFinalizingOutputs is the multi-output counterpart of
// prepareFinalizingPublication for publication-log tests.
func prepareFinalizingOutputs(t *testing.T, ctx context.Context, f *fixture, stationID string, files map[string]string) *store.RunRecord {
	t.Helper()
	submitted, err := f.tasks.Submit(ctx, tasks.SubmitInput{
		Destination: tasks.Destination{StationID: stationID},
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
	for name, payload := range files {
		if err := os.WriteFile(filepath.Join(outDir, name), []byte(payload), 0o644); err != nil {
			t.Fatal(err)
		}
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

func readPublicationLog(t *testing.T, run *store.RunRecord) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(run.WorkingRoot, "logs", "publication.log"))
	if err != nil {
		t.Fatalf("read publication.log: %v", err)
	}
	return string(body)
}

func publicationLogLines(t *testing.T, run *store.RunRecord) []string {
	t.Helper()
	body := strings.TrimSpace(readPublicationLog(t, run))
	if body == "" {
		return nil
	}
	return strings.Split(body, "\n")
}

func mustPublicationID(t *testing.T, ctx context.Context, f *fixture, runID string) string {
	t.Helper()
	pubs, err := f.st.Publications().ListByRun(ctx, runID)
	if err != nil || len(pubs) != 1 {
		t.Fatalf("publications = %d, err=%v", len(pubs), err)
	}
	return pubs[0].PublicationID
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

func TestPublication_LogRecordsAllOutputsTargetModeAndResult(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWithSpecs(t, stations.Spec{
		StationID: "SCENE-L2", StationName: "SCE_2",
		ContentHash: "sha256:publication-log-multi", SchemaVersion: "veriproc.station/v1",
		Outputs: []stations.OutputDefinition{
			{
				Name: "result.json", FileType: "RESULT", Required: true,
				Publish: &stations.OutputPublish{
					RollingArchive: "hot", Mode: "copy", OnExisting: store.OnExistingVerify,
				},
			},
			{
				Name: "preview.dat", FileType: "PREVIEW", Required: true,
				Publish: &stations.OutputPublish{
					RollingArchive: "hot", Mode: "hardlink", OnExisting: store.OnExistingSkip,
				},
			},
		},
	})
	run := prepareFinalizingOutputs(t, ctx, f, "SCENE-L2", map[string]string{
		"result.json": `{"run":1}`,
		"preview.dat": "preview",
	})
	pub := newTestPublisher(f.runs, map[string]string{"hot": f.archiveDir})
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatalf("publisher tick: %v", err)
	}

	lines := publicationLogLines(t, run)
	if len(lines) != 2 {
		t.Fatalf("publication.log lines = %d, want 2:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	log := strings.Join(lines, "\n")
	for _, want := range []string{
		"run=" + run.RunID,
		"task=" + run.TaskID,
		"retry=0",
		`output="result.json"`,
		`output="preview.dat"`,
		"archive=hot",
		"target_dir=" + strconv.Quote(f.archiveDir),
		"target=" + strconv.Quote(filepath.Join(f.archiveDir, "result.json")),
		"target=" + strconv.Quote(filepath.Join(f.archiveDir, "preview.dat")),
		"mode=copy",
		"mode=hardlink",
		"on_existing=verify",
		"on_existing=skip",
		"state=published",
		"verification=verified",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("publication.log missing %q:\n%s", want, log)
		}
	}
	for _, line := range lines {
		if strings.Contains(line, `output="result.json"`) && !strings.Contains(line, "mode=copy") {
			t.Errorf("result mode missing from line: %s", line)
		}
		if strings.Contains(line, `output="preview.dat"`) && !strings.Contains(line, "mode=hardlink") {
			t.Errorf("preview mode missing from line: %s", line)
		}
	}

	// The log is a separate logical artifact with current size metadata.
	arts, err := f.st.Artifacts().ListByRun(ctx, run.RunID, "log")
	if err != nil {
		t.Fatalf("list artifacts: %v", err)
	}
	logPath := filepath.Join(run.WorkingRoot, "logs", "publication.log")
	var found *store.ArtifactRecord
	for _, art := range arts {
		if art.FileType == "PUBLICATION_LOG" {
			found = art
			break
		}
	}
	if found == nil {
		t.Fatalf("publication log artifact missing from log artifacts: %#v", arts)
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if found.Path != logPath || found.Size != info.Size() || found.Size == 0 {
		t.Errorf("publication log artifact = path %q size %d, want path %q size %d",
			found.Path, found.Size, logPath, info.Size())
	}

	// Processor stdout/stderr must not be used for publication events.
	for _, name := range []string{"run_out.log", "run_err.log"} {
		body, err := os.ReadFile(filepath.Join(run.WorkingRoot, "logs", name))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "publication=") {
			t.Errorf("%s contains publication events:\n%s", name, body)
		}
	}
}

func TestPublication_LogDuplicateResultDoesNotDuplicateLine(t *testing.T) {
	ctx := context.Background()
	f, _ := publicationFixture(t, store.OnExistingVerify)
	run := prepareFinalizingPublication(t, ctx, f, `{"run":1}`)
	adapter := runs.NewPublicationWorkerAdapter(f.runs)
	assignment, err := adapter.Next(ctx)
	if err != nil || assignment == nil {
		t.Fatalf("next assignment = %#v, err=%v", assignment, err)
	}
	assignment.Target = filepath.Join(f.archiveDir, assignment.TargetPath)
	result := publication.Execute(ctx, *assignment, adapter)
	if !result.Success {
		t.Fatalf("execute result = %#v", result)
	}
	if err := adapter.Submit(ctx, result); err != nil {
		t.Fatalf("first submit: %v", err)
	}
	if err := adapter.Submit(ctx, result); err != nil {
		t.Fatalf("duplicate submit: %v", err)
	}
	lines := publicationLogLines(t, run)
	if len(lines) != 1 {
		t.Fatalf("duplicate result produced %d log lines, want 1:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[0], "attempt=1") || !strings.Contains(lines[0], "state=published") {
		t.Fatalf("unexpected publication.log line: %s", lines[0])
	}
}

func TestPublication_LogIncludesRecoveredInterruptedAttempt(t *testing.T) {
	ctx := context.Background()
	f, _ := publicationFixture(t, store.OnExistingVerify)
	run := prepareFinalizingPublication(t, ctx, f, `{"run":1}`)
	pubs, err := f.st.Publications().ListByRun(ctx, run.RunID)
	if err != nil || len(pubs) != 1 {
		t.Fatalf("publications = %#v, err=%v", pubs, err)
	}
	at := time.Now().UTC()
	_, won, err := f.st.Publications().Claim(ctx, store.ClaimRequest{
		PublicationID: pubs[0].PublicationID,
		AttemptID:     "attempt-interrupted",
		ClaimToken:    "token-interrupted",
		At:            at,
	})
	if err != nil || !won {
		t.Fatalf("claim = won %v err=%v", won, err)
	}
	recovered, err := f.runs.RecoverPublicationClaims(ctx, at)
	if err != nil || recovered != 1 {
		t.Fatalf("recovered = %d, err=%v", recovered, err)
	}
	lines := publicationLogLines(t, run)
	if len(lines) != 1 {
		t.Fatalf("recovery log lines = %d, want 1:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for _, want := range []string{
		"attempt=1", "state=failed", "verification=abandoned",
		`failure_stage="recovery"`, `failure_reason="publication worker stopped before reporting an outcome"`,
		"target_dir=" + strconv.Quote(f.archiveDir),
	} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("recovery log line missing %q: %s", want, lines[0])
		}
	}
	// Recovery is one-shot; repeated calls must not duplicate the line.
	if recovered, err := f.runs.RecoverPublicationClaims(ctx, at); err != nil || recovered != 0 {
		t.Fatalf("second recovery = %d, %v; want 0", recovered, err)
	}
	if lines := publicationLogLines(t, run); len(lines) != 1 {
		t.Fatalf("second recovery duplicated log lines:\n%s", strings.Join(lines, "\n"))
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
	if blocked.State != "failed" || blocked.FinalizationStage != "publication" || blocked.FailureStage != "publication" {
		t.Fatalf("blocked run = state %q stage %q failure_stage %q reason=%q",
			blocked.State, blocked.FinalizationStage, blocked.FailureStage, blocked.FailureReason)
	}
	if !strings.Contains(blocked.FailureReason, "verify") || !strings.Contains(blocked.FailureReason, "existing target") {
		t.Errorf("run failure reason = %q, want publication verification detail", blocked.FailureReason)
	}
	blockedTask, _ := f.st.Tasks().Get(ctx, second.TaskID)
	if blockedTask.State != "failed" || !strings.Contains(blockedTask.FailureSummary, "publication failed") {
		t.Fatalf("blocked task = state %q failure_summary %q", blockedTask.State, blockedTask.FailureSummary)
	}
	failedLines := publicationLogLines(t, second)
	if len(failedLines) != 1 {
		t.Fatalf("failed publication log lines = %d, want 1:\n%s", len(failedLines), strings.Join(failedLines, "\n"))
	}
	for _, want := range []string{
		"attempt=1", `output="result.json"`, "mode=copy",
		"target_dir=" + strconv.Quote(f.archiveDir),
		"target=" + strconv.Quote(filepath.Join(f.archiveDir, "result.json")),
		"state=failed", "verification=mismatch", "failure_stage=",
	} {
		if !strings.Contains(failedLines[0], want) {
			t.Errorf("failed publication log line missing %q: %s", want, failedLines[0])
		}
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
	if out.Run == nil || out.Run.State != "finalizing" || out.Run.FinalizationStage != "publication" {
		t.Fatalf("republished run = %#v, want same run reopened to finalizing/publication", out.Run)
	}
	reopenedTask, _ := f.st.Tasks().Get(ctx, second.TaskID)
	if reopenedTask.State != "running" {
		t.Fatalf("task after republish enqueue = %q, want running", reopenedTask.State)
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
	if done.State != "complete" || done.FinalizationStage != "complete" || done.FailureStage != "" || done.FailureReason != "" {
		t.Fatalf("repaired run = state %q stage %q failure %q reason %q", done.State, done.FinalizationStage, done.FailureStage, done.FailureReason)
	}
	doneTask, _ := f.st.Tasks().Get(ctx, second.TaskID)
	if doneTask.State != "completed" || doneTask.FailureSummary != "" {
		t.Fatalf("repaired task = state %q failure_summary %q", doneTask.State, doneTask.FailureSummary)
	}
	retryLines := publicationLogLines(t, second)
	if len(retryLines) != 2 {
		t.Fatalf("retry publication log lines = %d, want 2:\n%s", len(retryLines), strings.Join(retryLines, "\n"))
	}
	if !strings.Contains(retryLines[0], "attempt=1") || !strings.Contains(retryLines[0], "state=failed") {
		t.Errorf("first attempt line was not preserved: %s", retryLines[0])
	}
	for _, want := range []string{
		"attempt=2", "on_existing=overwrite", "state=published", "verification=verified",
	} {
		if !strings.Contains(retryLines[1], want) {
			t.Errorf("retry publication log line missing %q: %s", want, retryLines[1])
		}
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
	skipLines := publicationLogLines(t, second)
	if len(skipLines) != 2 {
		t.Fatalf("skip publication log lines = %d, want 2:\n%s", len(skipLines), strings.Join(skipLines, "\n"))
	}
	last := skipLines[len(skipLines)-1]
	for _, want := range []string{"attempt=2", "on_existing=skip", "state=published", "verification=skipped_existing"} {
		if !strings.Contains(last, want) {
			t.Errorf("skip publication log line missing %q: %s", want, last)
		}
	}
}

func TestPublication_FailedPublicationIsTerminalAndReopensSameRun(t *testing.T) {
	ctx := context.Background()
	f, _ := publicationFixture(t, store.OnExistingVerify)
	_ = prepareFinalizingPublication(t, ctx, f, "first")
	pub := newTestPublisher(f.runs, map[string]string{"hot": f.archiveDir})
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}

	second := prepareFinalizingPublication(t, ctx, f, "other")
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	failed, _ := f.st.Runs().Get(ctx, second.RunID)
	if failed.State != "failed" || failed.FinalizationStage != "publication" || failed.FailureStage != "publication" {
		t.Fatalf("failed run = state %q stage %q failure_stage %q", failed.State, failed.FinalizationStage, failed.FailureStage)
	}
	if !strings.Contains(failed.FailureReason, "existing target") {
		t.Fatalf("failure reason = %q", failed.FailureReason)
	}
	failedTask, _ := f.st.Tasks().Get(ctx, second.TaskID)
	if failedTask.State != "failed" || failedTask.FailureSummary != failed.FailureReason {
		t.Fatalf("failed task = state %q summary %q, run reason %q", failedTask.State, failedTask.FailureSummary, failed.FailureReason)
	}
	// The failed publication is not active work: ordinary dispatcher passes
	// must not retry it or move the run/task out of the terminal failure.
	for i := 0; i < 3; i++ {
		if _, err := f.dispatch.Tick(ctx); err != nil {
			t.Fatalf("dispatcher tick: %v", err)
		}
	}
	afterTicks, _ := f.st.Runs().Get(ctx, second.RunID)
	if afterTicks.State != "failed" {
		t.Fatalf("dispatcher revived publication-failed run: %q", afterTicks.State)
	}
	attemptsBefore, _ := f.st.Publications().ListAttempts(ctx, mustPublicationID(t, ctx, f, second.RunID))
	if len(attemptsBefore) != 1 {
		t.Fatalf("dispatcher repeated failed publication: attempts = %d", len(attemptsBefore))
	}
	beforeRuns, _ := f.st.Runs().List(ctx, store.RunListFilter{TaskID: second.TaskID})
	beforeJobs, _ := f.st.Jobs().ListByRun(ctx, second.RunID)

	// A plain verify retry is accepted, reopens the same run, and fails again.
	out, err := f.runs.Republish(ctx, second.RunID, runs.RepublishRequest{
		Actor: "test-operator", Reason: "retry verification",
	})
	if err != nil {
		t.Fatalf("republish: %v", err)
	}
	if out.Run == nil || out.Run.RunID != second.RunID || out.Run.State != "finalizing" {
		t.Fatalf("reopened run = %#v", out.Run)
	}
	reopenedTask, _ := f.st.Tasks().Get(ctx, second.TaskID)
	if reopenedTask.State != "running" {
		t.Fatalf("task after accepted republish = %q, want running", reopenedTask.State)
	}
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	failedAgain, _ := f.st.Runs().Get(ctx, second.RunID)
	if failedAgain.State != "failed" || failedAgain.FailureStage != "publication" || failedAgain.FailureReason == "" {
		t.Fatalf("second failure = state %q failure_stage %q reason %q", failedAgain.State, failedAgain.FailureStage, failedAgain.FailureReason)
	}
	failedAgainTask, _ := f.st.Tasks().Get(ctx, second.TaskID)
	if failedAgainTask.State != "failed" {
		t.Fatalf("task after repeated failure = %q", failedAgainTask.State)
	}
	afterRuns, _ := f.st.Runs().List(ctx, store.RunListFilter{TaskID: second.TaskID})
	afterJobs, _ := f.st.Jobs().ListByRun(ctx, second.RunID)
	if len(afterRuns.Items) != len(beforeRuns.Items) || len(afterJobs) != len(beforeJobs) {
		t.Fatalf("republish allocated execution work: runs %d/%d jobs %d/%d",
			len(beforeRuns.Items), len(afterRuns.Items), len(beforeJobs), len(afterJobs))
	}
}

func TestPublication_RepublishDoesNotReopenExecutionFailure(t *testing.T) {
	ctx := context.Background()
	f, _ := publicationFixture(t, store.OnExistingVerify)
	run := prepareFinalizingPublication(t, ctx, f, "payload")
	now := time.Now().UTC()
	if err := f.st.Runs().SetFailureStage(ctx, run.RunID, "execution"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.Runs().MarkFailed(ctx, run.RunID, "executor exploded", now); err != nil {
		t.Fatal(err)
	}
	if err := f.st.Tasks().SetState(ctx, run.TaskID, "failed", "executor exploded"); err != nil {
		t.Fatal(err)
	}
	pubs, _ := f.st.Publications().ListByRun(ctx, run.RunID)
	out, err := f.runs.Republish(ctx, run.RunID, runs.RepublishRequest{
		PublicationIDs: []string{pubs[0].PublicationID},
		OnExisting:     store.OnExistingOverwrite,
		Actor:          "test-operator",
	})
	if err != nil {
		t.Fatalf("archive-only republish should enqueue: %v", err)
	}
	if out.Run == nil || out.Run.State != "failed" || out.Run.FailureStage != "execution" || out.Run.FailureReason != "executor exploded" {
		t.Fatalf("execution failure was revived: %#v", out.Run)
	}
	task, _ := f.st.Tasks().Get(ctx, run.TaskID)
	if task.State != "failed" || task.FailureSummary != "executor exploded" {
		t.Fatalf("execution-failed task changed: state %q summary %q", task.State, task.FailureSummary)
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
