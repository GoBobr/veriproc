package console

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGateway_RunArtifacts_RelaysPublicationSummary(t *testing.T) {
	fake := &fakeUpstream{
		taskRuns: map[string][]map[string]any{
			"T1": {{"run_id": "RID-0", "retry_index": 0}},
		},
		artifactResp: map[string]map[string]any{
			"RID-0": {"items": []any{map[string]any{
				"artifact_id": "A1",
				"publication_summary": map[string]any{
					"published_count": 1,
					"publications": []any{map[string]any{
						"publication_id": "P1", "on_existing": "skip", "verification_outcome": "skipped_existing",
					}},
				},
			}}},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)

	req := authedRequest(http.MethodGet, "/api/console/instances/vp1/tasks/T1/runs/0/artifacts", "viewertok", nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	var body map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &body)
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body)
	}
	summary := items[0].(map[string]any)["publication_summary"].(map[string]any)
	if summary["published_count"] != float64(1) {
		t.Errorf("summary = %v", summary)
	}

	req = authedRequest(http.MethodGet, "/api/console/instances/vp1/tasks/MISSING/runs/0/artifacts", "viewertok", nil)
	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown run status = %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestGateway_Republish_RelaysStableIdentityAndAudits(t *testing.T) {
	fake := &fakeUpstream{
		taskRuns: map[string][]map[string]any{
			"T1": {{"run_id": "RID-7", "retry_index": 2}},
		},
		republishResp: map[string]any{
			"run_id": "RID-7", "accepted": true, "finalization_stage": "publication",
			"publications": []any{map[string]any{"publication_id": "P1", "state": "pending", "on_existing": "skip"}},
		},
	}
	gw, db := newTestGateway(t, fake)
	rt := gw.Router(nil)
	before, _ := db.AuditCount(t.Context())
	req := authedRequest(http.MethodPost,
		"/api/console/instances/vp1/tasks/T1/runs/2/republish", "operatortok",
		strings.NewReader(`{"publication_ids":["P1"],"on_existing":"skip","force":false}`))
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, req)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if len(fake.republishCalls) != 1 {
		t.Fatalf("republish calls = %d", len(fake.republishCalls))
	}
	call := fake.republishCalls[0]
	if call.RunID != "RID-7" || call.Body["on_existing"] != "skip" {
		t.Errorf("call = %#v", call)
	}
	ids, _ := call.Body["publication_ids"].([]any)
	if len(ids) != 1 || ids[0] != "P1" {
		t.Errorf("relayed ids = %v", call.Body["publication_ids"])
	}
	after, _ := db.AuditCount(t.Context())
	if after != before+1 {
		t.Fatalf("audit count = %d, want %d", after, before+1)
	}
	var action, subject, status, taskID string
	var retry int
	if err := db.db.QueryRow(`SELECT action, subject, status, task_id, retry_index FROM audit_log ORDER BY rowid DESC LIMIT 1`).
		Scan(&action, &subject, &status, &taskID, &retry); err != nil {
		t.Fatal(err)
	}
	if action != "republish" || subject != "op@local" || status != "ok" || taskID != "T1" || retry != 2 {
		t.Errorf("audit = %s %s %s %s %d", action, subject, status, taskID, retry)
	}
}

func TestGateway_Republish_UpstreamFailureAndViewerDenied(t *testing.T) {
	fake := &fakeUpstream{
		taskRuns: map[string][]map[string]any{
			"T1": {{"run_id": "RID-0", "retry_index": 0}},
		},
		republishErr: &UpstreamError{Status: http.StatusConflict, Body: `{"error":{"message":"busy"}}`},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)

	req := authedRequest(http.MethodPost,
		"/api/console/instances/vp1/tasks/T1/runs/0/republish", "operatortok", strings.NewReader(`{}`))
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("upstream failure status = %d body=%s", rr.Code, rr.Body.String())
	}

	before := len(fake.republishCalls)
	req = authedRequest(http.MethodPost,
		"/api/console/instances/vp1/tasks/T1/runs/0/republish", "viewertok", strings.NewReader(`{}`))
	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("viewer status = %d body=%s", rr.Code, rr.Body.String())
	}
	if len(fake.republishCalls) != before {
		t.Fatal("viewer request reached upstream")
	}
}
