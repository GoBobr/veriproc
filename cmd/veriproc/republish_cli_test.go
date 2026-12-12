package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newRepublishCLIAPI(t *testing.T, onPublish func(map[string]any) (int, map[string]any)) (*httptest.Server, *int) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"items": []any{map[string]any{
			"run_id": "run-internal-001", "run_ref": "task-1/r0", "task_id": "task-1",
			"retry_index": 0, "state": "finalizing",
		}}})
	})
	posts := 0
	mux.HandleFunc("/api/v1/runs/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/republish") || r.Method != http.MethodPost {
			writeJSON(w, 404, map[string]any{"error": map[string]any{"code": "not_found", "message": "not found"}})
			return
		}
		posts++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		status, payload := onPublish(body)
		writeJSON(w, status, payload)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &posts
}

func acceptedRepublishResponse(policy string) map[string]any {
	return map[string]any{
		"run_id": "run-internal-001", "run_ref": "task-1/r0", "state": "finalizing",
		"internal_state": "finalizing", "finalization_stage": "publication",
		"failure_stage": "publication", "accepted": true,
		"publications": []any{map[string]any{
			"publication_id": "pub-1", "state": "pending", "on_existing": policy, "attempt_count": 1,
		}},
	}
}

func TestCLI_RunRepublish_RequestAndAcceptedOutput(t *testing.T) {
	var got map[string]any
	srv, posts := newRepublishCLIAPI(t, func(body map[string]any) (int, map[string]any) {
		got = body
		return http.StatusAccepted, acceptedRepublishResponse("skip")
	})
	code, out, errs := runCLI(t, srv.URL, "run", "republish", "task-1/r0",
		"--publication", "pub-1", "--publication", "pub-2",
		"--on-existing", "skip", "--reason", "operator decision")
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr=%s", code, errs)
	}
	if *posts != 1 {
		t.Fatalf("POST count = %d", *posts)
	}
	ids, _ := got["publication_ids"].([]any)
	if len(ids) != 2 || ids[0] != "pub-1" || ids[1] != "pub-2" {
		t.Errorf("publication_ids = %v", got["publication_ids"])
	}
	if got["on_existing"] != "skip" || got["reason"] != "operator decision" {
		t.Errorf("body = %v", got)
	}
	if !strings.Contains(out, `"state": "pending"`) || !strings.Contains(out, `"on_existing": "skip"`) {
		t.Errorf("accepted output must show queued state and policy: %q", out)
	}
	if strings.Contains(out, `"state": "published"`) {
		t.Errorf("accepted output must not claim completion: %q", out)
	}
}

func TestCLI_RunRepublish_OverwriteNonInteractiveRequiresYes(t *testing.T) {
	srv, posts := newRepublishCLIAPI(t, func(body map[string]any) (int, map[string]any) {
		return http.StatusAccepted, acceptedRepublishResponse("overwrite")
	})
	var stdout, stderr bytes.Buffer
	code := runWithTTYStdin([]string{"--api-url", srv.URL, "--output", "json", "run", "republish", "task-1/r0", "--on-existing", "overwrite"}, &stdout, &stderr, strings.NewReader(""), false)
	if code != ExitUsage {
		t.Fatalf("exit = %d, want usage; stderr=%s", code, stderr.String())
	}
	if *posts != 0 {
		t.Fatalf("non-interactive overwrite issued %d POSTs, want 0", *posts)
	}
	if !strings.Contains(stderr.String(), "--yes") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestCLI_RunRepublish_ConflictExit(t *testing.T) {
	srv, _ := newRepublishCLIAPI(t, func(body map[string]any) (int, map[string]any) {
		return http.StatusConflict, map[string]any{"error": map[string]any{
			"code": "invalid_state_transition", "message": "publication is already being attempted",
		}}
	})
	code, _, errs := runCLI(t, srv.URL, "run", "republish", "task-1/r0")
	if code != ExitConflict {
		t.Fatalf("exit = %d, want %d; stderr=%s", code, ExitConflict, errs)
	}
	if !strings.Contains(errs, "already being attempted") {
		t.Errorf("stderr must preserve server error: %q", errs)
	}
}

func TestCLI_RunRepublish_ForceValidation(t *testing.T) {
	srv, posts := newRepublishCLIAPI(t, func(body map[string]any) (int, map[string]any) {
		return http.StatusAccepted, acceptedRepublishResponse("overwrite")
	})
	code, _, _ := runCLI(t, srv.URL, "run", "republish", "task-1/r0", "--force", "--on-existing", "overwrite", "--yes")
	if code != ExitUsage {
		t.Fatalf("force without reason exit = %d", code)
	}
	if *posts != 0 {
		t.Fatalf("invalid force request issued %d POSTs", *posts)
	}
}
