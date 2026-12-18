package console

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
)

func ptrTime(t time.Time) *time.Time { return &t }

func taskOnlySlot(kind, taskID, state string) SummarySlot {
	return SummarySlot{Kind: kind, TaskID: taskID, State: state, TaskOnly: true}
}

// TestSummarySlot_RetryIndexWirePresence verifies that retry identity is
// carried by field presence, including for r0, while task-only slots omit it.
func TestSummarySlot_RetryIndexWirePresence(t *testing.T) {
	runJSON, err := json.Marshal(SummarySlot{
		Kind: "queued", TaskID: "r0", RetryIndex: 0, State: "ready",
	})
	if err != nil {
		t.Fatalf("marshal run-backed slot: %v", err)
	}
	var runWire map[string]any
	if err := json.Unmarshal(runJSON, &runWire); err != nil {
		t.Fatal(err)
	}
	if got, present := runWire["retry_index"]; !present || got != float64(0) {
		t.Fatalf("run-backed r0 retry_index = %#v (present=%v), want 0", got, present)
	}

	taskJSON, err := json.Marshal(taskOnlySlot("queued", "held", "accepted"))
	if err != nil {
		t.Fatalf("marshal task-only slot: %v", err)
	}
	var taskWire map[string]any
	if err := json.Unmarshal(taskJSON, &taskWire); err != nil {
		t.Fatal(err)
	}
	if _, present := taskWire["retry_index"]; present {
		t.Fatalf("task-only slot must omit retry_index: %s", taskJSON)
	}
	if _, present := taskWire["run_id"]; present {
		t.Fatalf("task-only slot must omit run_id: %s", taskJSON)
	}

	var realDecoded, taskDecoded SummarySlot
	if err := json.Unmarshal(runJSON, &realDecoded); err != nil {
		t.Fatal(err)
	}
	if realDecoded.TaskOnly || realDecoded.RetryIndex != 0 {
		t.Errorf("decoded real r0 = %+v, want run-backed retry 0", realDecoded)
	}
	if err := json.Unmarshal(taskJSON, &taskDecoded); err != nil {
		t.Fatal(err)
	}
	if !taskDecoded.TaskOnly || taskDecoded.RetryIndex != 0 {
		t.Errorf("decoded task-only = %+v, want TaskOnly with zero value", taskDecoded)
	}

	zero := 0
	dashJSON, err := json.Marshal(DashboardSlot{
		Kind: SlotQueued, TaskID: "r0", RetryIndex: &zero, State: "ready",
	})
	if err != nil {
		t.Fatal(err)
	}
	var dashWire map[string]any
	if err := json.Unmarshal(dashJSON, &dashWire); err != nil {
		t.Fatal(err)
	}
	if got, present := dashWire["retry_index"]; !present || got != float64(0) {
		t.Errorf("dashboard r0 retry_index = %#v (present=%v), want 0", got, present)
	}
	dashTaskJSON, err := json.Marshal(DashboardSlot{Kind: SlotQueued, TaskID: "held", State: "accepted"})
	if err != nil {
		t.Fatal(err)
	}
	dashWire = nil
	if err := json.Unmarshal(dashTaskJSON, &dashWire); err != nil {
		t.Fatal(err)
	}
	if _, present := dashWire["retry_index"]; present {
		t.Errorf("dashboard task-only slot must omit retry_index: %s", dashTaskJSON)
	}
}

func TestExpandStationRow_OrderingAndPadding(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "running", TaskID: "t1", RetryIndex: 0, State: "running"},
			{Kind: "running", TaskID: "t2", RetryIndex: 1, State: "running"},
			{Kind: "queued", TaskID: "t3", RetryIndex: 0, State: "dispatched"},
			{Kind: "completed", TaskID: "t4", RetryIndex: 0, State: "complete", TerminalAt: ptrTime(now.Add(-5 * time.Second))},
			{Kind: "failed", TaskID: "t5", RetryIndex: 0, State: "failed", TerminalAt: ptrTime(now.Add(-1 * time.Minute))},
		},
		RunningCount: 2,
		QueuedCount:  1,
		Counts:       SummaryCounts{Success: 10, Failure: 1},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	if len(row.Slots) != 12 {
		t.Fatalf("expected 12 slots, got %d", len(row.Slots))
	}
	wantOrder := []SlotKind{SlotRunning, SlotRunning, SlotQueued, SlotFailed, SlotCompleted}
	for i, want := range wantOrder {
		if row.Slots[i].Kind != want {
			t.Errorf("slot[%d] kind = %q, want %q", i, row.Slots[i].Kind, want)
		}
	}
	for i := len(wantOrder); i < 12; i++ {
		if row.Slots[i].Kind != SlotEmpty {
			t.Errorf("slot[%d] should be empty, got %q", i, row.Slots[i].Kind)
		}
	}
}

func TestExpandStationRow_StatusGroupedTaskIDDescending(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	terminal := now.Add(-5 * time.Second)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "running", TaskID: "t1", RetryIndex: 0, State: "running"},
			{Kind: "running", TaskID: "t2", RetryIndex: 0, State: "running"},
			{Kind: "queued", TaskID: "t3", RetryIndex: 0, State: "ready"},
			{Kind: "queued", TaskID: "t4", State: "accepted", TaskOnly: true},
			{Kind: "failed", TaskID: "t5", RetryIndex: 0, State: "failed", TerminalAt: &terminal},
			{Kind: "completed", TaskID: "t6", RetryIndex: 0, State: "complete", TerminalAt: &terminal},
			{Kind: "completed", TaskID: "t7", RetryIndex: 0, State: "complete", TerminalAt: &terminal},
		},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	requireTaskIDs(t, row, []string{"t2", "t1", "t4", "t3", "t5", "t7", "t6"})
}

func TestExpandStationRow_CompletedAgesOut(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "completed", TaskID: "t1", TerminalAt: ptrTime(now.Add(-31 * time.Second))},
			{Kind: "completed", TaskID: "t2", TerminalAt: ptrTime(now.Add(-1 * time.Second))},
		},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	completed := 0
	for _, s := range row.Slots {
		if s.Kind == SlotCompleted {
			completed++
			if s.TaskID != "t2" {
				t.Errorf("expected aged-out completed slot to be filtered; got t=%s", s.TaskID)
			}
		}
	}
	if completed != 1 {
		t.Errorf("expected exactly one completed slot to survive, got %d", completed)
	}
}

func TestExpandStationRow_HiddenFailedSuppressed(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "failed", TaskID: "t1", RetryIndex: 0, TerminalAt: ptrTime(now.Add(-time.Minute))},
			{Kind: "failed", TaskID: "t2", RetryIndex: 0, TerminalAt: ptrTime(now.Add(-time.Minute))},
		},
	}
	hidden := map[HiddenRunKey]struct{}{
		{InstanceID: "vp1", StationID: "STA", TaskID: "t1", RetryIndex: 0}: {},
	}
	row := ExpandStationRow(summary, hidden, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	failed := 0
	for _, s := range row.Slots {
		if s.Kind == SlotFailed {
			failed++
			if s.TaskID == "t1" {
				t.Errorf("hidden task t1 should be suppressed")
			}
		}
	}
	if failed != 1 {
		t.Errorf("expected exactly one failed slot to remain visible, got %d", failed)
	}
}

func TestExpandStationRow_Overflow(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	slots := make([]SummarySlot, 0, 15)
	for i := 0; i < 15; i++ {
		slots = append(slots, SummarySlot{Kind: "running", TaskID: fmt.Sprintf("t%02d", i), RetryIndex: 0, State: "running"})
	}
	row := ExpandStationRow(StationSummary{StationID: "STA", Slots: slots}, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	if row.Overflow != 3 {
		t.Errorf("overflow = %d, want 3", row.Overflow)
	}
	if len(row.Slots) != 12 {
		t.Fatalf("slots truncated to %d, want 12", len(row.Slots))
	}
}

// Current accepted task-only occupancy must survive a small visible cap
// even when older completed history is present.
func TestExpandStationRow_TaskOnlyQueuedPrecedesCompletedHistory(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "completed", RunID: "run-c1", TaskID: "c1", RetryIndex: 0, State: "complete", TerminalAt: ptrTime(now.Add(-5 * time.Second))},
			{Kind: "completed", RunID: "run-c2", TaskID: "c2", RetryIndex: 0, State: "complete", TerminalAt: ptrTime(now.Add(-10 * time.Second))},
			{Kind: "queued", TaskID: "held", State: "accepted", TaskOnly: true},
		},
		QueuedCount: 1,
	}
	row := ExpandStationRow(summary, nil, "vp1", 1, 30*time.Second, now, false, now.Add(-time.Hour))
	if row.Overflow != 2 {
		t.Errorf("overflow = %d, want 2", row.Overflow)
	}
	if len(row.Slots) != 1 || row.Slots[0].Kind != SlotQueued || row.Slots[0].TaskID != "held" {
		t.Fatalf("visible slot = %+v, want held task-only queued box before completed", row.Slots)
	}
	if row.Slots[0].RunID != "" || row.Slots[0].RetryIndex != nil {
		t.Errorf("task-only slot fabricated run identity: %+v", row.Slots[0])
	}
}

// A real queued run must supersede a task-only accepted occupant observed
// during the same or an adjacent refresh.
func TestExpandStationRow_RealRunSupersedesAcceptedTaskOnly(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "queued", TaskID: "t1", State: "accepted", TaskOnly: true},
			{Kind: "queued", RunID: "run-t1-r0", TaskID: "t1", RetryIndex: 0, State: "ready"},
		},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	found := 0
	for _, slot := range row.Slots {
		if slot.TaskID != "t1" {
			continue
		}
		found++
		if slot.RunID != "run-t1-r0" || slot.State != "ready" {
			t.Errorf("slot = %+v, want real queued run to supersede task-only accepted", slot)
		}
	}
	if found != 1 {
		t.Fatalf("task t1 appears %d times, want exactly one real run box", found)
	}
}

// A real run is identified by retry identity even when run_id is omitted.
// This must remain true in either observation order.
func TestExpandStationRow_RealR0WithoutRunIDSupersedesTaskOnly(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	realR0 := SummarySlot{Kind: "queued", TaskID: "t1", RetryIndex: 0, State: "ready"}
	taskOnly := taskOnlySlot("queued", "t1", "accepted")
	for _, tc := range []struct {
		name  string
		slots []SummarySlot
	}{
		{name: "task-only first", slots: []SummarySlot{taskOnly, realR0}},
		{name: "real run first", slots: []SummarySlot{realR0, taskOnly}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := ExpandStationRow(StationSummary{StationID: "STA", Slots: tc.slots}, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
			found := 0
			for _, slot := range row.Slots {
				if slot.TaskID != "t1" {
					continue
				}
				found++
				if slot.Kind != SlotQueued || slot.State != "ready" {
					t.Errorf("slot = %+v, want real queued run", slot)
				}
				if slot.RetryIndex == nil || *slot.RetryIndex != 0 {
					t.Errorf("slot retry_index = %v, want explicit r0", slot.RetryIndex)
				}
			}
			if found != 1 {
				t.Fatalf("task t1 appears %d times, want one real run box", found)
			}
		})
	}
}

// A failed task-only observation replaces a stale accepted task-only
// observation from the summary query.
func TestExpandStationRow_TaskOnlyFailedSupersedesAccepted(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "queued", TaskID: "t1", State: "accepted", TaskOnly: true},
			{Kind: "failed", TaskID: "t1", State: "failed", TaskOnly: true},
		},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	found := 0
	for _, slot := range row.Slots {
		if slot.TaskID != "t1" {
			continue
		}
		found++
		if slot.Kind != SlotFailed {
			t.Errorf("slot = %+v, want failed task-only state", slot)
		}
	}
	if found != 1 {
		t.Fatalf("task t1 appears %d times, want one deduplicated entry", found)
	}
}

func TestBuildDashboard_TaskOnlyVisibilityAndFailureEnrichment(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	acceptedSlot := taskOnlySlot("queued", "held", "accepted")

	t.Run("accepted no-run remains queued", func(t *testing.T) {
		fake := &fakeUpstream{summary: StationsSummary{Items: []StationSummary{{
			StationID: "STA", Paused: true, QueuedCount: 1, Slots: []SummarySlot{acceptedSlot},
		}}}}
		gw, _ := newTestGateway(t, fake)
		view := gw.BuildInstanceDashboard(context.Background(), "vp1", now.Add(-time.Hour), false)
		if len(view.Stations) != 1 {
			t.Fatalf("stations = %+v", view.Stations)
		}
		slots := view.Stations[0].Slots
		if len(slots) == 0 || slots[0].Kind != SlotQueued || slots[0].TaskID != "held" || slots[0].RunID != "" {
			t.Fatalf("first dashboard slot = %+v, want task-only queued occupancy", slots)
		}
	})

	t.Run("fresh runless failure supersedes stale accepted summary", func(t *testing.T) {
		fake := &fakeUpstream{
			summary: StationsSummary{Items: []StationSummary{{
				StationID: "STA", Paused: false, QueuedCount: 1, Slots: []SummarySlot{acceptedSlot},
			}}},
			taskList: []map[string]any{{
				"task_id": "held", "station_id": "STA", "state": "failed",
				"latest_retry_index": nil, "created_at": now.Add(-time.Minute).Format(time.RFC3339),
			}},
		}
		gw, _ := newTestGateway(t, fake)
		view := gw.BuildInstanceDashboard(context.Background(), "vp1", now.Add(-time.Hour), false)
		if len(view.Stations) != 1 {
			t.Fatalf("stations = %+v", view.Stations)
		}
		slots := view.Stations[0].Slots
		if len(slots) == 0 || slots[0].Kind != SlotFailed || slots[0].TaskID != "held" || slots[0].RunID != "" {
			t.Fatalf("first dashboard slot = %+v, want runless failed occupancy", slots)
		}
		if slots[0].RetryIndex != nil {
			t.Errorf("runless failure fabricated retry identity: %+v", slots[0])
		}
	})

	t.Run("real r0 without run_id suppresses stale runless failure", func(t *testing.T) {
		fake := &fakeUpstream{
			summary: StationsSummary{Items: []StationSummary{{
				StationID: "STA",
				Slots: []SummarySlot{{
					Kind: "queued", TaskID: "held", RetryIndex: 0, State: "ready",
				}},
			}}},
			taskList: []map[string]any{{
				"task_id": "held", "station_id": "STA", "state": "failed",
				"latest_retry_index": nil, "created_at": now.Add(-time.Minute).Format(time.RFC3339),
			}},
		}
		gw, _ := newTestGateway(t, fake)
		view := gw.BuildInstanceDashboard(context.Background(), "vp1", now.Add(-time.Hour), false)
		slots := view.Stations[0].Slots
		if len(slots) == 0 || slots[0].Kind != SlotQueued || slots[0].State != "ready" {
			t.Fatalf("first dashboard slot = %+v, want real run instead of injected failure", slots)
		}
		if slots[0].RetryIndex == nil || *slots[0].RetryIndex != 0 {
			t.Errorf("real r0 retry_index = %v, want explicit 0", slots[0].RetryIndex)
		}
	})
}

// TestExpandStationRow_TaskCentricDedup verifies the one-box-per-task rule:
// retries of a task do not multiply its occupancy, and the surviving box
// reflects the latest run's kind and identity.
func TestExpandStationRow_TaskCentricDedup(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			// Task t1: failed first attempt, running retry — one running box.
			{Kind: "failed", TaskID: "t1", RetryIndex: 0, State: "failed", TerminalAt: ptrTime(now.Add(-9 * time.Minute))},
			{Kind: "running", TaskID: "t1", RetryIndex: 1, State: "running"},
			// Task t2: two completed runs — one completed box for the newer run.
			{Kind: "completed", TaskID: "t2", RetryIndex: 0, State: "complete", TerminalAt: ptrTime(now.Add(-20 * time.Second))},
			{Kind: "completed", TaskID: "t2", RetryIndex: 1, State: "complete", TerminalAt: ptrTime(now.Add(-5 * time.Second))},
			// Distinct task unaffected.
			{Kind: "queued", TaskID: "t3", RetryIndex: 0, State: "ready"},
		},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))

	type occupant struct {
		taskID string
		kind   SlotKind
	}
	var got []occupant
	for _, s := range row.Slots {
		if s.Kind != SlotEmpty {
			got = append(got, occupant{s.TaskID, s.Kind})
		}
	}
	want := []occupant{
		{"t1", SlotRunning},
		{"t3", SlotQueued},
		{"t2", SlotCompleted},
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d task boxes, got %+v", len(want), got)
	}
	for i, w := range want {
		if got[i].taskID != w.taskID || got[i].kind != w.kind {
			t.Errorf("occupant[%d] = {task %s, %s}, want {task %s, %s}", i, got[i].taskID, got[i].kind, w.taskID, w.kind)
		}
	}
	// The t1 box must carry the latest run's identity (retry 1), not the failed retry.
	for _, s := range row.Slots {
		if s.TaskID == "t1" {
			if s.RetryIndex == nil || *s.RetryIndex != 1 {
				t.Errorf("t1 box retry_index = %v, want 1 (latest run)", s.RetryIndex)
			}
			if s.Kind != SlotRunning {
				t.Errorf("t1 box kind = %s, want running (latest run)", s.Kind)
			}
			break
		}
	}
}

// TestExpandStationRow_TaskCentricOverflowIsTaskBased verifies the overflow
// badge counts tasks beyond the visible slot count, not runs: a sliver of
// retried tasks must not inflate overflow.
func TestExpandStationRow_TaskCentricOverflowIsTaskBased(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	slots := make([]SummarySlot, 0, 20)
	// 10 tasks × 2 runs each = 20 run occupants.
	for i := 0; i < 10; i++ {
		slots = append(slots,
			SummarySlot{Kind: "failed", TaskID: fmt.Sprintf("t%02d", i), RetryIndex: 0, State: "failed", TerminalAt: ptrTime(now.Add(-9 * time.Minute))},
			SummarySlot{Kind: "running", TaskID: fmt.Sprintf("t%02d", i), RetryIndex: 1, State: "running"},
		)
	}
	// Visible slot count 5: expect overflow of 5 (10 tasks − 5 visible).
	row := ExpandStationRow(StationSummary{StationID: "STA", Slots: slots}, nil, "vp1", 5, 30*time.Second, now, false, now.Add(-time.Hour))
	if row.Overflow != 5 {
		t.Errorf("overflow = %d, want 5 (task-based)", row.Overflow)
	}
	// Every visible non-empty box is a running box for the latest run.
	nonEmpty := 0
	for _, s := range row.Slots {
		if s.Kind != SlotEmpty {
			nonEmpty++
			if s.Kind != SlotRunning {
				t.Errorf("task %s rendered as %s, want running (latest run)", s.TaskID, s.Kind)
			}
			if s.RetryIndex == nil || *s.RetryIndex != 1 {
				t.Errorf("task %s rendered with retry_index %v, want 1", s.TaskID, s.RetryIndex)
			}
		}
	}
	if nonEmpty != 5 {
		t.Errorf("visible non-empty boxes = %d, want 5", nonEmpty)
	}
}

// TestExpandStationRow_HiddenLatestRunHidesTask verifies that hiding the
// failed latest run of a task hides the task's box entirely — older runs of
// the same task are never shown once superseded.
func TestExpandStationRow_HiddenLatestRunHidesTask(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			// Latest run (r2) failed and hidden → task t1 disappears,
			// even though r0 and r1 exist and are not hidden.
			{Kind: "completed", TaskID: "t1", RetryIndex: 0, State: "complete", TerminalAt: ptrTime(now.Add(-2 * time.Minute))},
			{Kind: "failed", TaskID: "t1", RetryIndex: 1, State: "failed", TerminalAt: ptrTime(now.Add(-1 * time.Minute))},
			{Kind: "failed", TaskID: "t1", RetryIndex: 2, State: "failed", TerminalAt: ptrTime(now.Add(-30 * time.Second))},
			// A distinct task stays visible.
			{Kind: "failed", TaskID: "t2", RetryIndex: 0, State: "failed", TerminalAt: ptrTime(now.Add(-30 * time.Second))},
		},
	}
	hidden := map[HiddenRunKey]struct{}{
		{InstanceID: "vp1", StationID: "STA", TaskID: "t1", RetryIndex: 2}: {},
	}
	row := ExpandStationRow(summary, hidden, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	for _, s := range row.Slots {
		if s.TaskID == "t1" {
			t.Errorf("task t1 should be fully hidden when its latest run (r2) is hidden; got box %+v", s)
		}
	}
	found := false
	for _, s := range row.Slots {
		if s.TaskID == "t2" {
			found = true
		}
	}
	if !found {
		t.Errorf("task t2 should remain visible")
	}
}

// TestExpandStationRow_DedupPrefersHighestRetry verifies that when the same
// retry index appears twice (duplicate upstream occupants), the newer
// terminal time wins, and that a runless synthetic failed slot for a task
// that later gained a run is superseded by the real run.
func TestExpandStationRow_DedupPrefersHighestRetry(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			// Synthetic runless-failed slot (retry 0) injected for task t1,
			// superseded by the task's real queued run.
			{Kind: "failed", TaskID: "t1", State: "failed", TaskOnly: true},
			{Kind: "queued", TaskID: "t1", RetryIndex: 0, State: "ready", RunID: "run-t1-0"},
			// Equal retry index, different terminal times: newer wins.
			{Kind: "failed", TaskID: "t2", RetryIndex: 1, State: "failed", TerminalAt: ptrTime(now.Add(-2 * time.Minute))},
			{Kind: "failed", TaskID: "t2", RetryIndex: 1, State: "failed", TerminalAt: ptrTime(now.Add(-1 * time.Minute))},
		},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	for _, s := range row.Slots {
		switch s.TaskID {
		case "t1":
			if s.Kind != SlotQueued {
				t.Errorf("t1 box kind = %s, want queued (real run supersedes synthetic failed)", s.Kind)
			}
		case "t2":
			if s.TerminalAt == nil || !s.TerminalAt.Equal(now.Add(-1*time.Minute)) {
				t.Errorf("t2 box terminal_at should be the newer one, got %v", s.TerminalAt)
			}
		}
	}
}

func TestExpandStationRow_MixedKinds(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "running", TaskID: "r1", RetryIndex: 0},
			{Kind: "queued", TaskID: "q1", RetryIndex: 0},
			{Kind: "completed", TaskID: "c1", TerminalAt: ptrTime(now)},
			{Kind: "failed", TaskID: "f1", TerminalAt: ptrTime(now.Add(-time.Second))},
		},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour))
	if row.Slots[0].Kind != SlotRunning {
		t.Errorf("first slot must be running")
	}
	if row.Slots[1].Kind != SlotQueued {
		t.Errorf("second slot must be queued current work")
	}
	if row.Slots[2].Kind != SlotFailed {
		t.Errorf("third slot must be failed current work")
	}
	if row.Slots[3].Kind != SlotCompleted {
		t.Errorf("fourth slot must be completed history")
	}
}

// TestExpandStationRow_CompletedIntervalToggle — with the toggle on, the
// visibility timeout is ignored: completed runs whose terminal time is
// inside the since window stay visible even when far older than the
// timeout, and those before since are pruned instead.
func TestExpandStationRow_CompletedIntervalToggle(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			// Terminal 2h ago: outside the 30s timeout, inside since.
			{Kind: "completed", TaskID: "in-window", RetryIndex: 0, TerminalAt: ptrTime(now.Add(-2 * time.Hour))},
			// Terminal 3 days ago: outside both timeout and since.
			{Kind: "completed", TaskID: "before-window", RetryIndex: 0, TerminalAt: ptrTime(now.Add(-72 * time.Hour))},
		},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, true, since)
	for _, s := range row.Slots {
		if s.Kind != SlotCompleted {
			continue
		}
		if s.TaskID == "before-window" {
			t.Errorf("completed slot before since window must be pruned in interval mode")
		}
	}
	seen := false
	for _, s := range row.Slots {
		if s.Kind == SlotCompleted && s.TaskID == "in-window" {
			seen = true
		}
	}
	if !seen {
		t.Errorf("completed slot inside since window (aged past timeout) must be visible in interval mode")
	}
}

// TestExpandStationRow_CompletedIntervalToggleHiddenStillSuppressed —
// operator-acknowledged hidden completed runs stay hidden when the toggle
// is active; the toggle overrides only age-based pruning.
func TestExpandStationRow_CompletedIntervalToggleHiddenStillSuppressed(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "completed", TaskID: "ack", RetryIndex: 0, TerminalAt: ptrTime(now.Add(-2 * time.Hour))},
			{Kind: "completed", TaskID: "live", RetryIndex: 0, TerminalAt: ptrTime(now.Add(-2 * time.Hour))},
		},
	}
	hidden := map[HiddenRunKey]struct{}{
		{InstanceID: "vp1", StationID: "STA", TaskID: "ack", RetryIndex: 0}: {},
	}
	row := ExpandStationRow(summary, hidden, "vp1", 12, 30*time.Second, now, true, since)
	completed := 0
	for _, s := range row.Slots {
		if s.Kind != SlotCompleted {
			continue
		}
		completed++
		if s.TaskID == "ack" {
			t.Errorf("hidden completed run must stay suppressed in interval mode")
		}
	}
	if completed != 1 {
		t.Errorf("expected exactly one completed slot, got %d", completed)
	}
}

// TestExpandStationRow_CompletedIntervalToggleNoTerminalAt — completed
// slots without a terminal time are kept in interval mode.
func TestExpandStationRow_CompletedIntervalToggleNoTerminalAt(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	summary := StationSummary{
		StationID: "STA",
		Slots: []SummarySlot{
			{Kind: "completed", TaskID: "no-terminal", RetryIndex: 0},
		},
	}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, true, now.Add(-time.Hour))
	seen := false
	for _, s := range row.Slots {
		if s.Kind == SlotCompleted && s.TaskID == "no-terminal" {
			seen = true
		}
	}
	if !seen {
		t.Errorf("completed slot without terminal_at must be kept in interval mode")
	}
}

func nonEmptyTaskIDs(row DashboardStationRow) []string {
	ids := make([]string, 0, len(row.Slots))
	for _, slot := range row.Slots {
		if slot.Kind != SlotEmpty {
			ids = append(ids, slot.TaskID)
		}
	}
	return ids
}

func requireTaskIDs(t *testing.T, row DashboardStationRow, want []string) {
	t.Helper()
	if got := nonEmptyTaskIDs(row); !slices.Equal(got, want) {
		t.Fatalf("non-empty task order = %v, want %v (slots: %+v)", got, want, row.Slots)
	}
}

// TestSummarySlot_TaskCreatedAtRoundTrip verifies the additive timestamp
// survives the custom wire encoding without changing run/task-only identity.
func TestSummarySlot_TaskCreatedAtRoundTrip(t *testing.T) {
	created := time.Date(2026, 5, 28, 9, 30, 0, 0, time.UTC)
	runJSON, err := json.Marshal(SummarySlot{
		Kind: "running", RunID: "run-1", TaskID: "task-1", RetryIndex: 2,
		State: "running", TaskCreatedAt: &created,
	})
	if err != nil {
		t.Fatal(err)
	}
	var run SummarySlot
	if err := json.Unmarshal(runJSON, &run); err != nil {
		t.Fatal(err)
	}
	if run.TaskOnly || run.RetryIndex != 2 || run.TaskCreatedAt == nil || !run.TaskCreatedAt.Equal(created) {
		t.Fatalf("decoded run-backed slot = %+v, want retry 2 and task_created_at %s", run, created)
	}

	taskJSON, err := json.Marshal(taskOnlySlot("queued", "held", "accepted"))
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(taskJSON, &wire); err != nil {
		t.Fatal(err)
	}
	if _, present := wire["task_created_at"]; present {
		t.Fatalf("zero task_created_at must be omitted from task-only wire: %s", taskJSON)
	}
	task := taskOnlySlot("queued", "held", "accepted")
	task.TaskCreatedAt = &created
	taskJSON, err = json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	var decodedTask SummarySlot
	if err := json.Unmarshal(taskJSON, &decodedTask); err != nil {
		t.Fatal(err)
	}
	if !decodedTask.TaskOnly || decodedTask.RunID != "" || decodedTask.TaskCreatedAt == nil || !decodedTask.TaskCreatedAt.Equal(created) {
		t.Fatalf("decoded task-only slot = %+v, want task identity and timestamp %s", decodedTask, created)
	}
}

// TestExpandStationRow_TaskIDOrderIgnoresStatus verifies that task-ID order
// does not move when the same tasks change status.
func TestExpandStationRow_TaskIDOrderIgnoresStatus(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	terminal := now.Add(-time.Second)
	before := StationSummary{StationID: "STA", Slots: []SummarySlot{
		{Kind: "running", TaskID: "t2", RetryIndex: 0, State: "running"},
		{Kind: "completed", TaskID: "t1", RetryIndex: 0, State: "complete", TerminalAt: &terminal},
		{Kind: "failed", TaskID: "t4", RetryIndex: 0, State: "failed", TerminalAt: &terminal},
		{Kind: "queued", TaskID: "t3", State: "accepted", TaskOnly: true},
		{Kind: "completed", TaskID: "t5", RetryIndex: 0, State: "complete", TerminalAt: &terminal},
	}}
	after := StationSummary{StationID: "STA", Slots: []SummarySlot{
		{Kind: "queued", TaskID: "t2", RetryIndex: 0, State: "ready"},
		{Kind: "failed", TaskID: "t1", RetryIndex: 0, State: "failed", TerminalAt: &terminal},
		{Kind: "running", TaskID: "t4", RetryIndex: 0, State: "running"},
		{Kind: "completed", TaskID: "t3", RetryIndex: 0, State: "complete", TerminalAt: &terminal},
		{Kind: "queued", TaskID: "t5", RetryIndex: 0, State: "ready"},
	}}
	want := []string{"t1", "t2", "t3", "t4", "t5"}
	requireTaskIDs(t, ExpandStationRow(before, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour), TaskOrderTaskID), want)
	requireTaskIDs(t, ExpandStationRow(after, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-time.Hour), TaskOrderTaskID), want)
}

// TestExpandStationRow_CreatedAtOrderAndRetryStability verifies newest-first
// task-owned timestamps, task-ID tie-breaks, task-only sorting, and that a
// retry's later terminal time does not move its task.
func TestExpandStationRow_CreatedAtOrderAndRetryStability(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	newTask := now.Add(-time.Hour)
	middleTask := now.Add(-2 * time.Hour)
	oldTask := now.Add(-3 * time.Hour)
	recentRunTerminal := now.Add(-5 * time.Second)
	summary := StationSummary{StationID: "STA", Slots: []SummarySlot{
		{Kind: "completed", TaskID: "old-b", RetryIndex: 0, State: "complete", TaskCreatedAt: &oldTask, TerminalAt: &recentRunTerminal},
		{Kind: "completed", TaskID: "middle", RetryIndex: 0, State: "complete", TaskCreatedAt: &middleTask, TerminalAt: &recentRunTerminal},
		{Kind: "queued", TaskID: "middle", RetryIndex: 1, State: "ready", TaskCreatedAt: &middleTask, TerminalAt: &recentRunTerminal},
		{Kind: "running", TaskID: "old-a", RetryIndex: 0, State: "running", TaskCreatedAt: &oldTask},
		{Kind: "queued", TaskID: "new", State: "accepted", TaskOnly: true, TaskCreatedAt: &newTask},
	}}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-24*time.Hour), TaskOrderCreatedAt)
	requireTaskIDs(t, row, []string{"new", "middle", "old-a", "old-b"})
	count := 0
	for _, slot := range row.Slots {
		if slot.TaskID == "middle" {
			count++
			if slot.RetryIndex == nil || *slot.RetryIndex != 1 {
				t.Errorf("middle retry_index = %v, want latest retry 1", slot.RetryIndex)
			}
		}
	}
	if count != 1 {
		t.Fatalf("middle appears %d times, want one deduplicated task box", count)
	}
}

// TestExpandStationRow_CreatedAtMissingTimestampsAreDeterministic verifies
// that missing task timestamps sort last and never borrow run terminal or
// upstream-order data.
func TestExpandStationRow_CreatedAtMissingTimestampsAreDeterministic(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	timestamped := now.Add(-time.Hour)
	recentTerminal := now.Add(-time.Second)
	summary := StationSummary{StationID: "STA", Slots: []SummarySlot{
		{Kind: "failed", TaskID: "z-missing", RetryIndex: 0, State: "failed", TerminalAt: &recentTerminal},
		{Kind: "failed", TaskID: "timestamped", RetryIndex: 0, State: "failed", TaskCreatedAt: &timestamped, TerminalAt: &recentTerminal},
		{Kind: "running", TaskID: "a-missing", RetryIndex: 0, State: "running"},
	}}
	row := ExpandStationRow(summary, nil, "vp1", 12, 30*time.Second, now, false, now.Add(-24*time.Hour), TaskOrderCreatedAt)
	requireTaskIDs(t, row, []string{"timestamped", "a-missing", "z-missing"})
}

// TestExpandStationRow_OrderingModesShareVisibilityAndOverflow verifies the
// common filter/dedupe/overflow pipeline independently of the ordering mode.
func TestExpandStationRow_OrderingModesShareVisibilityAndOverflow(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	terminal := now.Add(-time.Second)
	agedTerminal := now.Add(-2 * time.Hour)
	mkSlot := func(kind, taskID string, retry int, ts time.Time) SummarySlot {
		return SummarySlot{
			Kind: kind, TaskID: taskID, RetryIndex: retry, State: kind,
			TaskCreatedAt: &ts, TerminalAt: &terminal,
		}
	}
	aged := mkSlot("completed", "t-aged", 0, now.Add(-2*time.Hour))
	aged.TerminalAt = &agedTerminal
	slots := []SummarySlot{
		mkSlot("failed", "t-hidden", 0, now.Add(-time.Minute)),
		aged,
		mkSlot("completed", "t-done", 0, now.Add(-3*time.Hour)),
		mkSlot("failed", "dup", 0, now.Add(-4*time.Hour)),
		mkSlot("running", "dup", 1, now.Add(-4*time.Hour)),
		{Kind: "queued", TaskID: "task-only", State: "accepted", TaskOnly: true, TaskCreatedAt: timePtr(now)},
	}
	for i := 0; i < 6; i++ {
		slots = append(slots, mkSlot("running", fmt.Sprintf("t%02d", i), 0, now.Add(-time.Duration(i+5)*time.Hour)))
	}
	hidden := map[HiddenRunKey]struct{}{
		{InstanceID: "vp1", StationID: "STA", TaskID: "t-hidden", RetryIndex: 0}: {},
	}
	for _, tc := range []struct {
		name       string
		order      TaskOrder
		showWindow bool
	}{
		{name: "status_grouped", order: TaskOrderStatusGrouped},
		{name: "task_id", order: TaskOrderTaskID},
		{name: "created_at", order: TaskOrderCreatedAt},
		{name: "status_grouped interval", order: TaskOrderStatusGrouped, showWindow: true},
		{name: "task_id interval", order: TaskOrderTaskID, showWindow: true},
		{name: "created_at interval", order: TaskOrderCreatedAt, showWindow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := ExpandStationRow(StationSummary{StationID: "STA", Slots: slots}, hidden, "vp1", 4, 30*time.Second, now, tc.showWindow, now.Add(-24*time.Hour), tc.order)
			ids := nonEmptyTaskIDs(row)
			if len(row.Slots) != 4 {
				t.Fatalf("slots = %d, want visible cap 4", len(row.Slots))
			}
			if slices.Contains(ids, "t-hidden") {
				t.Errorf("hidden task remained visible: %v", ids)
			}
			if !tc.showWindow && slices.Contains(ids, "t-aged") {
				t.Errorf("aged-out completed task remained visible: %v", ids)
			}
			if tc.showWindow {
				// Verify interval visibility independently of the visible
				// cap; an older completed task can sort beyond the cap in
				// status_grouped while still being retained correctly.
				full := ExpandStationRow(StationSummary{StationID: "STA", Slots: slots}, hidden, "vp1", 20, 30*time.Second, now, true, now.Add(-24*time.Hour), tc.order)
				if !slices.Contains(nonEmptyTaskIDs(full), "t-aged") {
					t.Errorf("completed-in-interval task was filtered out: %v", nonEmptyTaskIDs(full))
				}
			}
			wantOverflow := 5
			if tc.showWindow {
				wantOverflow = 6
			}
			if len(ids) > 4 {
				t.Fatalf("visible non-empty boxes = %d, want truncation to 4", len(ids))
			}
			// Overflow is total visible tasks beyond the cap, not the number
			// of non-empty boxes returned after truncation.
			if row.Overflow != wantOverflow {
				t.Errorf("overflow = %d, want %d", row.Overflow, wantOverflow)
			}
			dupCount := 0
			for _, id := range ids {
				if id == "dup" {
					dupCount++
				}
			}
			if dupCount > 1 {
				t.Errorf("duplicate retries produced %d boxes, want one", dupCount)
			}
		})
	}
}

func timePtr(t time.Time) *time.Time { return &t }

// TestExpandStationRow_TaskOnlySurvivesTruncationBySelectedMode verifies that
// task-only occupants participate in the same ordering key as run-backed
// occupants in every mode.
func TestExpandStationRow_TaskOnlySurvivesTruncationBySelectedMode(t *testing.T) {
	now := time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
	taskCreated := now.Add(-time.Hour)
	completedCreated := now.Add(-2 * time.Hour)
	terminal := now.Add(-time.Second)
	summary := StationSummary{StationID: "STA", Slots: []SummarySlot{
		{Kind: "completed", TaskID: "z-complete", RetryIndex: 0, State: "complete", TaskCreatedAt: &completedCreated, TerminalAt: &terminal},
		{Kind: "queued", TaskID: "a-task-only", State: "accepted", TaskOnly: true, TaskCreatedAt: &taskCreated},
	}}
	for _, order := range []TaskOrder{TaskOrderStatusGrouped, TaskOrderTaskID, TaskOrderCreatedAt} {
		t.Run(string(order), func(t *testing.T) {
			row := ExpandStationRow(summary, nil, "vp1", 1, 30*time.Second, now, false, now.Add(-time.Hour), order)
			requireTaskIDs(t, row, []string{"a-task-only"})
			if row.Overflow != 1 {
				t.Errorf("overflow = %d, want 1", row.Overflow)
			}
		})
	}
}

// TestBuildInstanceDashboard_TaskOrderIsConsoleWide verifies one ui.task_order
// policy is applied to every managed instance, with no per-instance setting.
func TestBuildInstanceDashboard_TaskOrderIsConsoleWide(t *testing.T) {
	now := nowForTest()
	terminal := now.Add(-time.Second)
	fake1 := &fakeUpstream{summary: StationsSummary{Items: []StationSummary{{
		StationID: "s1",
		Slots: []SummarySlot{
			{Kind: "running", TaskID: "b", RetryIndex: 0, State: "running"},
			{Kind: "completed", TaskID: "a", RetryIndex: 0, State: "complete", TerminalAt: &terminal},
		},
	}}}}
	fake2 := &fakeUpstream{summary: StationsSummary{Items: []StationSummary{{
		StationID: "s2",
		Slots: []SummarySlot{
			{Kind: "failed", TaskID: "d", RetryIndex: 0, State: "failed", TerminalAt: &terminal},
			{Kind: "queued", TaskID: "c", RetryIndex: 0, State: "ready"},
		},
	}}}}
	gw, _ := newTestGateway(t, fake1)
	gw.cfg.UI.TaskOrder = TaskOrderTaskID
	inst2 := InstanceConfig{ID: "vp2", Title: "VP2", BaseURL: "http://upstream2"}
	gw.cfg.Instances = append(gw.cfg.Instances, inst2)
	gw.instances["vp2"] = &upstreamInstance{cfg: inst2, client: fake2}

	for instanceID, want := range map[string][]string{
		"vp1": {"a", "b"},
		"vp2": {"c", "d"},
	} {
		view := gw.BuildInstanceDashboard(context.Background(), instanceID, now.Add(-time.Hour), false)
		if view.Status != "ok" {
			t.Fatalf("%s dashboard status = %s, error = %s", instanceID, view.Status, view.Error)
		}
		if len(view.Stations) != 1 {
			t.Fatalf("%s stations = %d, want 1", instanceID, len(view.Stations))
		}
		requireTaskIDs(t, view.Stations[0], want)
	}
}
