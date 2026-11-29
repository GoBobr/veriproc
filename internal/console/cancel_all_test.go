package console

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// postStationCancelAll issues the cancel-all request for the station.
func postStationCancelAll(t *testing.T, gw *Gateway, stationID, body string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("")
	}
	req := authedRequest(http.MethodPost, "/api/console/instances/vp1/stations/"+stationID+"/cancel-all", "operatortok", rd)
	req.Header.Set("Content-Type", "application/json")
	gw.Router(nil).ServeHTTP(rr, req)
	return rr
}

func stationRun(runID, taskID, state string, retry int, stationID string) map[string]any {
	return map[string]any{
		"run_id": runID, "task_id": taskID, "state": state,
		"retry_index": retry, "station_id": stationID,
	}
}

func TestHandleStationCancelAll_MixedStates(t *testing.T) {
	fake := &fakeUpstream{statefulCancel: true, runs: map[string]map[string]any{}}
	fake.mu.Lock()
	fake.runs["run-a"] = stationRun("run-a", "t1", "running", 0, "map-1c")
	fake.runs["run-b"] = stationRun("run-b", "t2", "queued", 1, "map-1c")
	fake.runs["run-c"] = stationRun("run-c", "t3", "complete", 2, "map-1c")
	fake.runs["run-d"] = stationRun("run-d", "t9", "running", 0, "other-station")
	fake.mu.Unlock()
	gw, _ := newTestGateway(t, fake)

	rr := postStationCancelAll(t, gw, "map-1c", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	for _, want := range []string{`"cancelled":2`, `"skipped":1`, `"failed":0`} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %s: %s", want, body)
		}
	}
	if fake.cancelCalls != 2 {
		t.Errorf("cancelCalls = %d, want 2", fake.cancelCalls)
	}
	// running/queued cancelled; complete untouched; other station untouched
	if s := fake.runs["run-a"]["state"]; s != "cancelled" {
		t.Errorf("run-a state = %v", s)
	}
	if s := fake.runs["run-b"]["state"]; s != "cancelled" {
		t.Errorf("run-b state = %v", s)
	}
	if s := fake.runs["run-c"]["state"]; s != "complete" {
		t.Errorf("run-c state = %v, want complete (skipped)", s)
	}
	if s := fake.runs["run-d"]["state"]; s != "running" {
		t.Errorf("run-d state = %v, want running (other station)", s)
	}
	// pause state never modified
	if len(fake.pauseCalls) != 0 || len(fake.unpauseCalls) != 0 {
		t.Errorf("pause=%v unpause=%v, want no pause changes", fake.pauseCalls, fake.unpauseCalls)
	}
}

func TestHandleStationCancelAll_PerRunFailureAnd409Skip(t *testing.T) {
	fake := &fakeUpstream{runs: map[string]map[string]any{}, cancelScript: map[string]error{
		"run-b": &UpstreamError{Status: 409, Body: "already terminal"},
		"run-c": &UpstreamError{Status: 500, Body: "boom"},
	}}
	fake.mu.Lock()
	fake.runs["run-a"] = stationRun("run-a", "t1", "running", 0, "s1")
	fake.runs["run-b"] = stationRun("run-b", "t2", "running", 0, "s1")
	fake.runs["run-c"] = stationRun("run-c", "t3", "running", 0, "s1")
	fake.mu.Unlock()
	gw, _ := newTestGateway(t, fake)

	rr := postStationCancelAll(t, gw, "s1", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	for _, want := range []string{`"cancelled":1`, `"skipped":1`, `"failed":1`} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %s: %s", want, body)
		}
	}
	if !strings.Contains(body, "already terminal") {
		t.Errorf("409 skip reason missing: %s", body)
	}
	if !strings.Contains(body, "boom") {
		t.Errorf("failure reason missing: %s", body)
	}
}

func TestHandleStationCancelAll_NothingRunning(t *testing.T) {
	fake := &fakeUpstream{}
	gw, _ := newTestGateway(t, fake)

	rr := postStationCancelAll(t, gw, "map-1c", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"cancelled":0`) {
		t.Errorf("body = %s", rr.Body.String())
	}
	if fake.cancelCalls != 0 {
		t.Errorf("cancelCalls = %d, want 0", fake.cancelCalls)
	}
}

func TestHandleStationCancelAll_ViewerForbiddenAndReasonPassthrough(t *testing.T) {
	fake := &fakeUpstream{
		runs: map[string]map[string]any{
			"run-a": stationRun("run-a", "t1", "running", 0, "s1"),
		},
	}
	gw, _ := newTestGateway(t, fake)

	rr := httptest.NewRecorder()
	req := authedRequest(http.MethodPost, "/api/console/instances/vp1/stations/s1/cancel-all", "viewertok", nil)
	gw.Router(nil).ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("viewer status = %d, want 403", rr.Code)
	}

	rr = postStationCancelAll(t, gw, "s1", `{"reason":"all wrong"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rr.Code, rr.Body.String())
	}
	if fake.lastCancelReason == nil || fake.lastCancelReason["reason"] != "all wrong" {
		t.Errorf("reason not passed through: %+v", fake.lastCancelReason)
	}
}

func TestHandleStationCancelAll_UnknownInstance(t *testing.T) {
	fake := &fakeUpstream{}
	gw, _ := newTestGateway(t, fake)
	rr := httptest.NewRecorder()
	req := authedRequest(http.MethodPost, "/api/console/instances/nope/stations/s1/cancel-all", "operatortok", nil)
	gw.Router(nil).ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rr.Code)
	}
}
