package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/auth"
	"github.com/gobobr/veriproc/internal/config"
	"github.com/gobobr/veriproc/internal/health"
	"github.com/gobobr/veriproc/internal/httpapi"
	"github.com/gobobr/veriproc/internal/retention"
	"github.com/gobobr/veriproc/internal/store"
)

func newRetentionAPI(t *testing.T, withAuth bool) (*httptest.Server, *store.Store, string) {
	return newRetentionAPIWithConfig(t, withAuth, nil)
}

func newRetentionAPIWithConfig(t *testing.T, withAuth bool, mutate func(cfg *config.Config)) (*httptest.Server, *store.Store, string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open("sqlite://" + filepath.Join(t.TempDir(), "retapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx, st); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(t.TempDir(), "working")
	cfg := &config.Config{
		InstanceID: "test",
		Storage:    config.PathsConfig{WorkingRootBase: base},
		Retention: &config.RetentionConfig{
			SchedulerEnabled: boolPtr(false),
			WorkingRoots:     &config.WorkingRootsRetention{Period: "24h"},
		},
	}
	if mutate != nil {
		mutate(cfg)
	}
	svc := retention.New(retention.Config{
		Store: st, Config: cfg, Logger: zerolog.Nop(),
		Clock: func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) },
	})
	deps := httpapi.Deps{
		Config: &config.Config{InstanceID: "test"},
		Health: health.NewAggregator(time.Second),
		Logger: zerolog.Nop(),
	}
	deps.Retention = svc
	if withAuth {
		deps.Authn = auth.NewStaticAuthenticator(map[string]auth.Principal{
			"op-secret":     {Subject: "alice", Role: auth.RoleOperator},
			"reader-secret": {Subject: "bob", Role: auth.RoleReader},
		})
	}
	srv := httptest.NewServer(httpapi.NewRouter(deps))
	t.Cleanup(func() { srv.Close(); _ = st.Close() })

	if err := st.Stations().Insert(ctx, &store.StationRevisionRecord{
		RevisionID: "rev-S", StationID: "S", StationName: "S",
		ContentHash: "h", SchemaVersion: "v1",
	}); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	if err := st.Tasks().Insert(ctx, &store.TaskRecord{
		TaskID: "t-old", SchemaVersion: "v1", DestinationStationID: "S",
		WindowStart: created.Add(-time.Hour), WindowEnd: created,
		ClientMetadata: json.RawMessage(`{}`), RoutingContent: json.RawMessage(`{}`),
		RoutingContentHash: "rh", SubmissionOrigin: "client", State: "completed", CreatedAt: created,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Runs().Insert(ctx, &store.RunRecord{
		RunID: "r-old", TaskID: "t-old", StationRevisionID: "rev-S",
		RetryIndex: 0, WorkingRoot: filepath.Join(base, "r-old"), State: "complete", Canonicality: "canonical",
	}); err != nil {
		t.Fatal(err)
	}
	return srv, st, base
}

func boolPtr(v bool) *bool { return &v }

func TestRetentionAPI_DryRunUnknownFieldAndAuth(t *testing.T) {
	srv, st, base := newRetentionAPI(t, true)

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/maintenance/retention", strings.NewReader(`{"dry_run":true}`))
	req.Header.Set("Authorization", "Bearer op-secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	rep := decodeReport(t, resp.Body)
	if rep["dry_run"] != true || rep["tasks_removed"].(float64) != 1 {
		t.Fatalf("report = %#v", rep)
	}
	roots, _ := rep["working_roots"].([]any)
	if len(roots) != 1 || roots[0] != filepath.Join(base, "r-old") {
		t.Fatalf("working_roots = %#v", roots)
	}
	if _, err := st.Tasks().Get(context.Background(), "t-old"); err != nil {
		t.Fatalf("dry-run mutated task: %v", err)
	}

	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/v1/maintenance/retention", strings.NewReader(`{"unknown":1}`))
	req.Header.Set("Authorization", "Bearer op-secret")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest || errCode(t, body2) != "invalid_request" {
		t.Fatalf("unknown field status=%d body=%s", resp2.StatusCode, body2)
	}

	// No token -> 401; reader -> 403; operator -> 200.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/v1/maintenance/retention", strings.NewReader(`{"dry_run":true}`))
	resp3, _ := http.DefaultClient.Do(req)
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token status = %d", resp3.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/v1/maintenance/retention", strings.NewReader(`{"dry_run":true}`))
	req.Header.Set("Authorization", "Bearer reader-secret")
	resp4, _ := http.DefaultClient.Do(req)
	resp4.Body.Close()
	if resp4.StatusCode != http.StatusForbidden {
		t.Fatalf("reader status = %d", resp4.StatusCode)
	}
}

func TestRetentionAPI_OnDemandExecutes(t *testing.T) {
	srv, st, _ := newRetentionAPI(t, false)
	resp, err := http.Post(srv.URL+"/api/v1/maintenance/retention", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	rep := decodeReport(t, resp.Body)
	if rep["tasks_removed"].(float64) != 1 {
		t.Fatalf("report = %#v", rep)
	}
	if _, err := st.Tasks().Get(context.Background(), "t-old"); err == nil {
		t.Fatal("on-demand sweep did not remove task")
	}
}

func TestRetentionAPI_PreflightFailureReturnsUnavailable(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, st, _ := newRetentionAPIWithConfig(t, false, func(cfg *config.Config) {
		cfg.Storage.LogDir = blocked
	})

	resp, err := http.Post(srv.URL+"/api/v1/maintenance/retention", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || errCode(t, body) != "dependency_unavailable" {
		t.Fatalf("preflight status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "retention infrastructure preflight failed") ||
		!strings.Contains(string(body), "audit log") ||
		!strings.Contains(string(body), "not writable") {
		t.Fatalf("preflight error body = %s", body)
	}
	if _, err := st.Tasks().Get(context.Background(), "t-old"); err != nil {
		t.Fatalf("preflight failure removed task: %v", err)
	}
	if list, err := st.CleanupIntents().List(context.Background()); err != nil || len(list) != 0 {
		t.Fatalf("preflight failure created intents: list=%+v err=%v", list, err)
	}

	resp, err = http.Post(srv.URL+"/api/v1/maintenance/retention", "application/json", strings.NewReader(`{"dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dry-run status = %d", resp.StatusCode)
	}
	rep := decodeReport(t, resp.Body)
	if rep["tasks_removed"].(float64) != 1 {
		t.Fatalf("dry-run report = %#v", rep)
	}
}

func retentionIntPtr(v int) *int { return &v }

func TestRetentionAPI_WorkingRootOverridesPeriodAndKeepLast(t *testing.T) {
	srv, st, _ := newRetentionAPIWithConfig(t, false, func(cfg *config.Config) {
		cfg.Retention.WorkingRoots.Overrides = []config.WorkingRootRetentionOverride{
			{StationID: "S", Period: "48h", KeepLast: retentionIntPtr(1)},
		}
	})
	resp, err := http.Post(srv.URL+"/api/v1/maintenance/retention", "application/json", strings.NewReader(`{"dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	rep := decodeReport(t, resp.Body)
	if rep["tasks_removed"].(float64) != 0 {
		t.Fatalf("keep_last protected task was selected: %#v", rep)
	}
	skipped, _ := rep["skipped"].([]any)
	if len(skipped) != 1 {
		t.Fatalf("skipped = %#v", rep["skipped"])
	}
	item, _ := skipped[0].(map[string]any)
	if item["station_id"] != "S" || item["task_id"] != "t-old" || item["reason"] != "keep_last" {
		t.Fatalf("skipped item = %#v", item)
	}
	stations, _ := rep["stations"].([]any)
	if len(stations) != 1 {
		t.Fatalf("stations = %#v", rep["stations"])
	}
	sr, _ := stations[0].(map[string]any)
	if sr["period"] != "48h0m0s" || sr["skipped"].(float64) != 1 {
		t.Fatalf("station summary = %#v", sr)
	}
	if _, err := st.Tasks().Get(context.Background(), "t-old"); err != nil {
		t.Fatalf("dry-run mutated task: %v", err)
	}
	if list, err := st.CleanupIntents().List(context.Background()); err != nil || len(list) != 0 {
		t.Fatalf("dry-run created intents: list=%+v err=%v", list, err)
	}
}
