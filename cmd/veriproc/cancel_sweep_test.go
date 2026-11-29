package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// cancelSweepAPI is a minimal upstream for station-sweep CLI tests: a
// paginated run list keyed by station_id and a per-run cancel recorder.
type cancelSweepAPI struct {
	mu       sync.Mutex
	cancel   map[string]map[string]any // run_id -> decoded cancel body
	statuses map[string]int            // run_id -> cancel status override
	refused  map[string]bool           // run_id -> clean refusal (accepted=false)
	listHits int
	calls    int
	server   *httptest.Server
}

func newCancelSweepAPI(t *testing.T) *cancelSweepAPI {
	f := &cancelSweepAPI{
		cancel:   map[string]map[string]any{},
		statuses: map[string]int{},
		refused:  map[string]bool{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.listHits++
		cursor := r.URL.Query().Get("cursor")
		station := r.URL.Query().Get("station_id")
		run := func(id, taskID, state string, retry int) map[string]any {
			return map[string]any{"run_id": id, "task_id": taskID, "state": state, "retry_index": retry, "station_id": station}
		}
		var items []any
		var next string
		switch {
		case station == "map-1c" && cursor == "":
			items = append(items,
				run("run-r1", "t1", "running", 0),
				run("run-r2", "t2", "complete", 0))
			next = "page2"
		case station == "map-1c" && cursor == "page2":
			items = append(items,
				run("run-r3", "t3", "queued", 1),
				run("run-r4", "t4", "running", 0))
		case station == "empty-station":
			// all terminal
			items = append(items, run("run-q1", "t9", "failed", 0))
		case station == "bad-station" && cursor == "":
			items = append(items,
				run("run-b1", "t1", "running", 0),
				run("run-b2", "t2", "running", 0))
		}
		writeJSON(w, 200, map[string]any{"items": items, "page_size": 2, "next_cursor": next})
	})
	mux.HandleFunc("/api/v1/runs/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/runs/")
		if strings.HasSuffix(path, "/cancel") {
			id := strings.TrimSuffix(path, "/cancel")
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.cancel[id] = body
			f.calls++
			status := f.statuses[id]
			refused := f.refused[id]
			f.mu.Unlock()
			if status != 0 {
				writeJSON(w, status, map[string]any{"error": map[string]any{"code": "boom", "message": "boom"}})
				return
			}
			if refused {
				// Clean refusal: the run went terminal racing with the sweep.
				writeJSON(w, 200, map[string]any{"run_id": id, "state": "complete", "accepted": false, "cancellation_complete": false})
				return
			}
			writeJSON(w, 200, map[string]any{"run_id": id, "state": "cancelled", "accepted": true, "cancellation_complete": true})
			return
		}
		writeJSON(w, 404, map[string]any{"error": map[string]any{"code": "not_found", "message": "run not found"}})
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func TestCLI_CancelStation_SweepMixedAndPaginated(t *testing.T) {
	api := newCancelSweepAPI(t)
	code, out, errs := runCLI(t, api.server.URL, "cancel", "--yes", "--station", "map-1c", "--reason", "all wrong")
	if code != ExitOK {
		t.Fatalf("exit = %d stdout=%s stderr=%s", code, out, errs)
	}
	// run-r1, run-r3, run-r4 cancelled; run-r2 (complete) skipped.
	for _, id := range []string{"run-r1", "run-r3", "run-r4"} {
		if api.cancel[id] == nil {
			t.Errorf("%s not cancelled", id)
		} else if api.cancel[id]["reason"] != "all wrong" {
			t.Errorf("%s body = %v, reason not passed", id, api.cancel[id])
		}
	}
	if api.cancel["run-r2"] != nil {
		t.Errorf("terminal run-r2 was cancelled")
	}
	if !strings.Contains(out, "cancelled 3/3") {
		t.Errorf("summary missing: %s", out)
	}
	// both pages requested
	if api.listHits < 2 {
		t.Errorf("listHits = %d, pagination not followed", api.listHits)
	}
}

func TestCLI_CancelStation_NothingToDo(t *testing.T) {
	api := newCancelSweepAPI(t)
	code, out, _ := runCLI(t, api.server.URL, "cancel", "--yes", "--station", "empty-station")
	if code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(out, "nothing to cancel") {
		t.Errorf("out = %s", out)
	}
	if len(api.cancel) != 0 {
		t.Errorf("unexpected cancels: %v", api.cancel)
	}
}

func TestCLI_CancelStation_PerRunFailureMapsExitCode(t *testing.T) {
	api := newCancelSweepAPI(t)
	api.statuses["run-b2"] = 503 // one run fails, must not abort the sweep
	code, out, errs := runCLI(t, api.server.URL, "cancel", "--yes", "--station", "bad-station")
	if code != ExitUnavailable {
		t.Fatalf("exit = %d, want unavailable (7); out=%s errs=%s", code, out, errs)
	}
	if api.cancel["run-b1"] == nil {
		t.Errorf("run-b1 not cancelled; sweep aborted early")
	}
	if !strings.Contains(out, "cancelled 1/2") {
		t.Errorf("out = %s", out)
	}
}

func TestCLI_CancelStation_RacingTerminalReportedAsSuch(t *testing.T) {
	api := newCancelSweepAPI(t)
	api.refused["run-b2"] = true // clean refusal: terminal race
	code, out, errs := runCLI(t, api.server.URL, "cancel", "--yes", "--station", "bad-station")
	if code != ExitConflict {
		t.Fatalf("exit = %d, want conflict; out=%s errs=%s", code, out, errs)
	}
	if !strings.Contains(out, "t2/r0 (running): already terminal") {
		t.Errorf("racing-terminal outcome missing: %s", out)
	}
	// refused run is not counted as cancelled
	if !strings.Contains(out, "cancelled 1/2") {
		t.Errorf("out = %s", out)
	}
}

func TestCLI_CancelStation_NonInteractiveNeedsYes(t *testing.T) {
	api := newCancelSweepAPI(t)
	code, _, errs := runCLI(t, api.server.URL, "cancel", "--station", "map-1c")
	if code != ExitUsage {
		t.Fatalf("exit = %d, want usage (2); errs=%s", code, errs)
	}
	if len(api.cancel) != 0 {
		t.Errorf("no cancels expected before confirmation")
	}
}

// runCLIStdin runs the CLI with an explicit stdin and terminal-ness.
func runCLIStdin(t *testing.T, baseURL string, stdin string, tty bool, args ...string) (int, string, string) {
	t.Helper()
	full := append([]string{"--api-url", baseURL, "--output", "json"}, args...)
	var stdout, stderr strings.Builder
	code := runWithTTYStdin(full, &stdout, &stderr, strings.NewReader(stdin), tty)
	return code, stdout.String(), stderr.String()
}

func TestCLI_Cancel_InteractivePromptProceedsAndAborts(t *testing.T) {
	api := newFakeAPI(t)

	// Interactive stdin + "y" proceeds and issues the cancel request.
	code, out, errs := runCLIStdin(t, api.server.URL, "y\n", true, "cancel", "task-1/r0")
	if code != ExitOK {
		t.Fatalf("exit = %d out=%s errs=%s", code, out, errs)
	}
	if !strings.Contains(out, "[y/N]") {
		t.Errorf("prompt missing: %s", out)
	}
	// run-internal-001 cancel succeeds on the shared fake API.

	// Interactive stdin + "n" aborts with exit 0 and no request.
	api2 := newFakeAPI(t)
	code, out, errs = runCLIStdin(t, api2.server.URL, "n\n", true, "cancel", "task-1/r0")
	if code != ExitOK {
		t.Fatalf("decline exit = %d, want 0", code)
	}
	if !strings.Contains(errs, "aborted") {
		t.Errorf("stderr = %s", errs)
	}
	if api2.cancelHits["run-internal-001"] != 0 {
		t.Errorf("decline must not issue cancellation")
	}

	// EOF on interactive stdin also aborts.
	code, _, _ = runCLIStdin(t, api2.server.URL, "", true, "cancel", "task-1/r0")
	if code != ExitOK {
		t.Errorf("EOF exit = %d", code)
	}
	if api2.cancelHits["run-internal-001"] != 0 {
		t.Errorf("EOF must not issue cancellation")
	}
}

func TestCLI_CancelStation_InteractivePromptCarriesCount(t *testing.T) {
	api := newCancelSweepAPI(t)
	code, out, _ := runCLIStdin(t, api.server.URL, "y\n", true, "cancel", "--station", "map-1c")
	if code != ExitOK {
		t.Fatalf("exit = %d out=%s", code, out)
	}
	if !strings.Contains(out, "3 non-terminal run(s) on station map-1c") {
		t.Errorf("prompt must carry station and count: %s", out)
	}
	if api.cancel["run-r1"] == nil {
		t.Errorf("confirmed sweep did not cancel")
	}
}
