package console

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// serveDelete issues a DELETE request through the gateway router.
func serveDelete(t *testing.T, gw *Gateway, url, token string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	gw.Router(nil).ServeHTTP(rr, authedRequest(http.MethodDelete, url, token, nil))
	return rr
}

// runFor puts one resolvable run into the fake, for both resolve-by-task and
// get-by-id paths.
func runFor(fake *fakeUpstream, runID, taskID, state string, retry int) {
	run := map[string]any{"run_id": runID, "task_id": taskID, "retry_index": retry, "state": state}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.runs == nil {
		fake.runs = map[string]map[string]any{}
	}
	if fake.taskRuns == nil {
		fake.taskRuns = map[string][]map[string]any{}
	}
	fake.runs[runID] = run
	fake.taskRuns[taskID] = append(fake.taskRuns[taskID], run)
}

func TestHandleDeleteRun_RelaysTerminal(t *testing.T) {
	fake := &fakeUpstream{}
	runFor(fake, "run-t1-0", "t1", "complete", 0)
	gw, _ := newTestGateway(t, fake)

	rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t1/runs/0", "operatortok")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if len(fake.deletedRuns) != 1 || fake.deletedRuns[0].ID != "run-t1-0" || fake.deletedRuns[0].DryRun {
		t.Errorf("deletedRuns = %+v", fake.deletedRuns)
	}
	if rr.Body.Len() == 0 || !strings.Contains(rr.Body.String(), "run-t1-0") {
		t.Errorf("body does not relay report: %s", rr.Body.String())
	}
	if fake.cancelCalls != 0 {
		t.Errorf("cancelCalls = %d, want 0 for already-terminal run", fake.cancelCalls)
	}
}

func TestHandleDeleteRun_CancelThenDelete(t *testing.T) {
	fake := &fakeUpstream{statefulCancel: true}
	runFor(fake, "run-t1-0", "t1", "running", 0)
	gw, _ := newTestGateway(t, fake)

	rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t1/runs/0", "operatortok")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if fake.cancelCalls != 1 {
		t.Errorf("cancelCalls = %d, want 1", fake.cancelCalls)
	}
	if len(fake.deletedRuns) != 1 || fake.deletedRuns[0].ID != "run-t1-0" {
		t.Errorf("deletedRuns = %+v", fake.deletedRuns)
	}
	if r := fake.runs["run-t1-0"]; r["state"] != "cancelled" {
		t.Errorf("fake run state = %v, want cancelled", r["state"])
	}
}

func TestHandleDeleteRun_DryRunDoesNotDelete(t *testing.T) {
	fake := &fakeUpstream{}
	runFor(fake, "run-t1-0", "t1", "running", 0)
	gw, _ := newTestGateway(t, fake)

	rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t1/runs/0?dry_run=true", "operatortok")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if len(fake.deletedRuns) != 1 || !fake.deletedRuns[0].DryRun {
		t.Errorf("deletedRuns = %+v, want dry-run preview", fake.deletedRuns)
	}
	if fake.cancelCalls != 0 {
		t.Errorf("cancelCalls = %d, dry-run must not cancel", fake.cancelCalls)
	}
	if r := fake.runs["run-t1-0"]; r["state"] != "running" {
		t.Errorf("dry-run mutated run state to %v", r["state"])
	}
}

func TestHandleDeleteRun_AuthAndRouting(t *testing.T) {
	fake := &fakeUpstream{}
	gw, _ := newTestGateway(t, fake)

	if rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t1/runs/0", "viewertok"); rr.Code != http.StatusForbidden {
		t.Errorf("viewer status = %d, want 403", rr.Code)
	}
	if rr := serveDelete(t, gw, "/api/console/instances/nope/tasks/t1/runs/0", "operatortok"); rr.Code != http.StatusNotFound {
		t.Errorf("unknown instance status = %d, want 404", rr.Code)
	}
	if rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t1/runs/x", "operatortok"); rr.Code != http.StatusBadRequest {
		t.Errorf("bad retry_index status = %d, want 400", rr.Code)
	}
	if rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t1/runs/3", "operatortok"); rr.Code != http.StatusNotFound {
		t.Errorf("missing run status = %d, want 404", rr.Code)
	}
}

func TestHandleDeleteRun_WaitWindowExpiry(t *testing.T) {
	// statefulCancel defaults to false: the cancelled run stays "running" so
	// the bounded wait window expires and the deletion must be refused.
	fake := &fakeUpstream{}
	runFor(fake, "run-t1-0", "t1", "running", 0)
	gw, _ := newTestGateway(t, fake)
	gw.deleteWait = 50 * time.Millisecond
	gw.deletePoll = 10 * time.Millisecond

	rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t1/runs/0", "operatortok")
	if rr.Code != http.StatusConflict {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "cancellation_failed") {
		t.Errorf("error code missing: %s", rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "run-t1-0") {
		t.Errorf("error should name the stuck run: %s", rr.Body.String())
	}
	if len(fake.deletedRuns) != 0 {
		t.Errorf("deletedRuns = %+v, want none on expiry", fake.deletedRuns)
	}
}

func TestHandleDeleteRun_CancelRefused(t *testing.T) {
	fake := &fakeUpstream{cancelErr: &UpstreamError{Status: 409, Body: "station paused"}}
	runFor(fake, "run-t1-0", "t1", "running", 0)
	gw, _ := newTestGateway(t, fake)

	rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t1/runs/0", "operatortok")
	if rr.Code != http.StatusConflict {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if len(fake.deletedRuns) != 0 {
		t.Errorf("deletedRuns = %+v, want none on refusal", fake.deletedRuns)
	}
}

func TestHandleDeleteTask_CancelThenDeleteWithMixedRuns(t *testing.T) {
	fake := &fakeUpstream{statefulCancel: true, runs: map[string]map[string]any{}, taskRuns: map[string][]map[string]any{
		"t1": {
			{"run_id": "run-t1-0", "task_id": "t1", "retry_index": 0, "state": "complete"},
			{"run_id": "run-t1-1", "task_id": "t1", "retry_index": 1, "state": "running"},
		},
	}}
	runFor(fake, "run-t1-1", "t1", "running", 1)
	gw, _ := newTestGateway(t, fake)

	rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t1", "operatortok")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if fake.cancelCalls != 1 {
		t.Errorf("cancelCalls = %d, want 1 (only non-terminal run)", fake.cancelCalls)
	}
	if r := fake.runs["run-t1-1"]; r["state"] != "cancelled" {
		t.Errorf("run-t1-1 state = %v, want cancelled", r["state"])
	}
	if len(fake.deletedTasks) != 1 || fake.deletedTasks[0].ID != "t1" || fake.deletedTasks[0].DryRun {
		t.Errorf("deletedTasks = %+v", fake.deletedTasks)
	}
}

func TestHandleDeleteTask_DryRunPreview(t *testing.T) {
	fake := &fakeUpstream{}
	gw, _ := newTestGateway(t, fake)

	rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t9?dry_run=1", "operatortok")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if len(fake.deletedTasks) != 1 || !fake.deletedTasks[0].DryRun {
		t.Errorf("deletedTasks = %+v, want one dry-run", fake.deletedTasks)
	}
	if fake.cancelCalls != 0 {
		t.Errorf("cancelCalls = %d, want 0 on dry run", fake.cancelCalls)
	}
}

func TestHandleDeleteTask_ZeroRunsStillDeletes(t *testing.T) {
	fake := &fakeUpstream{}
	gw, _ := newTestGateway(t, fake)

	rr := serveDelete(t, gw, "/api/console/instances/vp1/tasks/t-empty", "operatortok")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if len(fake.deletedTasks) != 1 || fake.deletedTasks[0].ID != "t-empty" {
		t.Errorf("deletedTasks = %+v", fake.deletedTasks)
	}
}
