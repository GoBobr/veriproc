package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/publisher"
	runspkg "github.com/gobobr/veriproc/internal/runs"
	"github.com/gobobr/veriproc/internal/store"
)

func TestAPI_Republish_AcceptedEnqueuesWithoutNewRunAndWorkerCompletes(t *testing.T) {
	a := newRunAPI(t)
	taskID := a.submitOne(t)
	a.tickN(t, 6)
	ctx := context.Background()
	tk, _ := a.st.Tasks().Get(ctx, taskID)
	runID := tk.LatestRunID
	if runID == "" {
		t.Fatal("no run")
	}
	arts, _ := a.st.Artifacts().ListByRun(ctx, runID, "")
	if len(arts) == 0 {
		t.Fatal("expected a validated log artifact")
	}
	art := arts[0]
	stale := filepath.Join(a.archiveDir, "pub", "stale.txt")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	pub := &store.PublicationRecord{
		PublicationID:   "pub-republish-1",
		ArtifactID:      art.ArtifactID,
		ProducingRunID:  runID,
		ArchiveID:       "primary",
		TargetPath:      "pub/stale.txt",
		PublicationMode: "copy",
		OnExisting:      store.OnExistingVerify,
	}
	if err := a.st.Publications().Insert(ctx, pub); err != nil {
		t.Fatalf("insert publication: %v", err)
	}
	beforeRuns, _ := a.st.Runs().List(ctx, store.RunListFilter{TaskID: taskID})
	beforeTasks, _ := a.st.Tasks().List(ctx, store.ListFilter{Limit: 100})
	beforeJobs, _ := a.st.Jobs().ListByRun(ctx, runID)

	resp, raw := postJSON(t, a.srv, "/api/v1/runs/"+runID+"/republish", map[string]any{
		"publication_ids": []string{pub.PublicationID},
		"on_existing":     "overwrite",
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", resp.StatusCode, raw)
	}
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	if body["accepted"] != true {
		t.Fatalf("accepted missing: %v", body)
	}
	entries, _ := body["publications"].([]any)
	if len(entries) != 1 {
		t.Fatalf("publications = %v", body["publications"])
	}
	entry := entries[0].(map[string]any)
	if entry["state"] != store.PublicationStatePending {
		t.Errorf("state = %v, want pending", entry["state"])
	}
	if entry["on_existing"] != store.OnExistingOverwrite {
		t.Errorf("on_existing = %v, want overwrite", entry["on_existing"])
	}
	afterRuns, _ := a.st.Runs().List(ctx, store.RunListFilter{TaskID: taskID})
	afterTasks, _ := a.st.Tasks().List(ctx, store.ListFilter{Limit: 100})
	afterJobs, _ := a.st.Jobs().ListByRun(ctx, runID)
	if len(afterRuns.Items) != len(beforeRuns.Items) || len(afterTasks.Items) != len(beforeTasks.Items) || len(afterJobs) != len(beforeJobs) {
		t.Fatalf("republish allocated work: runs %d/%d tasks %d/%d jobs %d/%d",
			len(beforeRuns.Items), len(afterRuns.Items), len(beforeTasks.Items), len(afterTasks.Items), len(beforeJobs), len(afterJobs))
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("enqueue must not move target: %v", err)
	}

	adapter := runspkg.NewPublicationWorkerAdapter(a.runs)
	worker := publisher.New(publisher.Config{
		Archives:     map[string]string{"primary": a.archiveDir},
		Logger:       zerolog.New(testWriter{t}),
		WorkSource:   adapter,
		ResultSink:   adapter,
		Checkpointer: adapter,
	})
	if _, err := worker.Tick(ctx); err != nil {
		t.Fatalf("worker tick: %v", err)
	}
	got, err := a.st.Publications().Get(ctx, pub.PublicationID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PublicationState != store.PublicationStatePublished {
		t.Fatalf("publication state = %s, reason=%s", got.PublicationState, got.FailureReason)
	}
	sourceBytes, _ := os.ReadFile(art.Path)
	targetBytes, _ := os.ReadFile(stale)
	if string(targetBytes) != string(sourceBytes) {
		t.Fatalf("target bytes not replaced: got %q want %q", targetBytes, sourceBytes)
	}
	resp, bodyMap := getJSONMap(t, a.srv, "/api/v1/runs/"+runID+"/artifacts")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artifacts status %d: %v", resp.StatusCode, bodyMap)
	}
	items, _ := bodyMap["items"].([]any)
	var summary map[string]any
	for _, item := range items {
		m := item.(map[string]any)
		if m["artifact_id"] == art.ArtifactID {
			summary, _ = m["publication_summary"].(map[string]any)
		}
	}
	if summary == nil {
		t.Fatalf("publication summary missing for %s", art.ArtifactID)
	}
	pentries, _ := summary["publications"].([]any)
	if len(pentries) != 1 {
		t.Fatalf("publications = %v", summary["publications"])
	}
	pw := pentries[0].(map[string]any)
	if pw["on_existing"] != store.OnExistingOverwrite || pw["verification_outcome"] != "verified" {
		t.Errorf("publication wire = %v", pw)
	}
	if pw["attempt_count"].(float64) < 1 {
		t.Errorf("attempt_count = %v", pw["attempt_count"])
	}
	attempt, _ := pw["latest_attempt"].(map[string]any)
	if attempt == nil || attempt["attempt_id"] == "" {
		t.Fatalf("latest_attempt missing: %v", pw)
	}
	if attempt["new_target_metadata"] == nil {
		t.Errorf("replacement metadata missing: %v", attempt)
	}

	// Repeated enqueue is idempotent: no new logical publication or run.
	resp, raw = postJSON(t, a.srv, "/api/v1/runs/"+runID+"/republish", map[string]any{
		"publication_ids": []string{pub.PublicationID},
		"on_existing":     "overwrite",
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("repeat status = %d body=%s", resp.StatusCode, raw)
	}
	again, _ := a.st.Publications().ListByRun(ctx, runID)
	if len(again) != 1 {
		t.Fatalf("logical publications = %d, want 1", len(again))
	}
}

func TestAPI_PublicationFailureIsTerminalForRunAndTask(t *testing.T) {
	a := newRunAPI(t)
	taskID := a.submitOne(t)
	ctx := context.Background()
	run, err := a.runs.PrepareRun(ctx, taskID)
	if err != nil {
		t.Fatalf("prepare run: %v", err)
	}
	reason := "publication failed at verify for XTC: existing target cannot be verified"
	if err := a.st.Runs().SetFinalizationStage(ctx, run.RunID, "publication"); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Runs().SetFailureStage(ctx, run.RunID, "publication"); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Runs().MarkFailed(ctx, run.RunID, reason, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := a.st.Tasks().SetState(ctx, taskID, "failed", reason); err != nil {
		t.Fatal(err)
	}

	resp, body := getJSONMap(t, a.srv, "/api/v1/runs/"+run.RunID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("run status = %d body=%v", resp.StatusCode, body)
	}
	if body["state"] != "failed" || body["internal_state"] != "failed" ||
		body["finalization_stage"] != "publication" || body["failure_stage"] != "publication" ||
		body["failure_reason"] != reason {
		t.Fatalf("run body = %v", body)
	}
	resp, taskBody := getJSONMap(t, a.srv, "/api/v1/tasks/"+taskID)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("task status = %d body=%v", resp.StatusCode, taskBody)
	}
	if taskBody["state"] != "failed" || taskBody["failure_summary"] != reason {
		t.Fatalf("task body = %v", taskBody)
	}
}

func TestAPI_Republish_RejectsUnknownAndNoValidatedOutputs(t *testing.T) {
	a := newRunAPI(t)
	taskID := a.submitOne(t)
	a.tickN(t, 6)
	ctx := context.Background()
	tk, _ := a.st.Tasks().Get(ctx, taskID)
	runID := tk.LatestRunID

	resp, raw := postJSON(t, a.srv, "/api/v1/runs/"+runID+"/republish", map[string]any{
		"publication_ids": []string{"pub-does-not-exist"},
	}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown id status = %d body=%s", resp.StatusCode, raw)
	}
	resp, raw = postJSON(t, a.srv, "/api/v1/runs/"+runID+"/republish", map[string]any{}, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("no outputs status = %d body=%s", resp.StatusCode, raw)
	}
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(string(p))
	return len(p), nil
}

func TestAPI_Republish_ViewerDenied(t *testing.T) {
	a := newProfileAPI(t, "alice:reader:reader-token\nbob:operator:operator-token\n", false)
	resp, _ := doReq(t, http.MethodPost, a.srv.URL+"/api/v1/runs/any-run/republish", a.readerTok)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer status = %d, want 403", resp.StatusCode)
	}
}
