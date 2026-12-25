package console

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// UpstreamClient talks to a single veriprocd instance through the documented
// REST surface (Spec §8.9.1).
type UpstreamClient interface {
	Health(ctx context.Context) error
	// GetHealth fetches the upstream health report (status, version, api_version, instance_id).
	GetHealth(ctx context.Context) (map[string]any, error)
	Stations(ctx context.Context) ([]StationListItem, error)
	StationsSummary(ctx context.Context, since time.Time) (StationsSummary, error)
	StationSummary(ctx context.Context, stationID string, since time.Time) (StationSummary, error)
	PauseStation(ctx context.Context, stationID string) (map[string]any, error)
	UnpauseStation(ctx context.Context, stationID string) (map[string]any, error)
	// StationConfig fetches the station's resolved configuration view
	// (GET /api/v1/stations/{station_id}/config).
	StationConfig(ctx context.Context, stationID string) (map[string]any, error)
	SubmitTask(ctx context.Context, body map[string]any) (map[string]any, error)
	GetTask(ctx context.Context, taskID string) (map[string]any, error)
	RetryTask(ctx context.Context, taskID string, body map[string]any) (map[string]any, error)
	// ListTasks fetches tasks matching the supplied filter query params
	// (station_id, state, limit). Returns the items array.
	ListTasks(ctx context.Context, query url.Values) ([]map[string]any, error)
	// ListRuns fetches runs matching the supplied filter query params
	// (station_id, state, limit, cursor, sort, order). Returns the full
	// paginated response including the next_cursor.
	ListRuns(ctx context.Context, query url.Values) (RunsListResponse, error)
	ListTaskRuns(ctx context.Context, taskID string) ([]map[string]any, error)
	GetRun(ctx context.Context, runID string) (map[string]any, error)
	ListRunJobs(ctx context.Context, runID string) (map[string]any, error)
	ListRunArtifacts(ctx context.Context, runID string) (map[string]any, error)
	RepublishRun(ctx context.Context, runID string, body map[string]any) (map[string]any, error)
	ListRunLogs(ctx context.Context, runID string) (map[string]any, error)
	CancelRun(ctx context.Context, runID string, body map[string]any) (map[string]any, error)
	// DeleteRun issues the upstream run deletion (DELETE /api/v1/runs/{run_id})
	// returning the cleaner report. dryRun reports what would be removed
	// without deleting; the console never requests cascade deletion.
	DeleteRun(ctx context.Context, runID string, dryRun bool) (map[string]any, error)
	// DeleteTask issues the upstream task deletion (DELETE /api/v1/tasks/{task_id},
	// task plus its runs) returning the cleaner report, with the same
	// dry-run and non-cascade semantics as DeleteRun.
	DeleteTask(ctx context.Context, taskID string, dryRun bool) (map[string]any, error)
}

// relayTokenKey carries the per-request upstream credential chosen by the
// gateway (see D15): the console caller's own bearer token when the caller is
// authenticated, otherwise the configured per-instance service credential.
type relayTokenKey struct{}

// WithRelayToken returns ctx carrying tok as the bearer token to present on
// the upstream hop. An empty tok means "no credential": the upstream request
// is sent without an Authorization header, overriding any configured service
// token. Callers that want the service credential simply do not set it.
func WithRelayToken(ctx context.Context, tok string) context.Context {
	return context.WithValue(ctx, relayTokenKey{}, tok)
}

// relayToken returns the token the gateway should present upstream for ctx,
// and whether one was explicitly chosen. When none was chosen the client falls
// back to its configured service credential.
func relayToken(ctx context.Context) (string, bool) {
	tok, ok := ctx.Value(relayTokenKey{}).(string)
	return tok, ok
}

// HTTPUpstreamClient implements UpstreamClient against a live veriprocd REST
// API. It is safe for concurrent use.
type HTTPUpstreamClient struct {
	baseURL string
	token   string
	hc      *http.Client
	slotCap int
}

// NewHTTPUpstreamClient constructs an UpstreamClient for the supplied
// instance configuration.
func NewHTTPUpstreamClient(inst InstanceConfig) (*HTTPUpstreamClient, error) {
	tok, err := ResolveInstanceToken(inst)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{}
	if inst.InsecureSkipTLS {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}
	timeout := time.Duration(inst.UpstreamTimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &HTTPUpstreamClient{
		baseURL: strings.TrimRight(inst.BaseURL, "/"),
		token:   tok,
		hc:      &http.Client{Timeout: timeout, Transport: tr},
	}, nil
}

// UpstreamError carries the upstream HTTP status and decoded error body.
type UpstreamError struct {
	Status int
	Body   string
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("upstream returned %d: %s", e.Status, e.Body)
}

// IsUpstreamStatus reports whether err is an UpstreamError with the given
// HTTP status code.
func IsUpstreamStatus(err error, code int) bool {
	var ue *UpstreamError
	if errors.As(err, &ue) {
		return ue.Status == code
	}
	return false
}

func (c *HTTPUpstreamClient) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("upstream: marshal body: %w", err)
		}
		reader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return fmt.Errorf("upstream: build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Credential for this hop: the caller's relayed token when the gateway
	// chose one (D15), otherwise the configured service credential. An empty
	// value on either side means no Authorization header at all.
	tok := c.token
	if t, ok := relayToken(ctx); ok {
		tok = t
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("upstream: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	bs, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return &UpstreamError{Status: resp.StatusCode, Body: string(bs)}
	}
	if out == nil || len(bs) == 0 {
		return nil
	}
	if err := json.Unmarshal(bs, out); err != nil {
		return fmt.Errorf("upstream: decode %s %s: %w", method, path, err)
	}
	return nil
}

// Health performs a lightweight readiness check.
func (c *HTTPUpstreamClient) Health(ctx context.Context) error {
	return c.do(ctx, "GET", "/api/v1/health", nil, nil, nil)
}

func (c *HTTPUpstreamClient) GetHealth(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "GET", "/api/v1/health", nil, nil, &out)
	return out, err
}

// StationListItem mirrors the shape of /api/v1/stations items.
type StationListItem struct {
	StationID   string `json:"station_id"`
	StationName string `json:"station_name,omitempty"`
	Paused      bool   `json:"paused"`
}

type stationsListResponse struct {
	Items []StationListItem `json:"items"`
}

func (c *HTTPUpstreamClient) Stations(ctx context.Context) ([]StationListItem, error) {
	var resp stationsListResponse
	if err := c.do(ctx, "GET", "/api/v1/stations", nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// SummarySlot is one occupant in an upstream station summary.
//
// RetryIndex is an int for compatibility with the existing console-side model;
// its JSON presence is handled separately by TaskOnly. Run-backed slots,
// including r0, always serialize retry_index. A task-only slot has TaskOnly
// set and omits both run_id and retry_index on the wire.
type SummarySlot struct {
	Kind       string `json:"kind"`
	RunID      string `json:"run_id,omitempty"`
	TaskID     string `json:"task_id"`
	RetryIndex int    `json:"-"`
	State      string `json:"state"`
	// TaskCreatedAt is the owning task's creation time. It is shared by all
	// retries and is never replaced by run creation or terminal times.
	TaskCreatedAt *time.Time `json:"task_created_at,omitempty"`
	TerminalAt    *time.Time `json:"terminal_at,omitempty"`
	TaskOnly      bool       `json:"-"`
}

// MarshalJSON preserves explicit retry_index=0 for real runs while omitting
// retry identity for task-only occupants.
func (s SummarySlot) MarshalJSON() ([]byte, error) {
	type Alias SummarySlot
	if s.TaskOnly {
		return json.Marshal(struct {
			*Alias
			RetryIndex *int `json:"retry_index,omitempty"`
		}{Alias: (*Alias)(&s)})
	}
	return json.Marshal(struct {
		*Alias
		RetryIndex int `json:"retry_index"`
	}{
		Alias:      (*Alias)(&s),
		RetryIndex: s.RetryIndex,
	})
}

// UnmarshalJSON records whether the upstream supplied real run identity. A
// run_id is accepted for compatibility with older upstreams whose r0 omitted
// retry_index; current upstreams always supply both.
func (s *SummarySlot) UnmarshalJSON(data []byte) error {
	type Alias SummarySlot
	decoded := struct {
		*Alias
		RetryIndex *int `json:"retry_index"`
	}{Alias: (*Alias)(s)}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if decoded.RetryIndex != nil {
		s.RetryIndex = *decoded.RetryIndex
		s.TaskOnly = false
	} else {
		s.RetryIndex = 0
		s.TaskOnly = s.RunID == ""
	}
	return nil
}

// SummaryCounts is the success/failure pair returned by the upstream summary.
type SummaryCounts struct {
	Success int `json:"success"`
	Failure int `json:"failure"`
}

// StationSummary mirrors one item from /api/v1/stations/summary.
type StationSummary struct {
	StationID    string        `json:"station_id"`
	StationName  string        `json:"station_name,omitempty"`
	Paused       bool          `json:"paused"`
	RunningCount int           `json:"running_count"`
	QueuedCount  int           `json:"queued_count"`
	Counts       SummaryCounts `json:"counts"`
	Slots        []SummarySlot `json:"slots"`
	LastRefresh  *time.Time    `json:"last_refresh,omitempty"`
	Downstream   []string      `json:"downstream,omitempty"`
}

// StationsSummary is the multi-station summary response.
type StationsSummary struct {
	Since time.Time        `json:"since"`
	Items []StationSummary `json:"items"`
}

func (c *HTTPUpstreamClient) StationsSummary(ctx context.Context, since time.Time) (StationsSummary, error) {
	q := url.Values{}
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339Nano))
	}
	if c.slotCap > 0 {
		q.Set("slot_count", strconv.Itoa(c.slotCap))
	}
	var out StationsSummary
	if err := c.do(ctx, "GET", "/api/v1/stations/summary", q, nil, &out); err != nil {
		return StationsSummary{}, err
	}
	return out, nil
}

type stationOneSummaryResponse struct {
	Since   time.Time      `json:"since"`
	Station StationSummary `json:"station"`
}

func (c *HTTPUpstreamClient) StationSummary(ctx context.Context, stationID string, since time.Time) (StationSummary, error) {
	q := url.Values{}
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339Nano))
	}
	if c.slotCap > 0 {
		q.Set("slot_count", strconv.Itoa(c.slotCap))
	}
	var out stationOneSummaryResponse
	if err := c.do(ctx, "GET", "/api/v1/stations/"+url.PathEscape(stationID)+"/summary", q, nil, &out); err != nil {
		return StationSummary{}, err
	}
	return out.Station, nil
}

func (c *HTTPUpstreamClient) PauseStation(ctx context.Context, stationID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "POST", "/api/v1/stations/"+url.PathEscape(stationID)+"/pause", nil, map[string]any{}, &out)
	return out, err
}

func (c *HTTPUpstreamClient) UnpauseStation(ctx context.Context, stationID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "POST", "/api/v1/stations/"+url.PathEscape(stationID)+"/unpause", nil, map[string]any{}, &out)
	return out, err
}

// StationConfig fetches the station's resolved configuration view from
// GET /api/v1/stations/{station_id}/config (Station Config Endpoint).
func (c *HTTPUpstreamClient) StationConfig(ctx context.Context, stationID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "GET", "/api/v1/stations/"+url.PathEscape(stationID)+"/config", nil, nil, &out)
	return out, err
}

func (c *HTTPUpstreamClient) SubmitTask(ctx context.Context, body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "POST", "/api/v1/tasks", nil, body, &out)
	return out, err
}

func (c *HTTPUpstreamClient) GetTask(ctx context.Context, taskID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "GET", "/api/v1/tasks/"+url.PathEscape(taskID), nil, nil, &out)
	return out, err
}

type taskListResponse struct {
	Items []map[string]any `json:"items"`
}

func (c *HTTPUpstreamClient) ListTasks(ctx context.Context, query url.Values) ([]map[string]any, error) {
	var resp taskListResponse
	if err := c.do(ctx, "GET", "/api/v1/tasks", query, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// TaskOnlyActivity is a task that has never had a run. It is kept separate
// from run items so task-only records cannot be mistaken for synthetic runs.
type TaskOnlyActivity struct {
	TaskID         string `json:"task_id"`
	StationID      string `json:"station_id,omitempty"`
	State          string `json:"state"`
	CreatedAt      string `json:"created_at,omitempty"`
	Start          string `json:"start,omitempty"`
	End            string `json:"end,omitempty"`
	FailureSummary string `json:"failure_summary,omitempty"`
}

// RunsListResponse mirrors the upstream GET /api/v1/runs response shape.
// It includes pagination metadata (next_cursor) so the console gateway can
// pass it through to the frontend. Station-scoped responses additionally
// carry task-only activity plus the station's paused state.
type RunsListResponse struct {
	Items      []map[string]any   `json:"items"`
	PageSize   int                `json:"page_size"`
	NextCursor string             `json:"next_cursor,omitempty"`
	Ordering   string             `json:"ordering"`
	Filters    map[string]string  `json:"filters"`
	TaskOnly   []TaskOnlyActivity `json:"task_only"`
	// Paused carries the station's paused state for station-scoped run
	// lists. It is a pointer so non-station callers (cancel-all sweeps,
	// deletes) omit it instead of reporting a misleading false.
	Paused *bool `json:"paused,omitempty"`
}

func (c *HTTPUpstreamClient) ListRuns(ctx context.Context, query url.Values) (RunsListResponse, error) {
	var resp RunsListResponse
	if err := c.do(ctx, "GET", "/api/v1/runs", query, nil, &resp); err != nil {
		return RunsListResponse{}, err
	}
	return resp, nil
}

func (c *HTTPUpstreamClient) RetryTask(ctx context.Context, taskID string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	if body == nil {
		body = map[string]any{}
	}
	err := c.do(ctx, "POST", "/api/v1/tasks/"+url.PathEscape(taskID)+"/retry", nil, body, &out)
	return out, err
}

type taskRunsResponse struct {
	Items []map[string]any `json:"items"`
}

func (c *HTTPUpstreamClient) ListTaskRuns(ctx context.Context, taskID string) ([]map[string]any, error) {
	var raw json.RawMessage
	if err := c.do(ctx, "GET", "/api/v1/tasks/"+url.PathEscape(taskID)+"/runs", nil, nil, &raw); err != nil {
		return nil, err
	}
	// Some upstream code paths wrap in {"items":...} and some return a bare
	// array; tolerate both shapes.
	var wrapped taskRunsResponse
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Items != nil {
		return wrapped.Items, nil
	}
	var arr []map[string]any
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr, nil
	}
	return nil, fmt.Errorf("upstream: unrecognized task-runs payload: %s", string(raw))
}

func (c *HTTPUpstreamClient) GetRun(ctx context.Context, runID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "GET", "/api/v1/runs/"+url.PathEscape(runID), nil, nil, &out)
	return out, err
}

func (c *HTTPUpstreamClient) ListRunJobs(ctx context.Context, runID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "GET", "/api/v1/runs/"+url.PathEscape(runID)+"/jobs", nil, nil, &out)
	return out, err
}

func (c *HTTPUpstreamClient) ListRunArtifacts(ctx context.Context, runID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "GET", "/api/v1/runs/"+url.PathEscape(runID)+"/artifacts", nil, nil, &out)
	return out, err
}

func (c *HTTPUpstreamClient) RepublishRun(ctx context.Context, runID string, body map[string]any) (map[string]any, error) {
	if body == nil {
		body = map[string]any{}
	}
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/api/v1/runs/"+url.PathEscape(runID)+"/republish", nil, body, &out)
	return out, err
}

func (c *HTTPUpstreamClient) ListRunLogs(ctx context.Context, runID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, "GET", "/api/v1/runs/"+url.PathEscape(runID)+"/logs", nil, nil, &out)
	return out, err
}

func (c *HTTPUpstreamClient) CancelRun(ctx context.Context, runID string, body map[string]any) (map[string]any, error) {
	if body == nil {
		body = map[string]any{}
	}
	var out map[string]any
	err := c.do(ctx, "POST", "/api/v1/runs/"+url.PathEscape(runID)+"/cancel", nil, body, &out)
	return out, err
}

// DeleteRun issues the upstream run deletion. The cascade flag is never
// set: the console exposes non-cascade deletion only (CLI keeps the full
// surface). dryRun passes ?dry_run=true so callers can preview the report.
func (c *HTTPUpstreamClient) DeleteRun(ctx context.Context, runID string, dryRun bool) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodDelete, "/api/v1/runs/"+url.PathEscape(runID), dryRunQuery(dryRun), nil, &out)
	return out, err
}

// DeleteTask issues the upstream task deletion (task plus its runs).
func (c *HTTPUpstreamClient) DeleteTask(ctx context.Context, taskID string, dryRun bool) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodDelete, "/api/v1/tasks/"+url.PathEscape(taskID), dryRunQuery(dryRun), nil, &out)
	return out, err
}

// dryRunQuery builds the query for upstream deletion calls. It never sets
// cascade: the console is non-cascade only.
func dryRunQuery(dryRun bool) url.Values {
	if !dryRun {
		return nil
	}
	return url.Values{"dry_run": []string{"true"}}
}

// ResolveRunByTaskAndRetry returns the upstream run matching (task_id,
// retry_index). The console uses the stable (task, retry) identity but
// upstream cancellation operates on the internal run_id.
func ResolveRunByTaskAndRetry(ctx context.Context, c UpstreamClient, taskID string, retryIndex int) (map[string]any, error) {
	runs, err := c.ListTaskRuns(ctx, taskID)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		ri, ok := runRetryIndex(run)
		if ok && ri == retryIndex {
			return run, nil
		}
	}
	return nil, fmt.Errorf("upstream: no run with task_id=%s retry_index=%d", taskID, retryIndex)
}

func runRetryIndex(run map[string]any) (int, bool) {
	switch v := run["retry_index"].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case string:
		n, err := strconv.Atoi(v)
		if err == nil {
			return n, true
		}
	}
	return 0, false
}

// RunIDOf extracts run_id from a run map, defaulting to the empty string.
func RunIDOf(run map[string]any) string {
	if s, ok := run["run_id"].(string); ok {
		return s
	}
	return ""
}
