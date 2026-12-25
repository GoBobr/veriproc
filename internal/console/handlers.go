package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gobobr/veriproc/internal/version"
)

// writeJSON encodes body to w with the supplied status.
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeErr writes an error envelope compatible with the upstream apierr
// shape so the frontend can render messages uniformly.
func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}

// handleIdentity reports the effective console identity of the caller: the
// subject resolved from the credential, the effective console role, and
// whether the principal is anonymous. The role is always derived server-side
// from the credential - the caller never supplies it - so a login submission
// cannot choose a role.
//
// The endpoint resolves the credential strictly: a credential that matches no
// access-profile entry is rejected with 401 even when anonymous browsing is
// enabled. A login attempt must therefore fail visibly - the browser shows the
// error and lets the user correct the token or dismiss the dialog - instead
// of silently reporting success for a token that was never accepted.
//
// It is served outside the authenticated API so an anonymous visitor can
// discover its own state and a login attempt can report the upgraded identity.
func (g *Gateway) handleIdentity(w http.ResponseWriter, r *http.Request) {
	session, err := g.authenticateStrict(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="veriproc-console"`)
		msg := "missing or invalid bearer token: supply Authorization: Bearer <token> with a reader or operator credential"
		if errors.Is(err, ErrCredentialRejected) {
			msg = "invalid bearer token: no access-profile entry matches this credential; " +
				"ask an operator to grant you a reader or operator token"
		}
		writeErr(w, http.StatusUnauthorized, "unauthenticated", msg)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"subject":   session.Principal.Subject,
		"role":      session.Principal.Role,
		"anonymous": session.Anonymous,
	})

	// A successful identity resolution is the moment a login happens: re-probe
	// the upstreams so instances reachable under the newly presented
	// credential appear in the next instance list without a restart.
	if !session.Anonymous {
		g.reprobeInstances(r.Context())
	}
}

// handleListInstances returns the configured instances the gateway can
// actually reach. Tokens and other secret references are stripped.
//
// Each instance is probed first and instances whose upstream rejects the
// gateway's credential (401/403) are omitted: the gateway cannot read them,
// so no caller - anonymous, viewer, or operator - can be shown them.
func (g *Gateway) handleListInstances(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	g.reprobeInstances(ctx)

	items := make([]map[string]any, 0, len(g.cfg.Instances))
	for _, inst := range g.cfg.Instances {
		if u, ok := g.instances[inst.ID]; ok && !u.accessible() {
			continue
		}
		items = append(items, map[string]any{
			"id":                inst.ID,
			"title":             inst.Title,
			"base_url":          inst.BaseURL,
			"working_root_base": inst.WorkingRootBase,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"ui": map[string]any{
			"refresh_interval_ms":     g.cfg.UI.RefreshInterval.Milliseconds(),
			"visible_slot_count":      g.cfg.UI.VisibleSlotCount,
			"completed_visibility_ms": g.cfg.UI.CompletedVisibility.D.Milliseconds(),
			"default_stats_since_ms":  g.cfg.UI.DefaultStatsSince.Milliseconds(),
			"preview_max_bytes":       g.cfg.UI.PreviewMaxBytes,
			"card_min_width_px":       g.cfg.UI.CardMinWidth,
			"card_max_width_px":       g.cfg.UI.CardMaxWidth,
			"station_runs_page_size":  g.cfg.UI.StationRunsPageSize,
			"page_title":              g.cfg.UI.PageTitle,
		},
	})
}

func (g *Gateway) parseSince(r *http.Request) time.Time {
	if v := r.URL.Query().Get("since"); v != "" {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return t.UTC()
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t.UTC()
		}
	}
	return g.now().Add(-g.cfg.UI.DefaultStatsSince).UTC()
}

// parseCompletedFlag reads the optional completed=... query parameter on
// the dashboard endpoint. When truthy ("1", "true", "yes"), completed
// slots are pruned by the request's since window instead of the configured
// visibility timeout. Absent or false keeps the default behavior.
func parseCompletedFlag(r *http.Request) bool {
	v := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("completed")))
	switch v {
	case "1", "true", "yes":
		return true
	}
	return false
}

func (g *Gateway) handleDashboard(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	if _, ok := g.instance(instanceID); !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	since := g.parseSince(r)
	view := g.BuildInstanceDashboard(r.Context(), instanceID, since, parseCompletedFlag(r))
	writeJSON(w, http.StatusOK, view)
}

// handleListStations proxies the upstream station listing for the instance's
// station filter and paused-state markers. Read-only.
func (g *Gateway) handleListStations(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	items, err := inst.client.Stations(r.Context())
	if err != nil {
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	if items == nil {
		items = []StationListItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleListInstanceRuns proxies a run-list query for one or more stations to
// the upstream instance. The frontend sends the explicit station set, so an
// absent station_id is rejected instead of becoming an implicit all-runs query.
func (g *Gateway) handleListInstanceRuns(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	stationIDs := cleanStationIDs(r.URL.Query()["station_id"])
	if len(stationIDs) == 0 {
		writeErr(w, http.StatusBadRequest, "invalid_request", "at least one station_id query param required")
		return
	}
	g.listRunsForStations(w, r, inst, stationIDs)
}

func (g *Gateway) handlePauseStation(w http.ResponseWriter, r *http.Request) {
	g.stationControl(w, r, "pause", func(inst *upstreamInstance, stationID string) (map[string]any, error) {
		return inst.client.PauseStation(r.Context(), stationID)
	})
}

func (g *Gateway) handleUnpauseStation(w http.ResponseWriter, r *http.Request) {
	g.stationControl(w, r, "unpause", func(inst *upstreamInstance, stationID string) (map[string]any, error) {
		return inst.client.UnpauseStation(r.Context(), stationID)
	})
}

// handleStationConfig proxies the station's resolved configuration view
// from the upstream instance (Station Config View requirement). Read-only:
// any authenticated principal (viewer or operator) may call it.
func (g *Gateway) handleStationConfig(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	stationID := r.PathValue("station_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	out, err := inst.client.StationConfig(r.Context(), stationID)
	if err != nil {
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (g *Gateway) stationControl(w http.ResponseWriter, r *http.Request, action string, op func(*upstreamInstance, string) (map[string]any, error)) {
	instanceID := r.PathValue("instance_id")
	stationID := r.PathValue("station_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	p, _ := PrincipalFromContext(r.Context())
	out, err := op(inst, stationID)
	if err != nil {
		g.audit(r.Context(), AuditEntry{
			Subject: p.Subject, InstanceID: instanceID, StationID: stationID,
			Action: action, Status: "error", Message: err.Error(),
		})
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	g.audit(r.Context(), AuditEntry{
		Subject: p.Subject, InstanceID: instanceID, StationID: stationID, Action: action, Status: "ok",
	})
	writeJSON(w, http.StatusOK, out)
}

// submitRequest is the request body accepted by the station submit endpoint.
type submitRequest struct {
	Start  string         `json:"start"`
	End    string         `json:"end"`
	Force  bool           `json:"force"`
	Client map[string]any `json:"client,omitempty"`
}

func (g *Gateway) handleSubmit(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	stationID := r.PathValue("station_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	var body submitRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	start, err := time.Parse(time.RFC3339, body.Start)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid start time (RFC3339 required)")
		return
	}
	end, err := time.Parse(time.RFC3339, body.End)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid end time (RFC3339 required)")
		return
	}
	if !end.After(start) {
		writeErr(w, http.StatusBadRequest, "invalid_request", "end must be after start")
		return
	}
	payload := map[string]any{
		"destination": map[string]any{
			"station_id": stationID,
		},
		"window": map[string]any{
			"start": start.UTC().Format(time.RFC3339Nano),
			"end":   end.UTC().Format(time.RFC3339Nano),
		},
		"force": body.Force,
	}
	if body.Client != nil {
		payload["client_metadata"] = body.Client
	}
	p, _ := PrincipalFromContext(r.Context())
	out, err := inst.client.SubmitTask(r.Context(), payload)
	if err != nil {
		g.audit(r.Context(), AuditEntry{
			Subject: p.Subject, InstanceID: instanceID, StationID: stationID,
			Action: "submit", Status: "error", Message: err.Error(),
		})
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	g.audit(r.Context(), AuditEntry{
		Subject: p.Subject, InstanceID: instanceID, StationID: stationID,
		Action: "submit", Status: "ok",
	})
	writeJSON(w, http.StatusAccepted, out)
}

// --- task / run deletion relays -------------------------------------------

// parseDryRunFlag reports whether the console request asked for a deletion
// preview (dry_run=true) instead of an executed deletion.
func parseDryRunFlag(r *http.Request) bool {
	switch strings.TrimSpace(strings.ToLower(r.URL.Query().Get("dry_run"))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// terminalRunState reports whether a public run state is terminal, i.e. the
// run will never progress again and its executor job has stopped.
func terminalRunState(state string) bool {
	switch state {
	case "complete", "failed", "cancelled":
		return true
	}
	return false
}

// runStateOf extracts the public state from an upstream run map.
func runStateOf(run map[string]any) string {
	if s, ok := run["state"].(string); ok {
		return s
	}
	return ""
}

// taskIDOf extracts the task_id from an upstream run map ("" when absent).
func taskIDOf(run map[string]any) string {
	if s, ok := run["task_id"].(string); ok {
		return s
	}
	return ""
}

// retryIndexOf extracts the retry_index from an upstream run map via the
// upstream.go coercion (missing → 0).
func retryIndexOf(run map[string]any) int {
	n, _ := runRetryIndex(run)
	return n
}

// ensureRunsTerminal cancels the supplied runs that are not yet terminal and
// waits, bounded by the gateway delete wait window, for each to reach a
// terminal state. It reports whether any cancellation was requested. On a
// refused cancellation or wait-window expiry it returns an error and the
// caller MUST NOT delete: purging a still-executing run would orphan its
// executor job mid-flight. A run observed terminal during the sweep (the
// upstream reports 409 for the cancel request) is treated as settled.
func (g *Gateway) ensureRunsTerminal(ctx context.Context, inst *upstreamInstance, runIDs []string) (bool, error) {
	cancelRequested := false
	for _, runID := range runIDs {
		run, err := inst.client.GetRun(ctx, runID)
		if err != nil {
			return cancelRequested, fmt.Errorf("inspect run %s: %w", runID, err)
		}
		if terminalRunState(runStateOf(run)) {
			continue // settled on its own before we got to it
		}
		if _, err := inst.client.CancelRun(ctx, runID, nil); err != nil {
			// A 409 usually means the run went terminal racing with us;
			// re-check the state before treating this as a refusal.
			if IsUpstreamStatus(err, http.StatusConflict) {
				if fresh, ferr := inst.client.GetRun(ctx, runID); ferr == nil && terminalRunState(runStateOf(fresh)) {
					continue
				}
			}
			return cancelRequested, fmt.Errorf("cancel run %s: %w", runID, err)
		}
		cancelRequested = true
		deadline := time.Now().Add(g.deleteWait)
		for {
			run, err := inst.client.GetRun(ctx, runID)
			if err != nil {
				return cancelRequested, fmt.Errorf("inspect run %s: %w", runID, err)
			}
			if terminalRunState(runStateOf(run)) {
				break
			}
			if time.Now().After(deadline) {
				return cancelRequested, fmt.Errorf("run %s did not reach a terminal state within %s after cancellation", runID, g.deleteWait)
			}
			select {
			case <-ctx.Done():
				return cancelRequested, ctx.Err()
			case <-time.After(g.deletePoll):
			}
		}
	}
	return cancelRequested, nil
}

// writeDeleteOrchestrationError maps an ensureRunsTerminal failure to the
// console error envelope: upstream failures through the usual status
// mapping, anything else (refused cancellation, wait-window expiry) as 409.
func writeDeleteOrchestrationError(w http.ResponseWriter, err error) {
	var ue *UpstreamError
	if errors.As(err, &ue) {
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	writeErr(w, http.StatusConflict, "cancellation_failed", err.Error())
}

// cancelAllOutcome describes what happened to one run during a station
// cancel-all sweep.
type cancelAllOutcome struct {
	RunID  string `json:"run_id"`
	TaskID string `json:"task_id"`
	Retry  int    `json:"retry_index"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// handleStationCancelAll cancels every non-terminal run on a station by
// paging through the upstream run list and issuing per-run cancels
// sequentially. The station pause state is never modified. Terminal runs
// (and runs that went terminal racing with the sweep, surfaced as upstream
// 409) are reported as skipped, not failures.
func (g *Gateway) handleStationCancelAll(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	stationID := r.PathValue("station_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	p, _ := PrincipalFromContext(r.Context())

	var body map[string]any
	if r.Body != nil {
		if data, err := io.ReadAll(io.LimitReader(r.Body, 1<<16)); err == nil && len(data) > 0 {
			_ = json.Unmarshal(data, &body) // optional; reason passthrough only
		}
	}
	reason, _ := body["reason"].(string)
	var reasonArg map[string]any
	if strings.TrimSpace(reason) != "" {
		reasonArg = map[string]any{"reason": reason}
	}

	var cancelled, skipped, failed []cancelAllOutcome
	cursor := ""
	for {
		q := url.Values{}
		q.Set("station_id", stationID)
		q.Set("limit", "100")
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		page, err := inst.client.ListRuns(r.Context(), q)
		if err != nil {
			g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, StationID: stationID, Action: "cancel_all", Status: "error", Message: err.Error()})
			writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
			return
		}
		for _, run := range page.Items {
			out := cancelAllOutcome{
				RunID:  RunIDOf(run),
				TaskID: taskIDOf(run),
				Retry:  retryIndexOf(run),
				State:  runStateOf(run),
			}
			if terminalRunState(out.State) {
				out.Reason = "terminal"
				skipped = append(skipped, out)
				continue
			}
			if _, err := inst.client.CancelRun(r.Context(), out.RunID, reasonArg); err != nil {
				if IsUpstreamStatus(err, http.StatusConflict) {
					// Raced to terminal: not a failure, just done on its own.
					out.Reason = "already terminal"
					skipped = append(skipped, out)
					continue
				}
				out.Reason = errString(err)
				failed = append(failed, out)
				continue
			}
			cancelled = append(cancelled, out)
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}

	msg := fmt.Sprintf("cancelled=%d skipped=%d failed=%d", len(cancelled), len(skipped), len(failed))
	status := "ok"
	if len(failed) > 0 {
		status = "error"
	}
	g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, StationID: stationID, Action: "cancel_all", Status: status, Message: msg})
	writeJSON(w, http.StatusOK, map[string]any{
		"station_id":     stationID,
		"cancelled":      len(cancelled),
		"skipped":        len(skipped),
		"failed":         len(failed),
		"cancelled_runs": cancelled,
		"skipped_runs":   skipped,
		"failed_runs":    failed,
	})
}

// handleDeleteTask relays task deletion to the upstream cleaner.
// dry_run=true previews without deleting. A confirmed deletion of a task
// with non-terminal runs first cancels those runs and waits for terminal
// state (bounded) before deleting; on refusal or expiry nothing is deleted
// and a conflict is returned. The console never requests cascade deletion.
func (g *Gateway) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	dryRun := parseDryRunFlag(r)
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	p, _ := PrincipalFromContext(r.Context())

	cancelRequested := false
	if !dryRun {
		runs, err := inst.client.ListTaskRuns(r.Context(), taskID)
		if err != nil {
			g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, Action: "delete_task", Status: "error", Message: err.Error()})
			writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
			return
		}
		nonTerminal := make([]string, 0)
		for _, run := range runs {
			if !terminalRunState(runStateOf(run)) {
				if id := RunIDOf(run); id != "" {
					nonTerminal = append(nonTerminal, id)
				}
			}
		}
		if len(nonTerminal) > 0 {
			cancelRequested, err = g.ensureRunsTerminal(r.Context(), inst, nonTerminal)
			if err != nil {
				g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, Action: "delete_task", Status: "error", Message: err.Error()})
				writeDeleteOrchestrationError(w, err)
				return
			}
		}
	}

	out, err := inst.client.DeleteTask(r.Context(), taskID, dryRun)
	if err != nil {
		g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, Action: "delete_task", Status: "error", Message: err.Error()})
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	msg := ""
	if cancelRequested {
		msg = "non-terminal runs cancelled before deletion"
	}
	g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, Action: "delete_task", Status: "ok", Message: msg})
	writeJSON(w, http.StatusOK, out)
}

// handleDeleteRun relays run deletion for the run identified by the stable
// console identity (task_id, retry_index), with the same dry-run, non-cascade,
// and cancel-then-delete semantics as handleDeleteTask.
func (g *Gateway) handleDeleteRun(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	retryIndex, err := strconv.Atoi(r.PathValue("retry_index"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "retry_index must be integer")
		return
	}
	dryRun := parseDryRunFlag(r)
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	p, _ := PrincipalFromContext(r.Context())

	run, err := ResolveRunByTaskAndRetry(r.Context(), inst.client, taskID, retryIndex)
	if err != nil || RunIDOf(run) == "" {
		g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "delete_run", Status: "error", Message: errString(err)})
		writeErr(w, http.StatusNotFound, "not_found", "no run for task/retry")
		return
	}
	runID := RunIDOf(run)

	cancelRequested := false
	if !dryRun && !terminalRunState(runStateOf(run)) {
		cancelRequested, err = g.ensureRunsTerminal(r.Context(), inst, []string{runID})
		if err != nil {
			g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "delete_run", Status: "error", Message: err.Error()})
			writeDeleteOrchestrationError(w, err)
			return
		}
	}

	out, err := inst.client.DeleteRun(r.Context(), runID, dryRun)
	if err != nil {
		g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "delete_run", Status: "error", Message: err.Error()})
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	msg := ""
	if cancelRequested {
		msg = "run cancelled before deletion"
	}
	g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "delete_run", Status: "ok", Message: msg})
	writeJSON(w, http.StatusOK, out)
}

func (g *Gateway) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	retryIndex, err := strconv.Atoi(r.PathValue("retry_index"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "retry_index must be integer")
		return
	}
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	p, _ := PrincipalFromContext(r.Context())
	runID, err := g.resolveUpstreamRunID(r.Context(), instanceID, taskID, retryIndex)
	if err != nil || runID == "" {
		g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "cancel", Status: "error", Message: errString(err)})
		writeErr(w, http.StatusNotFound, "not_found", "no run for task/retry")
		return
	}
	out, err := inst.client.CancelRun(r.Context(), runID, nil)
	if err != nil {
		g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "cancel", Status: "error", Message: err.Error()})
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "cancel", Status: "ok"})
	writeJSON(w, http.StatusOK, out)
}

func (g *Gateway) handleRunArtifacts(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	retryIndex, err := strconv.Atoi(r.PathValue("retry_index"))
	if err != nil || retryIndex < 0 {
		writeErr(w, http.StatusBadRequest, "invalid_request", "retry_index must be a non-negative integer")
		return
	}
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	run, err := ResolveRunByTaskAndRetry(r.Context(), inst.client, taskID, retryIndex)
	if err != nil || RunIDOf(run) == "" {
		var ue *UpstreamError
		if errors.As(err, &ue) {
			writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
			return
		}
		writeErr(w, http.StatusNotFound, "not_found", "no run for task/retry")
		return
	}
	out, err := inst.client.ListRunArtifacts(r.Context(), RunIDOf(run))
	if err != nil {
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (g *Gateway) handleRepublishRun(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	retryIndex, err := strconv.Atoi(r.PathValue("retry_index"))
	if err != nil || retryIndex < 0 {
		writeErr(w, http.StatusBadRequest, "invalid_request", "retry_index must be a non-negative integer")
		return
	}
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	p, _ := PrincipalFromContext(r.Context())
	var body map[string]any
	if r.Body != nil {
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	if body == nil {
		body = map[string]any{}
	}
	run, err := ResolveRunByTaskAndRetry(r.Context(), inst.client, taskID, retryIndex)
	if err != nil || RunIDOf(run) == "" {
		g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "republish", Status: "error", Message: errString(err)})
		var ue *UpstreamError
		if errors.As(err, &ue) {
			writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
			return
		}
		writeErr(w, http.StatusNotFound, "not_found", "no run for task/retry")
		return
	}
	out, err := inst.client.RepublishRun(r.Context(), RunIDOf(run), body)
	if err != nil {
		g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "republish", Status: "error", Message: err.Error()})
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, RetryIndex: &retryIndex, Action: "republish", Status: "ok", Message: "publication enqueued"})
	writeJSON(w, http.StatusAccepted, out)
}

func (g *Gateway) handleHideRun(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	retryIndex, err := strconv.Atoi(r.PathValue("retry_index"))
	if err != nil || retryIndex < 0 {
		writeErr(w, http.StatusBadRequest, "invalid_request", "retry_index must be a non-negative integer")
		return
	}
	if _, ok := g.instance(instanceID); !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	// We need the station id for the hidden-run key. Look it up from the task.
	stationID := r.URL.Query().Get("station_id")
	if stationID == "" {
		// Best-effort: fetch from upstream task.
		inst, _ := g.instance(instanceID)
		if t, err := inst.client.GetTask(r.Context(), taskID); err == nil {
			if s, ok := t["station_id"].(string); ok {
				stationID = s
			}
		}
	}
	if stationID == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "station_id is required (query param)")
		return
	}
	p, _ := PrincipalFromContext(r.Context())
	key := HiddenRunKey{InstanceID: instanceID, StationID: stationID, TaskID: taskID, RetryIndex: retryIndex}
	if err := g.db.HideRun(r.Context(), key, p.Subject, g.now()); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, StationID: stationID, TaskID: taskID, RetryIndex: &retryIndex, Action: "hide", Status: "ok"})
	writeJSON(w, http.StatusOK, map[string]any{"hidden": true, "task_id": taskID, "retry_index": retryIndex})
}

// handleHideTaskOnly acknowledges a dashboard failure that has no run. It
// uses a reserved console-local key rather than requiring the caller to
// fabricate a run retry index. No upstream task or run state is changed.
func (g *Gateway) handleHideTaskOnly(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	if _, ok := g.instance(instanceID); !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	stationID := r.URL.Query().Get("station_id")
	if stationID == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "station_id is required (query param)")
		return
	}
	p, _ := PrincipalFromContext(r.Context())
	key := HiddenRunKey{
		InstanceID: instanceID,
		StationID:  stationID,
		TaskID:     taskID,
		RetryIndex: taskOnlyHiddenRetryIndex,
	}
	if err := g.db.HideRun(r.Context(), key, p.Subject, g.now()); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	g.audit(r.Context(), AuditEntry{
		Subject: p.Subject, InstanceID: instanceID, StationID: stationID,
		TaskID: taskID, Action: "hide", Status: "ok", Message: "task-only failure",
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"hidden": true, "task_id": taskID, "task_only": true,
	})
}

func (g *Gateway) handleHideStationFailures(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	stationID := r.PathValue("station_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	since := g.parseSince(r)
	summary, err := inst.client.StationSummary(r.Context(), stationID, since)
	if err != nil {
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	summary = g.injectRunlessFailed(r.Context(), inst, summary, since)
	keys := make([]HiddenRunKey, 0)
	seen := make(map[HiddenRunKey]struct{})
	for _, slot := range summary.Slots {
		if slot.TaskID == "" || (slot.Kind != "failed" && slot.Kind != "cancelled") {
			continue
		}
		key := HiddenRunKey{InstanceID: instanceID, StationID: stationID, TaskID: slot.TaskID, RetryIndex: summarySlotHiddenRetry(slot)}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	p, _ := PrincipalFromContext(r.Context())
	if err := g.db.HideRuns(r.Context(), keys, p.Subject, g.now()); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, StationID: stationID, Action: "hide_failed", Status: "ok"})
	writeJSON(w, http.StatusOK, map[string]any{"hidden": len(keys), "station_id": stationID})
}

func (g *Gateway) handleUnhideStation(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	stationID := r.PathValue("station_id")
	if _, ok := g.instance(instanceID); !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	p, _ := PrincipalFromContext(r.Context())
	if err := g.db.UnhideStation(r.Context(), instanceID, stationID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, StationID: stationID, Action: "unhide_all", Status: "ok"})
	writeJSON(w, http.StatusOK, map[string]any{"unhidden": true, "station_id": stationID})
}

func (g *Gateway) handleRetryTask(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
	}
	p, _ := PrincipalFromContext(r.Context())
	out, err := inst.client.RetryTask(r.Context(), taskID, body)
	if err != nil {
		g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, Action: "retry", Status: "error", Message: err.Error()})
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	g.audit(r.Context(), AuditEntry{Subject: p.Subject, InstanceID: instanceID, TaskID: taskID, Action: "retry", Status: "ok"})
	writeJSON(w, http.StatusAccepted, out)
}

func (g *Gateway) handleGetTask(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	out, err := inst.client.GetTask(r.Context(), taskID)
	if err != nil {
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// taskOnlyActivity fetches recent accepted/failed tasks which never created
// a run for the selected station set. Task records are a bounded, best-effort
// side collection: failures return an empty collection and never fail the
// station's run list. A run-state filter only includes task-only records of
// the same state.
func (g *Gateway) taskOnlyActivity(ctx context.Context, inst *upstreamInstance, stationIDs []string, stateFilter string) []TaskOnlyActivity {
	states := make([]string, 0, 2)
	switch stateFilter {
	case "":
		states = append(states, "accepted", "failed")
	case "accepted", "failed":
		states = append(states, stateFilter)
	default:
		return []TaskOnlyActivity{}
	}

	out := make([]TaskOnlyActivity, 0)
	seen := make(map[string]struct{})
	for _, state := range states {
		q := url.Values{}
		for _, stationID := range stationIDs {
			q.Add("station_id", stationID)
		}
		q.Set("state", state)
		q.Set("limit", "200")
		items, err := inst.client.ListTasks(ctx, q)
		if err != nil {
			continue
		}
		for _, task := range items {
			taskID, _ := task["task_id"].(string)
			if taskID == "" {
				continue
			}
			if _, duplicate := seen[taskID]; duplicate {
				continue
			}
			// JSON null (and an absent key) means the task has never had a
			// run. A numeric value, including zero, is real run identity.
			if task["latest_retry_index"] != nil {
				continue
			}
			actualState, _ := task["state"].(string)
			if actualState != state {
				continue
			}
			item := TaskOnlyActivity{
				TaskID:         taskID,
				StationID:      stringField(task, "station_id"),
				State:          actualState,
				FailureSummary: stringField(task, "failure_summary"),
				CreatedAt:      stringField(task, "created_at"),
				Start:          stringField(task, "start"),
				End:            stringField(task, "end"),
			}
			out = append(out, item)
			seen[taskID] = struct{}{}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].State != out[j].State {
			return out[i].State < out[j].State
		}
		return out[i].TaskID < out[j].TaskID
	})
	return out
}

func stringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

// cleanStationIDs returns non-empty, de-duplicated station identifiers while
// preserving their requested order.
func cleanStationIDs(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, duplicate := seen[value]; duplicate {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

// listRunsForStations proxies a run-list query for the selected stations and
// enriches the response with task-only activity plus single-station paused
// state. Shared by the instance-level and legacy path-scoped handlers.
func (g *Gateway) listRunsForStations(w http.ResponseWriter, r *http.Request, inst *upstreamInstance, stationIDs []string) {
	q := r.URL.Query()
	stateFilter := q.Get("state")
	q.Del("station_id")
	for _, stationID := range stationIDs {
		q.Add("station_id", stationID)
	}
	out, err := inst.client.ListRuns(r.Context(), q)
	if err != nil {
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	out.TaskOnly = g.taskOnlyActivity(r.Context(), inst, stationIDs, stateFilter)
	out.Paused = nil
	if len(stationIDs) == 1 {
		// Best-effort: surface the station's paused state only for a
		// single-station query. A summary failure never fails the run list.
		if sum, serr := inst.client.StationSummary(r.Context(), stationIDs[0], time.Time{}); serr == nil {
			paused := sum.Paused
			out.Paused = &paused
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleListStationRuns proxies a run-list query to the upstream instance,
// scoped to a specific station. It passes through pagination, sorting, and
// state filter query params. The response additionally carries accepted and
// failed tasks that never created a run so station activity remains truthful
// during an admission hold or after pre-run preparation failure.
func (g *Gateway) handleListStationRuns(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	stationID := r.PathValue("station_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	g.listRunsForStations(w, r, inst, []string{stationID})
}

func (g *Gateway) handleTaskRuns(w http.ResponseWriter, r *http.Request) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return
	}
	runs, err := inst.client.ListTaskRuns(r.Context(), taskID)
	if err != nil {
		writeErr(w, httpStatusFromUpstream(err), "upstream_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": runs})
}

// handleRunTree returns one directory listing for a run working root.
func (g *Gateway) handleRunTree(w http.ResponseWriter, r *http.Request) {
	wr, rel, ok := g.openRunWorkingRoot(w, r)
	if !ok {
		return
	}
	out, err := ListTree(wr, rel)
	if err != nil {
		switch {
		case errors.Is(err, ErrPathEscape) || errors.Is(err, ErrSymlinkEsc):
			writeErr(w, http.StatusBadRequest, "path_escape", err.Error())
		case errors.Is(err, ErrNotFoundFS):
			writeErr(w, http.StatusNotFound, "not_found", "directory not found")
		default:
			writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleRunFile previews one file inside a run working root.
func (g *Gateway) handleRunFile(w http.ResponseWriter, r *http.Request) {
	wr, _, ok := g.openRunWorkingRoot(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "path query param required")
		return
	}
	limit := g.cfg.UI.PreviewMaxBytes
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			writeErr(w, http.StatusBadRequest, "invalid_request", "limit must be a positive integer")
			return
		}
		if limit <= 0 || parsed < limit {
			limit = parsed
		}
	}
	var offset *int64
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			writeErr(w, http.StatusBadRequest, "invalid_request", "offset must be a non-negative integer")
			return
		}
		offset = &parsed
	}
	var around *int64
	if raw := strings.TrimSpace(r.URL.Query().Get("around")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			writeErr(w, http.StatusBadRequest, "invalid_request", "around must be a non-negative integer")
			return
		}
		around = &parsed
	}
	out, err := PreviewFileWithOptions(wr, rel, PreviewOptions{
		MaxBytes: limit,
		Mode:     r.URL.Query().Get("mode"),
		Offset:   offset,
		Around:   around,
	})
	if err != nil {
		switch {
		case errors.Is(err, ErrPathEscape) || errors.Is(err, ErrSymlinkEsc):
			writeErr(w, http.StatusBadRequest, "path_escape", err.Error())
		case errors.Is(err, ErrNotFoundFS):
			writeErr(w, http.StatusNotFound, "not_found", "file not found")
		case errors.Is(err, ErrIsDirectory):
			writeErr(w, http.StatusBadRequest, "is_directory", "target is a directory")
		default:
			writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleRunSearch searches the complete selected text/log file for a
// case-insensitive literal substring and returns a bounded page of matching
// lines.
func (g *Gateway) handleRunSearch(w http.ResponseWriter, r *http.Request) {
	wr, _, ok := g.openRunWorkingRoot(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "path query param required")
		return
	}
	query := r.URL.Query().Get("q")
	if strings.TrimSpace(query) == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "q query param required")
		return
	}
	out, err := SearchFileWithOptions(r.Context(), wr, rel, query, SearchOptions{
		Cursor:    r.URL.Query().Get("cursor"),
		Direction: r.URL.Query().Get("direction"),
		MaxBytes:  g.cfg.UI.PreviewMaxBytes,
	})
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidQuery):
			writeErr(w, http.StatusBadRequest, "invalid_request", err.Error())
		case errors.Is(err, ErrInvalidDirection):
			writeErr(w, http.StatusBadRequest, "invalid_request", err.Error())
		case errors.Is(err, ErrInvalidCursor):
			writeErr(w, http.StatusBadRequest, "invalid_cursor", err.Error())
		case errors.Is(err, ErrFileChanged):
			writeErr(w, http.StatusConflict, "file_changed", err.Error())
		case errors.Is(err, ErrPathEscape) || errors.Is(err, ErrSymlinkEsc):
			writeErr(w, http.StatusBadRequest, "path_escape", err.Error())
		case errors.Is(err, ErrNotFoundFS):
			writeErr(w, http.StatusNotFound, "not_found", "file not found")
		case errors.Is(err, ErrIsDirectory):
			writeErr(w, http.StatusBadRequest, "is_directory", "target is a directory")
		case errors.Is(err, ErrNotText):
			writeErr(w, http.StatusBadRequest, "not_text", "file is not text")
		case errors.Is(err, context.Canceled):
			return
		default:
			writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleRunImage serves raw image bytes from a run working root. The client
// fetches this with its auth token and converts it to a blob URL for display.
func (g *Gateway) handleRunImage(w http.ResponseWriter, r *http.Request) {
	wr, _, ok := g.openRunWorkingRoot(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "path query param required")
		return
	}
	full, err := resolveInsideRoot(wr, rel)
	if err != nil {
		switch {
		case errors.Is(err, ErrPathEscape) || errors.Is(err, ErrSymlinkEsc):
			writeErr(w, http.StatusBadRequest, "path_escape", err.Error())
		default:
			writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		}
		return
	}
	fi, err := os.Stat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(w, http.StatusNotFound, "not_found", "file not found")
		} else {
			writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		}
		return
	}
	if fi.IsDir() {
		writeErr(w, http.StatusBadRequest, "is_directory", "target is a directory")
		return
	}
	const maxImageBytes = 50 << 20 // 50 MB
	if fi.Size() > maxImageBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "file exceeds 50 MB limit")
		return
	}
	ext := strings.ToLower(filepath.Ext(full))
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = "application/octet-stream"
	}
	f, err := os.Open(full)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// openRunWorkingRoot resolves the upstream run's working_root and validates
// it against the configured allowed roots. It returns (workingRoot, rel,
// true) on success. On failure it has already written an error response.
func (g *Gateway) openRunWorkingRoot(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	instanceID := r.PathValue("instance_id")
	taskID := r.PathValue("task_id")
	retryIndex, err := strconv.Atoi(r.PathValue("retry_index"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "retry_index must be integer")
		return "", "", false
	}
	inst, ok := g.instance(instanceID)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown_instance", "instance not configured")
		return "", "", false
	}
	run, err := ResolveRunByTaskAndRetry(r.Context(), inst.client, taskID, retryIndex)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return "", "", false
	}
	wr, _ := run["working_root"].(string)
	if wr == "" {
		writeErr(w, http.StatusBadRequest, "invalid_state", "run has no working_root")
		return "", "", false
	}
	abs, err := ValidateWorkingRoot(inst.cfg.AllowedRoots, wr)
	if err != nil {
		writeErr(w, http.StatusForbidden, "forbidden", "working root not in allowed bases")
		return "", "", false
	}
	rel := strings.TrimPrefix(r.URL.Query().Get("path"), "/")
	if r.URL.Path != "" && strings.HasSuffix(r.URL.Path, "/tree") {
		// tree endpoint uses ?path= for the relative subpath.
		rel = strings.TrimPrefix(r.URL.Query().Get("path"), "/")
	}
	return abs, rel, true
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// handleSystemInfo returns the console gateway's own version metadata plus a
// live health probe of every configured upstream instance. All probes run
// concurrently; a per-call timeout of 5 s is applied via the request context.
func (g *Gateway) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	type instanceHealth struct {
		ID         string `json:"id"`
		Title      string `json:"title"`
		Status     string `json:"status"` // "up" | "down"
		Version    string `json:"version,omitempty"`
		Commit     string `json:"commit,omitempty"`
		APIVersion string `json:"api_version,omitempty"`
		InstanceID string `json:"instance_id,omitempty"`
		Error      string `json:"error,omitempty"`
	}

	results := make([]instanceHealth, len(g.cfg.Instances))
	var wg sync.WaitGroup
	for i, instCfg := range g.cfg.Instances {
		wg.Add(1)
		go func(idx int, id, title string) {
			defer wg.Done()
			ih := instanceHealth{ID: id, Title: title}
			inst, ok := g.instance(id)
			if !ok {
				ih.Status = "down"
				ih.Error = "not configured"
				results[idx] = ih
				return
			}
			h, err := inst.client.GetHealth(r.Context())
			inst.observeUpstream(err)
			if err != nil {
				ih.Status = "down"
				ih.Error = err.Error()
			} else {
				ih.Status = "up"
				ih.Version, _ = h["version"].(string)
				ih.Commit, _ = h["commit"].(string)
				ih.APIVersion, _ = h["api_version"].(string)
				ih.InstanceID, _ = h["instance_id"].(string)
			}
			results[idx] = ih
		}(i, instCfg.ID, instCfg.Title)
	}
	wg.Wait()

	vi := version.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"console": map[string]any{
			"version":     vi.Version,
			"commit":      vi.Commit,
			"build_date":  vi.BuildDate,
			"api_version": vi.APIVersion,
		},
		"instances": results,
	})
}
