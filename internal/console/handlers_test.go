package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

func nowForTest() time.Time {
	return time.Date(2026, 5, 28, 12, 0, 0, 0, time.UTC)
}

func newTestDB(t *testing.T) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "console.db")
	db, err := OpenDB("file:" + path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

// deletedCall records one upstream delete invocation.
type deletedCall struct {
	ID     string
	DryRun bool
}

type republishCall struct {
	RunID string
	Body  map[string]any
}

// fakeUpstream is a deterministic in-memory UpstreamClient used by gateway
// handler tests. It records the calls it receives so assertions can verify
// upstream interactions.
type fakeUpstream struct {
	mu           sync.Mutex
	stations     []StationListItem
	summary      StationsSummary
	pauseCalls   []string
	unpauseCalls []string
	submitCalls  int
	submitErr    error
	retryCalls   int
	cancelCalls  int
	cancelErr    error
	// statefulCancel makes CancelRun transition known non-terminal runs to
	// "cancelled", as the real upstream does; default false keeps the raw
	// historical behavior of only recording the call.	Expiry-path tests rely
	// on the default; cancel-then-delete tests opt in.
	statefulCancel bool
	// cancelScript optionally maps a run ID to the error its CancelRun should
	// return, letting station-sweep tests mix outcomes per run.
	cancelScript map[string]error
	// lastCancelReason records the body of the most recent CancelRun call.
	lastCancelReason map[string]any
	deleteErr        error
	deletedRuns      []deletedCall
	deletedTasks     []deletedCall
	republishCalls   []republishCall
	republishResp    map[string]any
	republishErr     error
	artifactResp     map[string]map[string]any
	taskRuns         map[string][]map[string]any
	tasks            map[string]map[string]any
	taskList         []map[string]any
	taskListErr      error
	taskQueries      []url.Values
	runs             map[string]map[string]any
	runQueries       []url.Values
	runsNextCursor   string
	// stationConfigs serves GET /stations/{id}/config for the proxy test.
	stationConfigs map[string]map[string]any
	stationCfgErr  error
	health         error
}

func (f *fakeUpstream) Health(_ context.Context) error { return f.health }
func (f *fakeUpstream) GetHealth(_ context.Context) (map[string]any, error) {
	if f.health != nil {
		return nil, f.health
	}
	return map[string]any{"status": "ok", "version": "test", "api_version": "v1"}, nil
}

func (f *fakeUpstream) Stations(_ context.Context) ([]StationListItem, error) {
	return f.stations, nil
}
func (f *fakeUpstream) StationsSummary(_ context.Context, _ time.Time) (StationsSummary, error) {
	return f.summary, nil
}
func (f *fakeUpstream) StationSummary(_ context.Context, _ string, _ time.Time) (StationSummary, error) {
	if len(f.summary.Items) == 0 {
		return StationSummary{}, nil
	}
	return f.summary.Items[0], nil
}
func (f *fakeUpstream) PauseStation(_ context.Context, id string) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauseCalls = append(f.pauseCalls, id)
	return map[string]any{"station_id": id, "paused": true}, nil
}
func (f *fakeUpstream) UnpauseStation(_ context.Context, id string) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unpauseCalls = append(f.unpauseCalls, id)
	return map[string]any{"station_id": id, "paused": false}, nil
}
func (f *fakeUpstream) StationConfig(_ context.Context, id string) (map[string]any, error) {
	if f.stationCfgErr != nil {
		return nil, f.stationCfgErr
	}
	if c, ok := f.stationConfigs[id]; ok {
		return c, nil
	}
	return nil, &UpstreamError{Status: 404, Body: "station not found"}
}
func (f *fakeUpstream) SubmitTask(_ context.Context, body map[string]any) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submitCalls++
	if f.submitErr != nil {
		return nil, f.submitErr
	}
	return map[string]any{"task_id": "TASK-1", "echo": body}, nil
}
func (f *fakeUpstream) GetTask(_ context.Context, taskID string) (map[string]any, error) {
	if t, ok := f.tasks[taskID]; ok {
		return t, nil
	}
	return nil, &UpstreamError{Status: 404, Body: "not found"}
}
func (f *fakeUpstream) RetryTask(_ context.Context, taskID string, _ map[string]any) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retryCalls++
	return map[string]any{"task_id": taskID, "retry": true}, nil
}
func (f *fakeUpstream) ListTasks(_ context.Context, query url.Values) ([]map[string]any, error) {
	f.mu.Lock()
	f.taskQueries = append(f.taskQueries, query)
	f.mu.Unlock()
	if f.taskListErr != nil {
		return nil, f.taskListErr
	}
	stationIDs := map[string]bool{}
	for _, id := range query["station_id"] {
		if id != "" {
			stationIDs[id] = true
		}
	}
	state := query.Get("state")
	out := make([]map[string]any, 0, len(f.taskList))
	for _, task := range f.taskList {
		if len(stationIDs) > 0 {
			if sid, _ := task["station_id"].(string); sid != "" && !stationIDs[sid] {
				continue
			}
		}
		if state != "" {
			if got, _ := task["state"].(string); got != state {
				continue
			}
		}
		out = append(out, task)
	}
	return out, nil
}
func (f *fakeUpstream) ListRuns(_ context.Context, query url.Values) (RunsListResponse, error) {
	f.mu.Lock()
	qcopy := make(url.Values, len(query))
	for k, v := range query {
		qcopy[k] = append([]string(nil), v...)
	}
	f.runQueries = append(f.runQueries, qcopy)
	f.mu.Unlock()

	stationID := query.Get("station_id")
	stationIDs := map[string]bool{}
	for _, id := range query["station_id"] {
		if id != "" {
			stationIDs[id] = true
		}
	}
	var items []map[string]any
	for _, r := range f.runs {
		sid, _ := r["station_id"].(string)
		if len(stationIDs) == 0 || stationIDs[sid] {
			items = append(items, r)
		}
	}
	return RunsListResponse{
		Items:      items,
		PageSize:   50,
		Ordering:   "run_id DESC, run_id DESC",
		Filters:    map[string]string{"station_id": stationID},
		NextCursor: f.runsNextCursor,
	}, nil
}
func (f *fakeUpstream) ListTaskRuns(_ context.Context, taskID string) ([]map[string]any, error) {
	return f.taskRuns[taskID], nil
}
func (f *fakeUpstream) GetRun(_ context.Context, runID string) (map[string]any, error) {
	if r, ok := f.runs[runID]; ok {
		return r, nil
	}
	return nil, &UpstreamError{Status: 404, Body: "not found"}
}
func (f *fakeUpstream) ListRunJobs(_ context.Context, _ string) (map[string]any, error) {
	return map[string]any{"items": []any{}}, nil
}
func (f *fakeUpstream) ListRunArtifacts(_ context.Context, runID string) (map[string]any, error) {
	if f.artifactResp != nil {
		if out, ok := f.artifactResp[runID]; ok {
			return out, nil
		}
		return nil, &UpstreamError{Status: http.StatusNotFound, Body: "not found"}
	}
	return map[string]any{"items": []any{}}, nil
}
func (f *fakeUpstream) RepublishRun(_ context.Context, runID string, body map[string]any) (map[string]any, error) {
	f.mu.Lock()
	cp := make(map[string]any, len(body))
	for k, v := range body {
		cp[k] = v
	}
	f.republishCalls = append(f.republishCalls, republishCall{RunID: runID, Body: cp})
	resp := f.republishResp
	err := f.republishErr
	f.mu.Unlock()
	if resp == nil {
		resp = map[string]any{"accepted": true, "publications": []any{}}
	}
	return resp, err
}
func (f *fakeUpstream) ListRunLogs(_ context.Context, _ string) (map[string]any, error) {
	return map[string]any{"items": []any{}}, nil
}

// cancelRunLocked records a cancellation request and, when the run is known
// and non-terminal, transitions it to the cancelled state, mirroring
// upstream behavior so cancel-then-delete orchestration flows in tests.
// statefulCancel=false (for expiry-path tests) records the call but leaves
// the run stuck in its current state as if the executor never stopped.
func (f *fakeUpstream) cancelRunLocked(runID string) {
	f.cancelCalls++
	if r, ok := f.runs[runID]; ok && f.statefulCancel {
		if st, _ := r["state"].(string); !terminalRunState(st) {
			r["state"] = "cancelled"
		}
	}
}
func (f *fakeUpstream) CancelRun(_ context.Context, runID string, body map[string]any) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelRunLocked(runID)
	f.lastCancelReason = body
	if err, ok := f.cancelScript[runID]; ok && err != nil {
		return nil, err
	}
	if f.cancelErr != nil {
		return nil, f.cancelErr
	}
	return map[string]any{"cancelled": true}, nil
}

func (f *fakeUpstream) DeleteRun(_ context.Context, runID string, dryRun bool) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedRuns = append(f.deletedRuns, deletedCall{ID: runID, DryRun: dryRun})
	rep := map[string]any{"dry_run": dryRun, "run_ids": []string{runID}}
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	return rep, nil
}

func (f *fakeUpstream) DeleteTask(_ context.Context, taskID string, dryRun bool) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedTasks = append(f.deletedTasks, deletedCall{ID: taskID, DryRun: dryRun})
	rep := map[string]any{"dry_run": dryRun, "task_ids": []string{taskID}}
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	return rep, nil
}

// newTestGateway returns a fully wired gateway with a single fake instance.
func newTestGateway(t *testing.T, fake *fakeUpstream) (*Gateway, *DB) {
	t.Helper()
	tmp := t.TempDir()
	db := newTestDB(t)
	cfg := &Config{
		SchemaVersion: SchemaVersionExpected,
		HTTP:          HTTPConfig{BindAddr: "127.0.0.1:0"},
		UI: UIConfig{
			RefreshInterval:        5 * time.Second,
			VisibleSlotCount:       12,
			CompletedVisibility:    FlexDuration{D: 30 * time.Second, Set: true},
			DefaultStatsSince:      time.Hour,
			UpstreamSummaryTimeout: 30 * time.Second,
			PreviewMaxBytes:        1024,
			StationRunsPageSize:    50,
			PageTitle:              "VeriProc Operator Console",
		},
		Instances: []InstanceConfig{{
			ID: "vp1", Title: "VP1", BaseURL: "http://upstream",
			WorkingRootBase:   tmp,
			AllowedRoots:      []string{tmp},
			UpstreamTimeoutMS: 1000,
		}},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config: %v", err)
	}
	gw, err := NewGateway(Options{
		Config: cfg,
		DB:     db,
		Logger: zerolog.New(io.Discard),
		NewClient: func(_ InstanceConfig) (UpstreamClient, error) {
			return fake, nil
		},
		Now: nowForTest,
	})
	if err != nil {
		t.Fatalf("gateway: %v", err)
	}
	// Register tokens directly.
	if err := db.RegisterToken(context.Background(), HashToken("viewertok"), "view@local", string(RoleViewer), nowForTest()); err != nil {
		t.Fatal(err)
	}
	if err := db.RegisterToken(context.Background(), HashToken("operatortok"), "op@local", string(RoleOperator), nowForTest()); err != nil {
		t.Fatal(err)
	}
	return gw, db
}

func authedRequest(method, url, token string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, url, body)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func TestRouter_DashboardForViewer(t *testing.T) {
	fake := &fakeUpstream{
		summary: StationsSummary{
			Items: []StationSummary{{
				StationID: "STA", Paused: false, RunningCount: 1,
				Slots: []SummarySlot{{Kind: "running", TaskID: "t1", RetryIndex: 0, State: "running"}},
			}},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/dashboard", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	var view DashboardInstance
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Stations) != 1 || view.Stations[0].Slots[0].Kind != SlotRunning {
		t.Fatalf("unexpected view: %+v", view)
	}
}

// TestRouter_DashboardCompletedFlag — the dashboard endpoint's completed=1
// query parameter switches completed-slot pruning from the visibility
// timeout to the since window: with the flag, a completion older than the
// 30s timeout but within since stays visible; without the flag it is aged
// out; an absent parameter behaves like flag off.
func TestRouter_DashboardCompletedFlag(t *testing.T) {
	now := nowForTest()
	old := now.Add(-2 * time.Hour)
	fake := &fakeUpstream{
		summary: StationsSummary{
			Items: []StationSummary{{
				StationID: "STA", Paused: false,
				Slots: []SummarySlot{{Kind: "completed", TaskID: "t-old", RetryIndex: 0, State: "complete", TerminalAt: &old}},
			}},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)

	completedVisible := func(q string) bool {
		t.Helper()
		rr := httptest.NewRecorder()
		rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/dashboard"+q, "viewertok", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
		}
		var view DashboardInstance
		if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		for _, s := range view.Stations[0].Slots {
			if s.Kind == SlotCompleted && s.TaskID == "t-old" {
				return true
			}
		}
		return false
	}

	since := now.Add(-24 * time.Hour).Format(time.RFC3339)
	if visible := completedVisible("?since=" + since + "&completed=1"); !visible {
		t.Errorf("completed=1: aged-out completion inside since window should be visible")
	}
	if visible := completedVisible("?since=" + since + "&completed=true"); !visible {
		t.Errorf("completed=true: aged-out completion inside since window should be visible")
	}
	if visible := completedVisible("?since=" + since); visible {
		t.Errorf("no flag: aged-out completion should not be visible")
	}
	if visible := completedVisible("?since=" + since + "&completed=0"); visible {
		t.Errorf("completed=0: aged-out completion should not be visible")
	}
}

func TestRouter_PauseRequiresOperator(t *testing.T) {
	fake := &fakeUpstream{}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/stations/STA/pause", "viewertok", nil))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("viewer pause = %d, want 403", rr.Code)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/stations/STA/pause", "operatortok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("operator pause = %d body=%s", rr.Code, rr.Body.String())
	}
	if len(fake.pauseCalls) != 1 || fake.pauseCalls[0] != "STA" {
		t.Errorf("pause not propagated: %+v", fake.pauseCalls)
	}
}

// TestRouter_StationConfigProxy — GET stations/{id}/config proxies the
// upstream config payload (Gateway Minimum API Surface delta) and maps
// upstream errors.
func TestRouter_StationConfigProxy(t *testing.T) {
	fake := &fakeUpstream{
		stationConfigs: map[string]map[string]any{
			"STA": {
				"station_id":   "STA",
				"content_hash": "sha256:abc",
				"config_yaml":  "execution:\n  container:\n    image: reg/scene:1.0\n",
			},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)

	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/STA/config", "operatortok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	var view map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view["station_id"] != "STA" || view["config_yaml"] == nil {
		t.Fatalf("config payload not passed through: %v", view)
	}

	// Unknown station: upstream 404 must map to a gateway error response.
	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/NOPE/config", "operatortok", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown station status = %d, want 404", rr.Code)
	}
}

// TestRouter_StationConfigViewerAllowed — viewer may read the station config
// endpoint while mutating endpoints stay operator-only (Viewer Reads Station
// Config / Server-side enforcement).
func TestRouter_StationConfigViewerAllowed(t *testing.T) {
	fake := &fakeUpstream{
		stationConfigs: map[string]map[string]any{"STA": {"station_id": "STA"}},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)

	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/STA/config", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("viewer config status = %d body=%s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/stations/STA/unpause", "viewertok", nil))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("viewer unpause status = %d, want 403", rr.Code)
	}
}

func TestRouter_UnauthenticatedRejected(t *testing.T) {
	gw, _ := newTestGateway(t, &fakeUpstream{})
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, httptest.NewRequest("GET", "/api/console/instances", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
}

func TestRouter_SubmitValidatesTimes(t *testing.T) {
	gw, _ := newTestGateway(t, &fakeUpstream{})
	rt := gw.Router(nil)
	body := strings.NewReader(`{"start":"2026-05-28T10:00:00Z","end":"2026-05-28T09:00:00Z"}`)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/stations/STA/submissions", "operatortok", body))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (end before start)", rr.Code)
	}
}

func TestRouter_SubmitHappyPath(t *testing.T) {
	fake := &fakeUpstream{}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)
	body := strings.NewReader(`{"start":"2026-05-28T08:00:00Z","end":"2026-05-28T10:00:00Z"}`)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/stations/STA/submissions", "operatortok", body))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if fake.submitCalls != 1 {
		t.Errorf("submitCalls = %d", fake.submitCalls)
	}
}

func TestRouter_HideRunIdempotentAndAudited(t *testing.T) {
	gw, db := newTestGateway(t, &fakeUpstream{
		tasks: map[string]map[string]any{"TASK-1": {"station_id": "STA"}},
	})
	rt := gw.Router(nil)
	for i := 0; i < 2; i++ {
		rr := httptest.NewRecorder()
		rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/tasks/TASK-1/runs/0/hide?station_id=STA", "operatortok", strings.NewReader("{}")))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
		}
	}
	hidden, err := db.HiddenForStation(context.Background(), "vp1", "STA")
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden) != 1 {
		t.Errorf("expected one hidden record after repeat, got %d", len(hidden))
	}
	count, err := db.AuditCount(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if count < 2 {
		t.Errorf("audit count = %d, want >=2", count)
	}
}

func TestRouter_HideTaskOnlyUsesTaskAckKey(t *testing.T) {
	gw, db := newTestGateway(t, &fakeUpstream{})
	rt := gw.Router(nil)
	for i := 0; i < 2; i++ {
		rr := httptest.NewRecorder()
		rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/tasks/FAILED-NO-RUN/hide?station_id=STA", "operatortok", strings.NewReader("{}")))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["task_only"] != true {
			t.Errorf("hide response = %v, want task_only=true", body)
		}
		if _, present := body["retry_index"]; present {
			t.Errorf("task-only hide response fabricated retry_index: %v", body)
		}
	}
	hidden, err := db.HiddenForStation(context.Background(), "vp1", "STA")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := hidden[HiddenRunKey{
		InstanceID: "vp1", StationID: "STA", TaskID: "FAILED-NO-RUN",
		RetryIndex: taskOnlyHiddenRetryIndex,
	}]; !ok {
		t.Fatalf("task-only hidden key missing: %+v", hidden)
	}
}

func TestRouter_HideRunRejectsNegativeRetry(t *testing.T) {
	gw, _ := newTestGateway(t, &fakeUpstream{})
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/tasks/TASK-1/runs/-1/hide?station_id=STA", "operatortok", strings.NewReader("{}")))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s, want 400", rr.Code, rr.Body.String())
	}
}

func TestRouter_HideStationFailures(t *testing.T) {
	fake := &fakeUpstream{
		summary: StationsSummary{Items: []StationSummary{{
			StationID: "STA",
			Slots: []SummarySlot{
				{Kind: "failed", TaskID: "TASK-1", RetryIndex: 0, State: "failed"},
				{Kind: "cancelled", TaskID: "TASK-2", RetryIndex: 1, State: "cancelled"},
				{Kind: "running", TaskID: "TASK-3", RetryIndex: 0, State: "running"},
			},
		}}},
		taskList: []map[string]any{{
			"task_id": "FAILED-NO-RUN", "station_id": "STA", "state": "failed",
			"latest_retry_index": nil,
		}},
	}
	gw, db := newTestGateway(t, fake)
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/stations/STA/hide-failed", "operatortok", strings.NewReader("{}")))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	hidden, err := db.HiddenForStation(context.Background(), "vp1", "STA")
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden) != 3 {
		t.Fatalf("hidden = %d, want 2 run-backed plus 1 task-only failure", len(hidden))
	}
	if _, ok := hidden[HiddenRunKey{
		InstanceID: "vp1", StationID: "STA", TaskID: "FAILED-NO-RUN",
		RetryIndex: taskOnlyHiddenRetryIndex,
	}]; !ok {
		t.Fatalf("runless failure missing reserved hidden key: %+v", hidden)
	}
}

func TestRouter_CancelResolvesRunID(t *testing.T) {
	fake := &fakeUpstream{
		taskRuns: map[string][]map[string]any{
			"TASK-1": {
				{"run_id": "RID-0", "retry_index": float64(0)},
				{"run_id": "RID-1", "retry_index": float64(1)},
			},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("POST", "/api/console/instances/vp1/tasks/TASK-1/runs/1/cancel", "operatortok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if fake.cancelCalls != 1 {
		t.Errorf("cancelCalls = %d", fake.cancelCalls)
	}
}

func TestRouter_DegradedInstance(t *testing.T) {
	fake := &fakeFailingUpstream{err: errors.New("upstream down")}
	gw, _ := newTestGateway(t, &fakeUpstream{})
	// Replace the upstream client with one that fails.
	gw.instances["vp1"].client = fake
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/dashboard", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("dashboard should always return 200 (degraded); got %d", rr.Code)
	}
	var view DashboardInstance
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Status != "degraded" || view.Error == "" {
		t.Errorf("expected degraded view, got %+v", view)
	}
}

func TestRouter_TreeAndPreview(t *testing.T) {
	// Set up a working root on disk.
	gw, _ := newTestGateway(t, &fakeUpstream{})
	wr := gw.cfg.Instances[0].AllowedRoots[0]
	runDir := filepath.Join(wr, "run0")
	if err := mkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(filepath.Join(runDir, "out.log"), []byte("log content\n")); err != nil {
		t.Fatal(err)
	}
	fake := gw.instances["vp1"].client.(*fakeUpstream)
	fake.taskRuns = map[string][]map[string]any{
		"TASK-1": {{"run_id": "RID-0", "retry_index": float64(0), "working_root": runDir}},
	}
	rt := gw.Router(nil)
	// Tree
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/tasks/TASK-1/runs/0/tree", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("tree = %d body=%s", rr.Code, rr.Body.String())
	}
	var tree TreeResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &tree); err != nil {
		t.Fatal(err)
	}
	if len(tree.Entries) != 1 || tree.Entries[0].Name != "out.log" {
		t.Fatalf("unexpected tree: %+v", tree)
	}
	// Preview
	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/tasks/TASK-1/runs/0/file?path=out.log", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("preview = %d body=%s", rr.Code, rr.Body.String())
	}
	var prev PreviewResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if prev.Kind != KindLog || !strings.HasPrefix(prev.Content, "log content") {
		t.Errorf("unexpected preview: %+v", prev)
	}
}

func TestRouter_RunSearchAndPreviewOffset(t *testing.T) {
	gw, _ := newTestGateway(t, &fakeUpstream{})
	wr := gw.cfg.Instances[0].AllowedRoots[0]
	runDir := filepath.Join(wr, "run-search")
	if err := mkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "first needle\nsecond line\nthird needle\n"
	if err := writeFile(filepath.Join(runDir, "app.log"), []byte(body)); err != nil {
		t.Fatal(err)
	}
	fake := gw.instances["vp1"].client.(*fakeUpstream)
	fake.taskRuns = map[string][]map[string]any{
		"TASK-S": {{"run_id": "RID-S", "retry_index": float64(0), "working_root": runDir}},
	}
	rt := gw.Router(nil)

	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/tasks/TASK-S/runs/0/search?path=app.log&q=NEEDLE", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("search = %d body=%s", rr.Code, rr.Body.String())
	}
	var res SearchResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 2 || !strings.Contains(res.Matches[0].Text, "first needle") {
		t.Fatalf("search result = %+v", res)
	}
	if res.Matches[0].ByteOffset != 0 {
		t.Fatalf("forward byte_offset = %d, want 0", res.Matches[0].ByteOffset)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/tasks/TASK-S/runs/0/search?path=app.log&q=needle&direction=backward", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("backward search = %d body=%s", rr.Code, rr.Body.String())
	}
	var back SearchResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Matches) != 2 || !strings.Contains(back.Matches[0].Text, "third needle") || back.Matches[0].LineNumber != 3 {
		t.Fatalf("backward search result = %+v", back)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/tasks/TASK-S/runs/0/search?path=app.log&q=needle&direction=sideways", "viewertok", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid direction status = %d, want 400", rr.Code)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/tasks/TASK-S/runs/0/search?path=app.log&q=", "viewertok", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("empty query status = %d, want 400", rr.Code)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/tasks/TASK-S/runs/0/search?path=../escape&q=needle", "viewertok", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("escaping search status = %d, want 400", rr.Code)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/tasks/TASK-S/runs/0/file?path=app.log&offset=6&limit=6", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("offset preview = %d body=%s", rr.Code, rr.Body.String())
	}
	var prev PreviewResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	if prev.Offset != 6 || prev.Content != "needle" {
		t.Fatalf("offset preview = %+v, want offset 6 content needle", prev)
	}

	around := strings.Index(body, "third needle")
	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", fmt.Sprintf("/api/console/instances/vp1/tasks/TASK-S/runs/0/file?path=app.log&around=%d&limit=20", around), "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("around preview = %d body=%s", rr.Code, rr.Body.String())
	}
	var aroundPrev PreviewResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &aroundPrev); err != nil {
		t.Fatal(err)
	}
	if aroundPrev.Mode != "around" || aroundPrev.AroundOffset == nil || !strings.Contains(aroundPrev.Content, "third needle") {
		t.Fatalf("around preview = %+v", aroundPrev)
	}
	if aroundPrev.Bytes > 20 {
		t.Fatalf("around preview bytes = %d, want <= 20", aroundPrev.Bytes)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/tasks/TASK-S/runs/0/file?path=app.log&around=-1", "viewertok", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("negative around preview status = %d, want 400", rr.Code)
	}
}

func TestRouter_ListStationRuns(t *testing.T) {
	fake := &fakeUpstream{
		runs: map[string]map[string]any{
			"run-1": {
				"run_id":       "run-1",
				"task_id":      "TASK-A",
				"station_id":   "StationA",
				"state":        "complete",
				"retry_index":  float64(0),
				"working_root": "/wr/run-1",
				"created_at":   "2026-05-28T10:00:00Z",
			},
			"run-2": {
				"run_id":       "run-2",
				"task_id":      "TASK-B",
				"station_id":   "StationA",
				"state":        "running",
				"retry_index":  float64(0),
				"working_root": "/wr/run-2",
				"created_at":   "2026-05-28T11:00:00Z",
			},
			"run-3": {
				"run_id":       "run-3",
				"task_id":      "TASK-C",
				"station_id":   "StationB",
				"state":        "failed",
				"retry_index":  float64(1),
				"working_root": "/wr/run-3",
				"created_at":   "2026-05-28T12:00:00Z",
			},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)

	// Query runs for StationA — should return run-1 and run-2, not run-3.
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/StationA/runs?sort=run_id&order=DESC&limit=10", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("listStationRuns = %d body=%s", rr.Code, rr.Body.String())
	}
	var resp RunsListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("expected 2 runs for StationA, got %d", len(resp.Items))
	}
	for _, item := range resp.Items {
		sid, _ := item["station_id"].(string)
		if sid != "StationA" {
			t.Errorf("expected station_id=StationA, got %q", sid)
		}
	}
	if resp.Ordering == "" {
		t.Error("expected non-empty ordering")
	}
	if resp.TaskOnly == nil || len(resp.TaskOnly) != 0 {
		t.Errorf("task_only = %#v, want non-nil empty collection", resp.TaskOnly)
	}
}

func TestRouter_ListStationRuns_TaskOnlyActivity(t *testing.T) {
	fake := &fakeUpstream{
		runs: map[string]map[string]any{},
		taskList: []map[string]any{
			{
				"task_id": "HELD", "station_id": "StationA", "state": "accepted",
				"latest_retry_index": nil, "created_at": "2026-05-28T09:00:00Z",
				"start": "2026-05-28T08:00:00Z", "end": "2026-05-28T08:03:00Z",
			},
			{
				"task_id": "FAILED-BEFORE-RUN", "station_id": "StationA", "state": "failed",
				"latest_retry_index": nil, "created_at": "2026-05-28T10:00:00Z",
				"failure_summary": "mandatory input SCE_2__CSM______ is missing",
			},
			{
				"task_id": "HAS-RUN", "station_id": "StationA", "state": "accepted",
				"latest_retry_index": float64(0),
			},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/StationA/runs?limit=10", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("listStationRuns = %d body=%s", rr.Code, rr.Body.String())
	}
	var resp RunsListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.TaskOnly) != 2 {
		t.Fatalf("task_only = %+v, want accepted and failed no-run tasks only", resp.TaskOnly)
	}
	if got := resp.TaskOnly[0]; got.TaskID != "HELD" || got.State != "accepted" || got.Start == "" || got.End == "" {
		t.Errorf("accepted task-only = %+v", got)
	}
	if got := resp.TaskOnly[1]; got.TaskID != "FAILED-BEFORE-RUN" || got.State != "failed" || !strings.Contains(got.FailureSummary, "missing") {
		t.Errorf("failed task-only = %+v, want failure summary", got)
	}
	if len(fake.taskQueries) != 2 {
		t.Fatalf("task queries = %d, want accepted and failed lookups", len(fake.taskQueries))
	}
	for _, q := range fake.taskQueries {
		if q.Get("station_id") != "StationA" || q.Get("limit") != "200" {
			t.Errorf("task query = %v, want scoped bounded lookup", q)
		}
	}
}

func TestRouter_ListStationRuns_TaskOnlyHonorsStateFilter(t *testing.T) {
	fake := &fakeUpstream{
		taskList: []map[string]any{
			{"task_id": "HELD", "station_id": "StationA", "state": "accepted", "latest_retry_index": nil},
			{"task_id": "FAILED", "station_id": "StationA", "state": "failed", "latest_retry_index": nil},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)

	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/StationA/runs?state=failed", "viewertok", nil))
	var resp RunsListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.TaskOnly) != 1 || resp.TaskOnly[0].TaskID != "FAILED" {
		t.Fatalf("failed-filter task_only = %+v", resp.TaskOnly)
	}

	fake.taskQueries = nil
	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/StationA/runs?state=running", "viewertok", nil))
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.TaskOnly) != 0 {
		t.Fatalf("running-filter task_only = %+v, want none", resp.TaskOnly)
	}
	if len(fake.taskQueries) != 0 {
		t.Fatalf("running filter issued task-only queries: %v", fake.taskQueries)
	}
}

func TestRouter_ListStationRuns_TaskOnlyDoesNotChangeRunPagination(t *testing.T) {
	fake := &fakeUpstream{
		runs: map[string]map[string]any{
			"run-1": {
				"run_id": "run-1", "task_id": "TASK-A", "station_id": "StationA",
				"state": "complete", "retry_index": float64(0),
			},
		},
		runsNextCursor: "next-page-token",
		taskList: []map[string]any{
			{"task_id": "HELD", "station_id": "StationA", "state": "accepted", "latest_retry_index": nil},
			{"task_id": "FAILED", "station_id": "StationA", "state": "failed", "latest_retry_index": nil},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/StationA/runs?cursor=page-2&sort=created_at&order=ASC&limit=1", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("listStationRuns = %d body=%s", rr.Code, rr.Body.String())
	}
	var resp RunsListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 1 || resp.Items[0]["run_id"] != "run-1" {
		t.Fatalf("run page items = %+v, want upstream page unchanged", resp.Items)
	}
	if resp.NextCursor != "next-page-token" {
		t.Errorf("next_cursor = %q, want upstream cursor unchanged", resp.NextCursor)
	}
	if len(resp.TaskOnly) != 2 {
		t.Errorf("task_only = %+v, want task activity alongside the requested run page", resp.TaskOnly)
	}
	if len(fake.runQueries) != 1 {
		t.Fatalf("run queries = %d, want one upstream run-list call", len(fake.runQueries))
	}
	q := fake.runQueries[0]
	for key, want := range map[string]string{
		"station_id": "StationA", "cursor": "page-2", "sort": "created_at",
		"order": "ASC", "limit": "1",
	} {
		if got := q.Get(key); got != want {
			t.Errorf("upstream run query %s = %q, want %q (all: %v)", key, got, want, q)
		}
	}
}

func TestRouter_ListStationRuns_TaskOnlyFailureIsBestEffort(t *testing.T) {
	fake := &fakeUpstream{taskListErr: errors.New("task list unavailable")}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/StationA/runs", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, task enrichment must not fail runs", rr.Code, rr.Body.String())
	}
	var resp RunsListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.TaskOnly == nil || len(resp.TaskOnly) != 0 {
		t.Fatalf("task_only = %#v, want empty on best-effort failure", resp.TaskOnly)
	}
}

func TestRouter_ListStationRuns_UnknownInstance(t *testing.T) {
	gw, _ := newTestGateway(t, &fakeUpstream{})
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/nope/stations/StationA/runs", "viewertok", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown instance, got %d", rr.Code)
	}
}

func TestRouter_ListStationRuns_Unauth(t *testing.T) {
	gw, _ := newTestGateway(t, &fakeUpstream{})
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/StationA/runs", "", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rr.Code)
	}
}

func TestRouter_StationRunsPageSizeInUIConfig(t *testing.T) {
	gw, _ := newTestGateway(t, &fakeUpstream{})
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("instances = %d", rr.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	ui, ok := resp["ui"].(map[string]any)
	if !ok {
		t.Fatal("missing ui in response")
	}
	if ps, _ := ui["station_runs_page_size"].(float64); ps != 50 {
		t.Errorf("expected station_runs_page_size=50, got %v", ui["station_runs_page_size"])
	}
	if pt, _ := ui["page_title"].(string); pt != "VeriProc Operator Console" {
		t.Errorf("expected default page_title, got %v", ui["page_title"])
	}
}

// TestRouter_PageTitleInUIConfig — the effective ui.page_title (configured
// or default) is served in the instances response's ui object.
func TestRouter_PageTitleInUIConfig(t *testing.T) {
	gw, _ := newTestGateway(t, &fakeUpstream{})
	gw.cfg.UI.PageTitle = "ADPP Processing Console"
	rt := gw.Router(nil)
	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("instances = %d", rr.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	ui, ok := resp["ui"].(map[string]any)
	if !ok {
		t.Fatal("missing ui in response")
	}
	if pt, _ := ui["page_title"].(string); pt != "ADPP Processing Console" {
		t.Errorf("expected configured page_title, got %v", ui["page_title"])
	}
}

type fakeFailingUpstream struct{ err error }

func (f *fakeFailingUpstream) Health(_ context.Context) error { return f.err }
func (f *fakeFailingUpstream) GetHealth(_ context.Context) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) Stations(_ context.Context) ([]StationListItem, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) StationsSummary(_ context.Context, _ time.Time) (StationsSummary, error) {
	return StationsSummary{}, f.err
}
func (f *fakeFailingUpstream) StationSummary(_ context.Context, _ string, _ time.Time) (StationSummary, error) {
	return StationSummary{}, f.err
}
func (f *fakeFailingUpstream) PauseStation(_ context.Context, _ string) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) UnpauseStation(_ context.Context, _ string) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) StationConfig(_ context.Context, _ string) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) SubmitTask(_ context.Context, _ map[string]any) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) GetTask(_ context.Context, _ string) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) RetryTask(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) ListTasks(_ context.Context, _ url.Values) ([]map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) ListRuns(_ context.Context, _ url.Values) (RunsListResponse, error) {
	return RunsListResponse{}, f.err
}
func (f *fakeFailingUpstream) ListTaskRuns(_ context.Context, _ string) ([]map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) GetRun(_ context.Context, _ string) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) ListRunJobs(_ context.Context, _ string) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) ListRunArtifacts(_ context.Context, _ string) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) RepublishRun(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) ListRunLogs(_ context.Context, _ string) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) CancelRun(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) DeleteRun(_ context.Context, _ string, _ bool) (map[string]any, error) {
	return nil, f.err
}
func (f *fakeFailingUpstream) DeleteTask(_ context.Context, _ string, _ bool) (map[string]any, error) {
	return nil, f.err
}

func TestRouter_ListStations(t *testing.T) {
	fake := &fakeUpstream{
		stations: []StationListItem{
			{StationID: "StationA", StationName: "Station A", Paused: true},
			{StationID: "StationB"},
		},
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)

	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("listStations = %d body=%s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Items []StationListItem `json:"items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 2 || resp.Items[0].StationID != "StationA" || !resp.Items[0].Paused || resp.Items[1].StationID != "StationB" {
		t.Fatalf("stations = %+v, want configured stations with paused state", resp.Items)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations", "", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated stations = %d, want 401", rr.Code)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/nope/stations", "viewertok", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown instance stations = %d, want 404", rr.Code)
	}
}

func TestRouter_ListInstanceRuns_MultiStation(t *testing.T) {
	fake := &fakeUpstream{
		summary: StationsSummary{Items: []StationSummary{{StationID: "StationA", Paused: true}}},
		runs: map[string]map[string]any{
			"run-1": {"run_id": "run-1", "task_id": "TASK-A", "station_id": "StationA"},
			"run-2": {"run_id": "run-2", "task_id": "TASK-B", "station_id": "StationB"},
			"run-3": {"run_id": "run-3", "task_id": "TASK-C", "station_id": "StationC"},
		},
		taskList: []map[string]any{
			{"task_id": "HELD-A", "station_id": "StationA", "state": "accepted", "latest_retry_index": nil},
			{"task_id": "HELD-B", "station_id": "StationB", "state": "accepted", "latest_retry_index": nil},
			{"task_id": "FAILED-C", "station_id": "StationC", "state": "failed", "latest_retry_index": nil, "failure_summary": "missing input"},
			{"task_id": "HAS-RUN-A", "station_id": "StationA", "state": "accepted", "latest_retry_index": float64(0)},
		},
		runsNextCursor: "next-multi",
	}
	gw, _ := newTestGateway(t, fake)
	rt := gw.Router(nil)

	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/runs?station_id=StationA&station_id=StationC&sort=created_at&order=ASC&limit=10&cursor=page-2", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("listInstanceRuns = %d body=%s", rr.Code, rr.Body.String())
	}
	var resp RunsListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("multi runs = %+v, want StationA and StationC items", resp.Items)
	}
	for _, item := range resp.Items {
		if sid, _ := item["station_id"].(string); sid == "StationB" {
			t.Errorf("StationB run leaked into multi-station response: %v", item)
		}
	}
	if resp.NextCursor != "next-multi" {
		t.Errorf("next_cursor = %q, want passthrough", resp.NextCursor)
	}
	if resp.Paused != nil {
		t.Errorf("paused = %v, want omitted for multi-station response", *resp.Paused)
	}
	if len(resp.TaskOnly) != 2 {
		t.Fatalf("task_only = %+v, want accepted StationA and failed StationC", resp.TaskOnly)
	}
	byTask := map[string]TaskOnlyActivity{}
	for _, item := range resp.TaskOnly {
		byTask[item.TaskID] = item
	}
	if got := byTask["HELD-A"]; got.StationID != "StationA" || got.State != "accepted" {
		t.Errorf("HELD-A task-only = %+v", got)
	}
	if got := byTask["FAILED-C"]; got.StationID != "StationC" || got.State != "failed" || got.FailureSummary != "missing input" {
		t.Errorf("FAILED-C task-only = %+v", got)
	}
	if _, leaked := byTask["HELD-B"]; leaked {
		t.Errorf("StationB task-only leaked: %+v", byTask)
	}
	if len(fake.runQueries) != 1 {
		t.Fatalf("run queries = %d, want one", len(fake.runQueries))
	}
	q := fake.runQueries[0]
	if got := q["station_id"]; len(got) != 2 || got[0] != "StationA" || got[1] != "StationC" {
		t.Errorf("upstream station_id = %v, want [StationA StationC]", got)
	}
	for key, want := range map[string]string{"sort": "created_at", "order": "ASC", "limit": "10", "cursor": "page-2"} {
		if got := q.Get(key); got != want {
			t.Errorf("upstream run query %s = %q, want %q", key, got, want)
		}
	}
	if len(fake.taskQueries) != 2 {
		t.Fatalf("task queries = %d, want accepted and failed lookups", len(fake.taskQueries))
	}
	for _, tq := range fake.taskQueries {
		if got := tq["station_id"]; len(got) != 2 || got[0] != "StationA" || got[1] != "StationC" {
			t.Errorf("upstream task station_id = %v, want [StationA StationC]", got)
		}
		if tq.Get("limit") != "200" {
			t.Errorf("upstream task limit = %q, want 200", tq.Get("limit"))
		}
	}

	// Single-station instance query returns paused and only that station's task-only activity.
	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/runs?station_id=StationA", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("single listInstanceRuns = %d body=%s", rr.Code, rr.Body.String())
	}
	resp = RunsListResponse{}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Paused == nil || !*resp.Paused {
		t.Fatalf("single paused = %v, want true", resp.Paused)
	}
	if len(resp.Items) != 1 || resp.Items[0]["station_id"] != "StationA" {
		t.Fatalf("single runs = %+v, want only StationA", resp.Items)
	}
	if len(resp.TaskOnly) != 1 || resp.TaskOnly[0].TaskID != "HELD-A" {
		t.Fatalf("single task_only = %+v, want only HELD-A", resp.TaskOnly)
	}

	// Legacy path-scoped endpoint keeps single-station compatibility.
	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/stations/StationA/runs?limit=10", "viewertok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("legacy listStationRuns = %d body=%s", rr.Code, rr.Body.String())
	}
	resp = RunsListResponse{}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 1 || resp.Items[0]["station_id"] != "StationA" || resp.Paused == nil || !*resp.Paused {
		t.Fatalf("legacy response = %+v, want StationA run with paused", resp)
	}
}

func TestRouter_ListInstanceRuns_ValidationAndErrors(t *testing.T) {
	gw, _ := newTestGateway(t, &fakeUpstream{})
	rt := gw.Router(nil)

	rr := httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/runs", "viewertok", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("missing station_id = %d body=%s, want 400", rr.Code, rr.Body.String())
	}
	var errResp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &errResp); err != nil {
		t.Fatal(err)
	}
	if errResp.Error.Code != "invalid_request" {
		t.Errorf("error code = %q, want invalid_request", errResp.Error.Code)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/runs?station_id=", "viewertok", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("empty station_id = %d, want 400", rr.Code)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/nope/runs?station_id=StationA", "viewertok", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown instance runs = %d, want 404", rr.Code)
	}

	rr = httptest.NewRecorder()
	rt.ServeHTTP(rr, authedRequest("GET", "/api/console/instances/vp1/runs?station_id=StationA", "", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated runs = %d, want 401", rr.Code)
	}
}
