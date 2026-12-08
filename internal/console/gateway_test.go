package console

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestUpstreamFetchSlotCap verifies the oversized-fetch rule: the upstream
// occupant cap is strictly larger than the visible slot count (floored at
// summaryFetchSlotFloor) so run-based occupants can be deduplicated to one
// box per task without crowding out other tasks.
func TestUpstreamFetchSlotCap(t *testing.T) {
	cases := []struct {
		visible int
		want    int
	}{
		{visible: 12, want: 100},
		{visible: 1, want: 100},
		{visible: 0, want: 100},  // unset → default visible count of 12
		{visible: -3, want: 100}, // invalid → default visible count of 12
		{visible: 100, want: 100},
		{visible: 150, want: 150},
	}
	for _, c := range cases {
		if got := upstreamFetchSlotCap(c.visible); got != c.want {
			t.Errorf("upstreamFetchSlotCap(%d) = %d, want %d", c.visible, got, c.want)
		}
	}
}

// TestGateway_DashboardRequestsOversizedSlotCap drives the real
// HTTPUpstreamClient through the default NewClient wiring against an
// httptest upstream that records the slot_count query parameter. It verifies
// the gateway asks for more occupants than the visible slot count and that
// retry-heavy stations render one task-centric box per task.
func TestGateway_DashboardRequestsOversizedSlotCap(t *testing.T) {
	rec := &slotCapRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/stations/summary" {
			rec.set(r.URL.Query().Get("slot_count"))
			w.Header().Set("Content-Type", "application/json")
			// Two tasks with three runs each (failed, completed, running) —
			// run-based crowding that must collapse to one box per task.
			_, _ = io.WriteString(w, `{"since":"2026-05-28T11:00:00Z","items":[`+
				`{"station_id":"s1","station_name":"S1","running_count":2,"queued_count":0,`+
				`"counts":{"success":2,"failure":2},"last_refresh":"2026-05-28T12:00:00Z","slots":[`+
				fmt.Sprintf(`{"kind":"failed","run_id":"r1","task_id":"t1","retry_index":0,"state":"failed","terminal_at":"%s"},`, nowForTest().Add(-9*time.Minute).UTC().Format(time.RFC3339Nano))+
				fmt.Sprintf(`{"kind":"completed","run_id":"r2","task_id":"t1","retry_index":1,"state":"complete","terminal_at":"%s"},`, nowForTest().Add(-10*time.Second).UTC().Format(time.RFC3339Nano))+
				`{"kind":"running","run_id":"r3","task_id":"t1","retry_index":2,"state":"running"},`+
				fmt.Sprintf(`{"kind":"failed","run_id":"r4","task_id":"t2","retry_index":0,"state":"failed","terminal_at":"%s"},`, nowForTest().Add(-8*time.Minute).UTC().Format(time.RFC3339Nano))+
				fmt.Sprintf(`{"kind":"completed","run_id":"r5","task_id":"t2","retry_index":1,"state":"complete","terminal_at":"%s"},`, nowForTest().Add(-9*time.Second).UTC().Format(time.RFC3339Nano))+
				`{"kind":"running","run_id":"r6","task_id":"t2","retry_index":2,"state":"running"}`+
				`]}`+
				`]}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)

	gw := newRelayGateway(t, writeProfile(t, testProfileText), true, "svc-service-token", srv.URL)
	view := gw.BuildInstanceDashboard(t.Context(), "vp1", nowForTest().Add(time.Hour), false)
	if view.Status != "ok" {
		t.Fatalf("dashboard status = %s, error = %s", view.Status, view.Error)
	}
	if got := rec.get(); got != fmt.Sprint(summaryFetchSlotFloor) {
		t.Errorf("upstream slot_count = %q, want %d (oversized fetch cap)", got, summaryFetchSlotFloor)
	}
	if len(view.Stations) != 1 {
		t.Fatalf("stations = %d, want 1", len(view.Stations))
	}
	boxes := 0
	for _, s := range view.Stations[0].Slots {
		if s.Kind != SlotEmpty {
			boxes++
			if s.Kind != SlotRunning {
				t.Errorf("task %s box kind = %s, want running (latest run)", s.TaskID, s.Kind)
			}
			if s.RetryIndex == nil || *s.RetryIndex != 2 {
				t.Errorf("task %s box retry_index = %v, want 2 (latest run)", s.TaskID, s.RetryIndex)
			}
		}
	}
	if boxes != 2 {
		t.Errorf("task boxes = %d, want 2 (one per task despite 6 runs)", boxes)
	}
}

type slotCapRecorder struct {
	mu       sync.Mutex
	slotCap  string
	requests int
}

func (r *slotCapRecorder) set(v string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.slotCap = v
	r.requests++
}

func (r *slotCapRecorder) get() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.slotCap
}
