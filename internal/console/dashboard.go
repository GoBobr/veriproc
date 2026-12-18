package console

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"time"
)

// SlotKind enumerates the dashboard slot kinds rendered by the frontend.
type SlotKind string

const (
	SlotEmpty     SlotKind = "empty"
	SlotRunning   SlotKind = "running"
	SlotQueued    SlotKind = "queued"
	SlotCompleted SlotKind = "completed"
	SlotFailed    SlotKind = "failed"
)

// DashboardSlot is the UI-oriented expansion of one execution box on the
// dashboard. Empty slots carry only Kind=empty.
type DashboardSlot struct {
	Kind  SlotKind `json:"kind"`
	RunID string   `json:"run_id,omitempty"`
	// RetryIndex is nil for task-only occupants, making the JSON field
	// unambiguously absent. Real r0 slots carry a non-nil zero.
	RetryIndex *int   `json:"retry_index,omitempty"`
	TaskID     string `json:"task_id,omitempty"`
	State      string `json:"state,omitempty"`
	// TaskCreatedAt is internal ordering input; the browser receives slots
	// already ordered by the gateway.
	TaskCreatedAt *time.Time `json:"-"`
	TerminalAt    *time.Time `json:"terminal_at,omitempty"`
}

// taskOnlyHiddenRetryIndex is the internal console-local acknowledgment key
// for a failure that has no run. Real retry indexes are non-negative, so this
// cannot collide with run-backed history.
const taskOnlyHiddenRetryIndex = -1

// summarySlotHiddenRetry maps a summary occupant to its console-local
// hidden-acknowledgment key. Task-only failures use a reserved key; they never
// claim a run retry index.
func summarySlotHiddenRetry(s SummarySlot) int {
	if s.TaskOnly {
		return taskOnlyHiddenRetryIndex
	}
	return s.RetryIndex
}

// DashboardStationRow is the expanded UI model for one station row.
type DashboardStationRow struct {
	StationID    string          `json:"station_id"`
	StationName  string          `json:"station_name,omitempty"`
	Paused       bool            `json:"paused"`
	RunningCount int             `json:"running_count"`
	QueuedCount  int             `json:"queued_count"`
	Counts       SummaryCounts   `json:"counts"`
	Slots        []DashboardSlot `json:"slots"`
	Overflow     int             `json:"overflow"`
	LastRefresh  *time.Time      `json:"last_refresh,omitempty"`
	// Downstream lists the station IDs declared as downstream targets in the
	// station definition. Used by the UI to build "Push downstream" actions.
	Downstream []string `json:"downstream,omitempty"`
}

// DashboardInstance is the per-instance dashboard view returned to the
// frontend.
type DashboardInstance struct {
	InstanceID  string                `json:"instance_id"`
	Title       string                `json:"title"`
	Status      string                `json:"status"` // ok | degraded | access_denied
	Error       string                `json:"error,omitempty"`
	Since       time.Time             `json:"since"`
	Stations    []DashboardStationRow `json:"stations"`
	LastRefresh time.Time             `json:"last_refresh"`
}

// ExpandStationRow turns an upstream StationSummary plus the console-local
// hidden-run set into the UI-oriented row representation expected by the
// frontend. The expansion is pure: same inputs → same output.
//
// Occupancy is task-centric: the row renders at most one non-empty box per
// task, reflecting the task's latest run (highest retry index, ties broken
// by the newer terminal time), so retried tasks cannot crowd out other
// tasks within the visible slot count.
//
// Ordering policies:
//   - status_grouped (default): running, queued (including accepted tasks
//     with no run), failed/cancelled, completed, then empty slots; task ID
//     descending within each group.
//   - task_id: all non-empty occupants by task ID ascending, then empty slots.
//   - created_at: all non-empty occupants by owning task creation time newest
//     first, task ID ascending for ties, missing timestamps last by task ID,
//     then empty slots.
//
// The optional taskOrder preserves status_grouped for callers that do not
// supply a policy; the gateway always passes the configured policy.
//
// completedVisibility prunes completed slots whose terminal time is older
// than now-completedVisibility.
//
// When showCompletedInInterval is true, the pruning rule changes: completed
// slots are kept whenever their terminal time is not before since, ignoring
// completedVisibility. This backs the dashboard "completed" toggle.
func ExpandStationRow(
	summary StationSummary,
	hidden map[HiddenRunKey]struct{},
	instanceID string,
	visibleSlotCount int,
	completedVisibility time.Duration,
	now time.Time,
	showCompletedInInterval bool,
	since time.Time,
	taskOrder ...TaskOrder,
) DashboardStationRow {
	order := TaskOrderStatusGrouped
	if len(taskOrder) > 0 && taskOrder[0] != "" {
		order = taskOrder[0]
	}
	row := DashboardStationRow{
		StationID:    summary.StationID,
		StationName:  summary.StationName,
		Paused:       summary.Paused,
		RunningCount: summary.RunningCount,
		QueuedCount:  summary.QueuedCount,
		Counts:       summary.Counts,
		LastRefresh:  summary.LastRefresh,
		Downstream:   summary.Downstream,
	}

	var running, completed, queued, failed []DashboardSlot
	for _, s := range dedupeLatestRunPerTask(summary.Slots) {
		// Filter out hidden runs (console-local acknowledgment): failed, cancelled, or completed.
		// The key refers to the task's latest run: hiding it hides the task's
		// box entirely (older runs are never shown once superseded).
		key := HiddenRunKey{InstanceID: instanceID, StationID: summary.StationID, TaskID: s.TaskID, RetryIndex: summarySlotHiddenRetry(s)}
		if _, isHidden := hidden[key]; isHidden && (s.Kind == "failed" || s.Kind == "cancelled" || s.Kind == "completed") {
			continue
		}
		slot := DashboardSlot{
			Kind:          SlotKind(s.Kind),
			RunID:         s.RunID,
			TaskID:        s.TaskID,
			State:         s.State,
			TaskCreatedAt: s.TaskCreatedAt,
			TerminalAt:    s.TerminalAt,
		}
		if !s.TaskOnly {
			retryIndex := s.RetryIndex
			slot.RetryIndex = &retryIndex
		}
		switch s.Kind {
		case "running":
			running = append(running, slot)
		case "completed":
			if showCompletedInInterval {
				// Interval mode: keep completed slots whose terminal time is
				// within the since window, ignoring the visibility timeout.
				// Slots without a terminal time are kept.
				if s.TerminalAt != nil && s.TerminalAt.Before(since) {
					continue
				}
			} else if completedVisibility > 0 && s.TerminalAt != nil && now.Sub(*s.TerminalAt) > completedVisibility {
				// Aged-out; skip.
				continue
			}
			slot.Kind = SlotCompleted
			completed = append(completed, slot)
		case "queued":
			slot.Kind = SlotQueued
			queued = append(queued, slot)
		case "failed", "cancelled":
			slot.Kind = SlotFailed
			failed = append(failed, slot)
		default:
			// Unknown upstream kinds (e.g. paused-down) – treat as empty.
		}
	}

	ordered := make([]DashboardSlot, 0, visibleSlotCount)
	if order == TaskOrderTaskID || order == TaskOrderCreatedAt {
		// Alternative modes sort the same filtered, deduplicated occupants
		// as one collection, independent of status.
		ordered = append(ordered, running...)
		ordered = append(ordered, queued...)
		ordered = append(ordered, failed...)
		ordered = append(ordered, completed...)
		if order == TaskOrderTaskID {
			sort.SliceStable(ordered, func(i, j int) bool {
				return ordered[i].TaskID < ordered[j].TaskID
			})
		} else {
			sort.SliceStable(ordered, func(i, j int) bool {
				a, b := ordered[i], ordered[j]
				switch {
				case a.TaskCreatedAt == nil && b.TaskCreatedAt == nil:
					return a.TaskID < b.TaskID
				case a.TaskCreatedAt == nil:
					return false
				case b.TaskCreatedAt == nil:
					return true
				case a.TaskCreatedAt.Equal(*b.TaskCreatedAt):
					return a.TaskID < b.TaskID
				default:
					return a.TaskCreatedAt.After(*b.TaskCreatedAt)
				}
			})
		}
	} else {
		// Default status_grouped: stable task-ID descending order inside each
		// status pool, with actionable work before ephemeral completed history.
		sort.SliceStable(running, func(i, j int) bool { return running[i].TaskID > running[j].TaskID })
		sort.SliceStable(queued, func(i, j int) bool { return queued[i].TaskID > queued[j].TaskID })
		sort.SliceStable(completed, func(i, j int) bool { return completed[i].TaskID > completed[j].TaskID })
		sort.SliceStable(failed, func(i, j int) bool { return failed[i].TaskID > failed[j].TaskID })
		ordered = append(ordered, running...)
		ordered = append(ordered, queued...)
		ordered = append(ordered, failed...)
		ordered = append(ordered, completed...)
	}

	total := len(ordered)
	if total > visibleSlotCount {
		row.Overflow = total - visibleSlotCount
		ordered = ordered[:visibleSlotCount]
	}
	// Pad with empty slots.
	for len(ordered) < visibleSlotCount {
		ordered = append(ordered, DashboardSlot{Kind: SlotEmpty})
	}
	row.Slots = ordered
	return row
}

// dedupeLatestRunPerTask collapses run-derived summary slots to one occupant
// per task, keeping the task's latest run: the highest retry index wins, with
// ties broken by the newer terminal time (slots without terminal times sort
// older than those with them). Input order is otherwise preserved so the
// upstream pool ordering (running, completed, queued, failed) stays intact.
// Occupants without a task ID pass through untouched.
func dedupeLatestRunPerTask(slots []SummarySlot) []SummarySlot {
	idx := make(map[string]int, len(slots))
	out := make([]SummarySlot, 0, len(slots))
	for _, s := range slots {
		if s.TaskID == "" {
			out = append(out, s)
			continue
		}
		i, seen := idx[s.TaskID]
		if !seen {
			idx[s.TaskID] = len(out)
			out = append(out, s)
			continue
		}
		if newestRun(s, out[i]) {
			out[i] = s
		}
	}
	return out
}

// newestRun reports whether a represents a later run of the same task than b.
// Task-only observations never masquerade as runs, even when a real run
// carries retry_index=0 or omits run_id. Once both observations are
// run-backed, higher retry index wins, then newer terminal time.
func newestRun(a, b SummarySlot) bool {
	if a.TaskOnly != b.TaskOnly {
		return !a.TaskOnly
	}
	if a.TaskOnly {
		// If both observations are task-only, prefer a terminal failure over
		// a stale accepted queue observation.
		switch {
		case a.TerminalAt == nil && b.TerminalAt == nil:
			return taskOnlyPrecedence(a) > taskOnlyPrecedence(b)
		case a.TerminalAt == nil:
			return false
		case b.TerminalAt == nil:
			return true
		default:
			return a.TerminalAt.After(*b.TerminalAt)
		}
	}
	if a.RetryIndex != b.RetryIndex {
		return a.RetryIndex > b.RetryIndex
	}
	switch {
	case a.TerminalAt == nil && b.TerminalAt == nil:
		return false
	case a.TerminalAt == nil:
		return false
	case b.TerminalAt == nil:
		return true
	default:
		return a.TerminalAt.After(*b.TerminalAt)
	}
}

func taskOnlyPrecedence(s SummarySlot) int {
	switch s.State {
	case "failed", "cancelled":
		return 3
	case "complete":
		return 2
	default:
		return 1
	}
}

// BuildInstanceDashboard fetches the upstream station summary and produces
// the UI model. A non-nil error means the gateway could not reach upstream;
// callers may surface a degraded view.
//
// An upstream 401/403 is reported as Status "access_denied" rather than
// "degraded": the instance is reachable but the credential presented on this
// hop was refused, which the frontend renders as a permission notice instead
// of a raw error blob. Stations is always non-nil so the JSON never carries
// "stations": null.
func (g *Gateway) BuildInstanceDashboard(ctx context.Context, instanceID string, since time.Time, showCompletedInInterval bool) DashboardInstance {
	inst, ok := g.instance(instanceID)
	now := g.now()
	view := DashboardInstance{
		InstanceID:  instanceID,
		Title:       "",
		Status:      "ok",
		Since:       since,
		Stations:    []DashboardStationRow{},
		LastRefresh: now,
	}
	if !ok {
		view.Status = "degraded"
		view.Error = "unknown instance"
		return view
	}
	view.Title = inst.cfg.Title

	summary, err := inst.client.StationsSummary(ctx, since)
	if err != nil {
		// Deliberately NOT fed to observeUpstream: a content rejection must
		// not hide the instance from the list (D10). The probe owns hiding;
		// this path only reports the state of this pane.
		if IsUpstreamStatus(err, http.StatusUnauthorized) || IsUpstreamStatus(err, http.StatusForbidden) {
			// The credential relayed on this hop was refused. Report it as a
			// permission state with a short reason, not the raw upstream body.
			view.Status = "access_denied"
			view.Error = "the credential presented to this instance was rejected"
			return view
		}
		view.Status = "degraded"
		view.Error = err.Error()
		return view
	}
	rows := make([]DashboardStationRow, 0, len(summary.Items))
	for _, s := range summary.Items {
		hidden, _ := g.db.HiddenForStation(ctx, instanceID, s.StationID)
		// Augment the summary with tasks that failed immediately (no run was
		// ever created for them) so the operator has visibility.
		augmented := g.injectRunlessFailed(ctx, inst, s, since)
		row := ExpandStationRow(augmented, hidden, instanceID, g.cfg.UI.VisibleSlotCount, g.cfg.UI.CompletedVisibility.D, now, showCompletedInInterval, since, g.cfg.UI.TaskOrder)
		rows = append(rows, row)
	}
	view.Stations = rows
	if !summary.Since.IsZero() {
		view.Since = summary.Since
	}
	return view
}

// injectRunlessFailed augments a StationSummary with synthetic failed slots
// for tasks that failed before any run was created (latest_retry_index == nil
// in the upstream task record). These tasks never appear in the station
// summary slot list because the summary is run-derived.
//
// The call is best-effort: errors from ListTasks are silently ignored to
// avoid degrading the whole dashboard.
func (g *Gateway) injectRunlessFailed(ctx context.Context, inst *upstreamInstance, summary StationSummary, since time.Time) StationSummary {
	// Build the set of task IDs already represented by a real run so failed
	// enrichment cannot duplicate run-backed history. Stale accepted
	// task-only occupants must NOT suppress a fresher failure from the task
	// list; dedupe resolves those two no-run observations.
	knownRunTasks := make(map[string]struct{}, len(summary.Slots))
	for _, sl := range summary.Slots {
		if sl.TaskID != "" && !sl.TaskOnly {
			knownRunTasks[sl.TaskID] = struct{}{}
		}
	}

	q := url.Values{}
	q.Set("station_id", summary.StationID)
	q.Set("state", "failed")
	q.Set("limit", "50")
	tasks, err := inst.client.ListTasks(ctx, q)
	if err != nil {
		return summary // best-effort; upstream list may not be available
	}

	for _, t := range tasks {
		taskID, _ := t["task_id"].(string)
		_, alreadyShown := knownRunTasks[taskID]
		if taskID == "" || alreadyShown {
			continue // already shown via a real run slot
		}
		// Skip if the task has any runs (latest_retry_index != null).
		// JSON null unmarshals as nil in map[string]any; a real value is float64.
		if t["latest_retry_index"] != nil {
			continue
		}
		// Respect the since window using the task's created_at and preserve
		// that task-owned timestamp for created_at ordering.
		var taskCreatedAt *time.Time
		if createdStr, ok := t["created_at"].(string); ok {
			if created, err := time.Parse(time.RFC3339Nano, createdStr); err == nil {
				if created.Before(since) {
					continue
				}
				tm := created.UTC()
				taskCreatedAt = &tm
			}
		}
		// Check if hidden.
		summary.Slots = append(summary.Slots, SummarySlot{
			Kind:          "failed",
			TaskID:        taskID,
			State:         "failed",
			TaskCreatedAt: taskCreatedAt,
			TaskOnly:      true,
		})
	}
	return summary
}
