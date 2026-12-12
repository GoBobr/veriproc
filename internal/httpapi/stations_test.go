package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/auth"
	"github.com/gobobr/veriproc/internal/config"
	"github.com/gobobr/veriproc/internal/executor"
	"github.com/gobobr/veriproc/internal/health"
	"github.com/gobobr/veriproc/internal/httpapi"
	runspkg "github.com/gobobr/veriproc/internal/runs"
	stationssvc "github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/tasks"
)

type stationAPI struct {
	srv      *httptest.Server
	st       *store.Store
	tasks    *tasks.Service
	runs     *runspkg.Service
	dispatch *runspkg.Dispatcher
	tok      string
	tok2     string
}

func newStationAPI(t *testing.T, withAuth bool) *stationAPI {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "stations-api.db")
	st, err := store.Open("sqlite://" + dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := store.Migrate(context.Background(), st); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	reg := stationssvc.NewRegistry()
	if err := reg.Seed(context.Background(), st,
		stationssvc.Spec{StationID: "SCENE-L2", StationName: "SCE_2",
			ContentHash: "sha256:scene-l2", SchemaVersion: "veriproc.station/v1"},
	); err != nil {
		t.Fatalf("seed: %v", err)
	}
	taskN := 0
	taskIDs := func() string { taskN++; return fmt.Sprintf("%06x", taskN) }
	runN := 0
	runIDs := func() string { runN++; return "run-" + strconv.Itoa(runN) }
	now := time.Date(2025, 7, 3, 11, 50, 0, 0, time.UTC)
	tsvc := tasks.NewService(st, reg, func() time.Time { return now }, taskIDs)
	exec := executor.NewStubExecutor(func() time.Time { return now })
	rsvc := runspkg.NewService(runspkg.Config{
		Store: st, Executors: executor.NewSingleExecutorRegistry(exec), Resolver: reg,
		WorkingRootBase: t.TempDir(),
		Clock:           func() time.Time { return now },
		IDFactory:       runIDs,
	})
	ssvc := stationssvc.NewService(st, func() time.Time { return now })
	disp := runspkg.NewDispatcher(rsvc, time.Millisecond, zerolog.Nop())
	deps := httpapi.Deps{
		Config:   &config.Config{InstanceID: "test"},
		Health:   health.NewAggregator(time.Second),
		Logger:   zerolog.Nop(),
		Tasks:    tsvc,
		Runs:     rsvc,
		Stations: ssvc,
	}
	if withAuth {
		deps.Authn = auth.NewStaticAuthenticator(map[string]auth.Principal{
			"op-secret":     {Subject: "alice", Role: auth.RoleOperator},
			"reader-secret": {Subject: "bob", Role: auth.RoleReader},
		})
		deps.Quota = auth.NewQuotaEnforcer(time.Now)
	}
	srv := httptest.NewServer(httpapi.NewRouter(deps))
	t.Cleanup(func() { srv.Close(); _ = st.Close() })
	return &stationAPI{srv: srv, st: st, tasks: tsvc, runs: rsvc, dispatch: disp, tok: "op-secret", tok2: "reader-secret"}
}

func (a *stationAPI) submitOne(t *testing.T) string {
	t.Helper()
	res, err := a.tasks.Submit(context.Background(), tasks.SubmitInput{
		Destination: tasks.Destination{StationID: "SCENE-L2"},
		Window: tasks.Window{
			Start: time.Date(2025, 7, 3, 11, 15, 0, 0, time.UTC),
			End:   time.Date(2025, 7, 3, 11, 30, 0, 0, time.UTC),
		},
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	return res.Task.TaskID
}

func (a *stationAPI) tickN(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := a.dispatch.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", i, err)
		}
	}
}

func doReqJSONMap(t *testing.T, method, url, token string) (*http.Response, map[string]any) {
	t.Helper()
	resp, body := doReq(t, method, url, token)
	out := map[string]any{}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode body: %v body=%s", err, body)
		}
	}
	return resp, out
}

func TestAPI_Stations_ListAndSummary(t *testing.T) {
	a := newStationAPI(t, false)
	completedTaskID := a.submitOne(t)
	a.tickN(t, 6)
	queuedTaskID := a.submitOne(t)

	resp, body := getJSONMap(t, a.srv, "/api/v1/stations")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", resp.StatusCode, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	station := items[0].(map[string]any)
	if station["station_id"] != "SCENE-L2" {
		t.Fatalf("station_id = %v", station["station_id"])
	}
	if station["paused"] != false {
		t.Fatalf("paused = %v, want false", station["paused"])
	}

	since := time.Date(2025, 7, 3, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	taskCreatedAt := func(taskID string) string {
		t.Helper()
		rec, err := a.st.Tasks().Get(context.Background(), taskID)
		if err != nil {
			t.Fatalf("get task %s: %v", taskID, err)
		}
		return rec.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	resp, body = getJSONMap(t, a.srv, "/api/v1/stations/summary?since="+since)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("summary status = %d body=%v", resp.StatusCode, body)
	}
	items, _ = body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("summary items = %d, want 1", len(items))
	}
	summary := items[0].(map[string]any)
	if got := int(summary["queued_count"].(float64)); got != 1 {
		t.Fatalf("queued_count = %d, want 1", got)
	}
	counts := summary["counts"].(map[string]any)
	if got := int(counts["success"].(float64)); got != 1 {
		t.Fatalf("success count = %d, want 1", got)
	}
	slots, _ := summary["slots"].([]any)
	if len(slots) == 0 {
		t.Fatalf("expected at least one summary slot")
	}
	seenCompletedTask := false
	seenQueuedTask := false
	for _, raw := range slots {
		slot := raw.(map[string]any)
		if slot["task_id"] == completedTaskID {
			seenCompletedTask = true
			// Real r0 slots still carry their run identity on the wire.
			if got, present := slot["retry_index"]; !present || got != float64(0) {
				t.Fatalf("run-backed r0 retry_index = %#v (present=%v), want 0", got, present)
			}
			if slot["run_id"] == nil {
				t.Fatalf("run-backed slot missing run_id: %v", slot)
			}
			if got := slot["task_created_at"]; got != taskCreatedAt(completedTaskID) {
				t.Fatalf("run-backed task_created_at = %#v, want %q", got, taskCreatedAt(completedTaskID))
			}
		}
		if slot["task_id"] == queuedTaskID {
			seenQueuedTask = true
			if slot["kind"] != "queued" || slot["state"] != "accepted" {
				t.Fatalf("queued task slot = %v, want queued/accepted task-only occupancy", slot)
			}
			if slot["run_id"] != nil || slot["retry_index"] != nil {
				t.Fatalf("task-only slot must not have run identity: %v", slot)
			}
			if got := slot["task_created_at"]; got != taskCreatedAt(queuedTaskID) {
				t.Fatalf("task-only task_created_at = %#v, want %q", got, taskCreatedAt(queuedTaskID))
			}
		}
	}
	if !seenCompletedTask {
		t.Fatalf("completed task %s not present in slots: %v", completedTaskID, slots)
	}
	if !seenQueuedTask {
		t.Fatalf("queued task %s not present in slots: %v", queuedTaskID, slots)
	}

	resp, body = getJSONMap(t, a.srv, "/api/v1/stations/SCENE-L2/summary?since="+since)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("station summary status = %d body=%v", resp.StatusCode, body)
	}
	stationSummary := body["station"].(map[string]any)
	if stationSummary["station_id"] != "SCENE-L2" {
		t.Fatalf("station summary station_id = %v", stationSummary["station_id"])
	}
}

func TestAPI_Stations_PauseUnpause_AuthAndDispatch(t *testing.T) {
	a := newStationAPI(t, true)

	resp, body := doReqJSONMap(t, "POST", a.srv.URL+"/api/v1/stations/SCENE-L2/pause", a.tok2)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("reader pause status = %d body=%v, want 403", resp.StatusCode, body)
	}
	if code := errCode(t, mustJSONBody(t, body)); code != "unauthorized" {
		t.Fatalf("reader pause code = %s, want unauthorized", code)
	}

	resp, body = doReqJSONMap(t, "POST", a.srv.URL+"/api/v1/stations/SCENE-L2/pause", a.tok)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("operator pause status = %d body=%v", resp.StatusCode, body)
	}
	if body["paused"] != true {
		t.Fatalf("paused = %v, want true", body["paused"])
	}

	resp, body = doReqJSONMap(t, "POST", a.srv.URL+"/api/v1/stations/UNKNOWN/pause", a.tok)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown station pause status = %d body=%v, want 400", resp.StatusCode, body)
	}
	if code := errCode(t, mustJSONBody(t, body)); code != "unknown_station" {
		t.Fatalf("unknown station pause code = %s, want unknown_station", code)
	}

	taskID := a.submitOne(t)
	a.tickN(t, 1)
	taskRec, err := a.st.Tasks().Get(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if taskRec.State != "accepted" {
		t.Fatalf("paused task state = %s, want accepted", taskRec.State)
	}
	if taskRec.LatestRetryIndex.Valid {
		t.Fatalf("paused task acquired retry index %d, want no run", taskRec.LatestRetryIndex.Int64)
	}

	since := time.Date(2025, 7, 3, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	resp, body = doReqJSONMap(t, "GET", a.srv.URL+"/api/v1/stations/SCENE-L2/summary?since="+since, a.tok)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("paused summary status = %d body=%v", resp.StatusCode, body)
	}
	summary := body["station"].(map[string]any)
	if got := int(summary["queued_count"].(float64)); got != 1 {
		t.Fatalf("paused queued_count = %d, want 1", got)
	}
	slots, _ := summary["slots"].([]any)
	foundHeld := false
	for _, raw := range slots {
		slot := raw.(map[string]any)
		if slot["task_id"] != taskID {
			continue
		}
		foundHeld = true
		if slot["kind"] != "queued" || slot["state"] != "accepted" {
			t.Fatalf("held task slot = %v, want queued/accepted", slot)
		}
		if slot["run_id"] != nil || slot["retry_index"] != nil {
			t.Fatalf("held task slot must have no run identity: %v", slot)
		}
	}
	if !foundHeld {
		t.Fatalf("held task %s missing from paused summary slots: %v", taskID, slots)
	}
	counts := summary["counts"].(map[string]any)
	if got := int(counts["failure"].(float64)); got != 0 {
		t.Fatalf("paused failure count = %d, want 0", got)
	}

	resp, body = doReqJSONMap(t, "POST", a.srv.URL+"/api/v1/stations/SCENE-L2/unpause", a.tok)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("operator unpause status = %d body=%v", resp.StatusCode, body)
	}
	if body["paused"] != false {
		t.Fatalf("paused = %v, want false", body["paused"])
	}
	a.tickN(t, 1)
	taskRec, err = a.st.Tasks().Get(context.Background(), taskID)
	if err != nil {
		t.Fatalf("get task after unpause: %v", err)
	}
	if !taskRec.LatestRetryIndex.Valid {
		t.Fatalf("task has no run after unpause")
	}
	runRec, err := a.st.Runs().Get(context.Background(), taskRec.LatestRunID)
	if err != nil {
		t.Fatalf("get run after unpause: %v", err)
	}
	if runRec.State == "ready" {
		t.Fatalf("run remained ready after unpause")
	}
}

func mustJSONBody(t *testing.T, body map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	return raw
}
