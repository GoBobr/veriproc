package console

import (
	"context"
	"encoding/json"
	"fmt"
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
