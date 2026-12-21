package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gobobr/veriproc/internal/store"
)

func TestAPI_TaskTriggerProvenance(t *testing.T) {
	srv, st := newAPI(t)
	ctx := context.Background()

	// Manual task submission has no trigger provenance in the wire response.
	resp, body := postJSON(t, srv, "/api/v1/tasks", validBody(), nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("manual submit status = %d, body=%s", resp.StatusCode, body)
	}
	var manual struct {
		Task map[string]any `json:"task"`
	}
	if err := json.Unmarshal(body, &manual); err != nil {
		t.Fatalf("decode manual: %v", err)
	}
	if _, ok := manual.Task["trigger_id"]; ok {
		t.Fatalf("manual task has trigger_id: %v", manual.Task)
	}
	if _, ok := manual.Task["scheduled_slot"]; ok {
		t.Fatalf("manual task has scheduled_slot: %v", manual.Task)
	}

	// Trigger-created task exposes trigger provenance in summary/detail.
	slot := time.Date(2026, 12, 21, 16, 0, 10, 0, time.UTC)
	triggered := &store.TaskRecord{
		TaskID:               "SCENE-L2-20261221T160010-abcdef",
		SchemaVersion:        "veriproc.task/v1",
		DestinationStationID: "SCENE-L2",
		WindowStart:          slot.Add(-10 * time.Second),
		WindowEnd:            slot,
		Force:                true,
		RoutingContent:       json.RawMessage(`{}`),
		RoutingContentHash:   "sha256:x",
		SubmissionOrigin:     "client",
		State:                "accepted",
		TriggerID:            "tick",
		ScheduledSlot:        sql.NullTime{Time: slot, Valid: true},
	}
	if err := st.Tasks().Insert(ctx, triggered); err != nil {
		t.Fatalf("insert triggered task: %v", err)
	}

	for _, path := range []string{"/api/v1/tasks/" + triggered.TaskID} {
		r, err := srv.Client().Get(srv.URL + path)
		if err != nil {
			t.Fatalf("get %s: %v", path, err)
		}
		out := readAll(t, r)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("get %s status = %d, body=%s", path, r.StatusCode, out)
		}
		var got map[string]any
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("decode get: %v", err)
		}
		if got["trigger_id"] != "tick" {
			t.Fatalf("trigger_id = %v, want tick", got["trigger_id"])
		}
		if got["scheduled_slot"] != "2026-12-21T16:00:10Z" {
			t.Fatalf("scheduled_slot = %v", got["scheduled_slot"])
		}
	}

	// List representation also carries provenance.
	r, err := srv.Client().Get(srv.URL + "/api/v1/tasks?limit=10")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	out := readAll(t, r)
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	found := false
	for _, item := range list.Items {
		if item["task_id"] == triggered.TaskID {
			found = true
			if item["trigger_id"] != "tick" {
				t.Fatalf("listed trigger_id = %v", item["trigger_id"])
			}
		}
	}
	if !found {
		t.Fatalf("triggered task not in list: %s", out)
	}
}
