package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type retentionCLIServer struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

func newRetentionCLIServer(t *testing.T, failValidation bool) *retentionCLIServer {
	t.Helper()
	s := &retentionCLIServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/maintenance/retention", func(w http.ResponseWriter, r *http.Request) {
		if failValidation {
			writeJSON(w, 400, map[string]any{"error": map[string]any{"code": "invalid_request", "message": "bad retention request"}})
			return
		}
		var body map[string]any
		_ = decodeBody(r, &body)
		s.mu.Lock()
		s.bodies = append(s.bodies, body)
		s.mu.Unlock()
		dry, _ := body["dry_run"].(bool)
		if dry {
			writeJSON(w, 200, map[string]any{
				"dry_run": true, "tasks_removed": 1, "runs_removed": 1,
				"working_roots":   []string{"/work/r1"},
				"archive_entries": []map[string]any{{"archive_id": "ra", "path": "old.tar"}},
				"archive_kept":    []map[string]any{{"archive_id": "ra", "path": "keep.tar", "reason": "keep_last"}},
			})
			return
		}
		writeJSON(w, 200, map[string]any{
			"dry_run": false, "tasks_removed": 1, "runs_removed": 1,
			"working_roots":   []string{"/work/r1"},
			"cleanup_intents": []string{"ci-1"},
		})
	})
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

func (s *retentionCLIServer) requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.bodies...)
}

func TestCLI_RetentionDryRunAndStationFilter(t *testing.T) {
	api := newRetentionCLIServer(t, false)
	code, out, errs := runCLITable(t, api.srv.URL, "retention", "run", "--dry-run", "--station", "fast")
	if code != ExitOK {
		t.Fatalf("exit = %d stderr=%s", code, errs)
	}
	for _, want := range []string{"tasks to remove", "/work/r1", "ra", "old.tar", "archive entries kept", "keep.tar", "keep_last"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout missing %q:\n%s", want, out)
		}
	}
	reqs := api.requests()
	if len(reqs) != 1 || reqs[0]["dry_run"] != true || reqs[0]["station_id"] != "fast" {
		t.Fatalf("requests = %#v", reqs)
	}
}

func TestCLI_RetentionConfirmationAndForce(t *testing.T) {
	api := newRetentionCLIServer(t, false)
	code, out, errs := runCLITable(t, api.srv.URL, "retention", "run", "--force")
	if code != ExitOK {
		t.Fatalf("force exit = %d stderr=%s", code, errs)
	}
	if !strings.Contains(out, "tasks removed") {
		t.Fatalf("force output = %s", out)
	}
	reqs := api.requests()
	if len(reqs) != 2 || reqs[0]["dry_run"] != true || reqs[1]["dry_run"] != false {
		t.Fatalf("force requests = %#v", reqs)
	}

	api2 := newRetentionCLIServer(t, false)
	code, out, errs = runCLIStdin(t, api2.srv.URL, "n\n", true, "retention", "run")
	if code != ExitOK {
		t.Fatalf("abort exit = %d stderr=%s", code, errs)
	}
	if !strings.Contains(out, "[y/N]") {
		t.Fatalf("prompt missing: %s", out)
	}
	if !strings.Contains(errs, "aborted") {
		t.Fatalf("stderr = %s", errs)
	}
	if len(api2.requests()) != 1 {
		t.Fatalf("abort performed real request: %#v", api2.requests())
	}

	api3 := newRetentionCLIServer(t, false)
	code, _, errs = runCLIStdin(t, api3.srv.URL, "y\n", true, "retention", "run")
	if code != ExitOK {
		t.Fatalf("confirm exit = %d stderr=%s", code, errs)
	}
	reqs = api3.requests()
	if len(reqs) != 2 || reqs[1]["dry_run"] != false {
		t.Fatalf("confirm requests = %#v", reqs)
	}
}

func TestCLI_RetentionValidationError(t *testing.T) {
	api := newRetentionCLIServer(t, true)
	code, _, errs := runCLI(t, api.srv.URL, "retention", "run", "--dry-run")
	if code != ExitValidation {
		t.Fatalf("exit = %d, want %d stderr=%s", code, ExitValidation, errs)
	}
	if !strings.Contains(errs, "bad retention request") {
		t.Fatalf("stderr = %s", errs)
	}
}

func TestCLI_RetentionPreflightFailureUnavailable(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/maintenance/retention", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = decodeBody(r, &body)
		dry, _ := body["dry_run"].(bool)
		if dry {
			writeJSON(w, 200, map[string]any{"dry_run": true, "tasks_removed": 1, "runs_removed": 1})
			return
		}
		writeJSON(w, 503, map[string]any{"error": map[string]any{
			"code":    "dependency_unavailable",
			"message": "retention infrastructure preflight failed: audit log file is not writable",
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	code, _, errs := runCLITable(t, srv.URL, "retention", "run", "--force")
	if code != ExitUnavailable {
		t.Fatalf("exit = %d, want %d stderr=%s", code, ExitUnavailable, errs)
	}
	if !strings.Contains(errs, "dependency_unavailable") || !strings.Contains(errs, "preflight failed") {
		t.Fatalf("stderr = %s", errs)
	}
}

func TestCLI_RetentionRendersKeepLastSkipped(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/maintenance/retention", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"dry_run": true, "tasks_removed": 0, "runs_removed": 0,
			"skipped": []map[string]any{{"station_id": "watch", "task_id": "t-keep", "reason": "keep_last"}},
			"stations": []map[string]any{{
				"station_id": "watch", "period": "48h0m0s",
				"tasks_selected": 0, "tasks_removed": 0, "runs_removed": 0,
				"working_roots": 0, "skipped": 1,
			}},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	code, out, errs := runCLITable(t, srv.URL, "retention", "run", "--dry-run")
	if code != ExitOK {
		t.Fatalf("table exit = %d stderr=%s", code, errs)
	}
	for _, want := range []string{"skipped", "watch", "t-keep", "keep_last"} {
		if !strings.Contains(out, want) {
			t.Fatalf("table output missing %q:\n%s", want, out)
		}
	}

	code, out, errs = runCLI(t, srv.URL, "retention", "run", "--dry-run")
	if code != ExitOK {
		t.Fatalf("json exit = %d stderr=%s", code, errs)
	}
	for _, want := range []string{`"period": "48h0m0s"`, `"reason": "keep_last"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("json output missing %q:\n%s", want, out)
		}
	}
}
