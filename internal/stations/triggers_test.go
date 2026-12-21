package stations_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/triggers"
)

func TestLoader_AcceptsValidTriggers(t *testing.T) {
	def := stations.Definition{
		StationID:   "WATCH",
		StationName: "Watcher",
		Execution:   stations.Execution{Mode: "local", Executable: "./run.sh"},
		Triggers: []triggers.Trigger{
			{ID: " daily-scan ", Schedule: "0 0 16 * * *", Window: triggers.Window{Span: "336h", EndOffset: "24h"}},
			{ID: "cams", Schedule: "30 9,21 * * * *", Concurrency: "allow", Missed: "once", Args: []string{"--soft"}, Env: map[string]string{"SCAN_MODE": "scheduled"}},
		},
	}
	spec, err := stations.SpecFromDefinition(def)
	if err != nil {
		t.Fatalf("SpecFromDefinition: %v", err)
	}
	if len(spec.Triggers) != 2 {
		t.Fatalf("triggers = %d, want 2", len(spec.Triggers))
	}
	if spec.Triggers[0].ID != "daily-scan" {
		t.Fatalf("normalized id = %q", spec.Triggers[0].ID)
	}
	if !spec.Triggers[0].ForceEnabled() {
		t.Fatal("absent force should default to true")
	}
}

func TestLoader_RejectsDuplicateTriggerID(t *testing.T) {
	def := stations.Definition{
		StationID: "WATCH", StationName: "Watcher",
		Triggers: []triggers.Trigger{
			{ID: "scan", Schedule: "*/5 * * * * *"},
			{ID: "scan", Schedule: "*/10 * * * * *"},
		},
	}
	if _, err := stations.SpecFromDefinition(def); err == nil || !strings.Contains(err.Error(), "duplicate trigger id") {
		t.Fatalf("err = %v, want duplicate trigger id", err)
	}
}

func TestLoader_RejectsInvalidTriggerSettings(t *testing.T) {
	cases := []struct {
		name string
		tr   triggers.Trigger
		want string
	}{
		{"policy", triggers.Trigger{ID: "x", Schedule: "*/5 * * * * *", Concurrency: "serialize"}, "concurrency"},
		{"span", triggers.Trigger{ID: "x", Schedule: "*/5 * * * * *", Window: triggers.Window{Span: "-1h"}}, "span"},
		{"reserved env", triggers.Trigger{ID: "x", Schedule: "*/5 * * * * *", Env: map[string]string{"VERIPROC_WINDOW_START": "x"}}, "VERIPROC_"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := stations.Definition{
				StationID: "WATCH", StationName: "Watcher",
				Triggers: []triggers.Trigger{tc.tr},
			}
			_, err := stations.SpecFromDefinition(def)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestLoader_TriggerEditChangesRevisionHash(t *testing.T) {
	base := stations.Definition{
		StationID: "WATCH", StationName: "Watcher",
		Triggers: []triggers.Trigger{{ID: "scan", Schedule: "*/5 * * * * *"}},
	}
	spec, err := stations.SpecFromDefinition(base)
	if err != nil {
		t.Fatalf("SpecFromDefinition: %v", err)
	}
	edited := base
	edited.Triggers = []triggers.Trigger{{ID: "scan", Schedule: "*/10 * * * * *"}}
	editSpec, err := stations.SpecFromDefinition(edited)
	if err != nil {
		t.Fatalf("SpecFromDefinition edited: %v", err)
	}
	if spec.ContentHash == editSpec.ContentHash {
		t.Fatal("trigger edit did not change station content hash")
	}
}

func TestConfigView_IncludesTriggers(t *testing.T) {
	ctx := context.Background()
	def := stations.Definition{
		StationID: "WATCH", StationName: "Watcher",
		Description: "watcher",
		Triggers: []triggers.Trigger{
			{ID: "scan", Schedule: "0 0 16 * * *", Window: triggers.Window{Span: "336h", EndOffset: "24h"}},
		},
	}
	spec, err := stations.SpecFromDefinition(def)
	if err != nil {
		t.Fatalf("SpecFromDefinition: %v", err)
	}
	st := openStore(t)
	reg := stations.NewRegistry()
	if err := reg.Seed(ctx, st, spec); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	svc := stations.NewService(st, nil)
	svc.SetConfigSource(reg, reg, nil, nil)
	view, err := svc.ConfigView(ctx, "WATCH")
	if err != nil {
		t.Fatalf("ConfigView: %v", err)
	}
	doc := view.Config.(map[string]any)
	raw, ok := doc["triggers"].([]any)
	if !ok || len(raw) != 1 {
		t.Fatalf("triggers = %#v, want one trigger", doc["triggers"])
	}
	tr := raw[0].(map[string]any)
	if tr["id"] != "scan" || tr["schedule"] != "0 0 16 * * *" {
		t.Fatalf("trigger = %#v", tr)
	}
}

func TestRegistry_SeedsDeclaredTriggersSnapshot(t *testing.T) {
	ctx := context.Background()
	def := stations.Definition{
		StationID: "WATCH", StationName: "Watcher",
		Triggers: []triggers.Trigger{{ID: "scan", Schedule: "*/5 * * * * *"}},
	}
	spec, err := stations.SpecFromDefinition(def)
	if err != nil {
		t.Fatalf("SpecFromDefinition: %v", err)
	}
	st := openStore(t)
	reg := stations.NewRegistry()
	if err := reg.Seed(ctx, st, spec); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	rec, err := st.Stations().Get(ctx, "rev-WATCH-"+shortHashForTest(spec.ContentHash))
	if err != nil {
		t.Fatalf("station revision: %v", err)
	}
	if !strings.Contains(rec.DeclaredTriggers, `"scan"`) {
		t.Fatalf("declared_triggers = %q", rec.DeclaredTriggers)
	}
	_ = time.Second
}

func shortHashForTest(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[len(s)-12:]
}

var _ = store.ErrNotFound
