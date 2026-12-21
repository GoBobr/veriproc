package stations_test

import (
	"context"
	"strings"
	"testing"

	"github.com/gobobr/veriproc/internal/stations"
)

func boolPtr(v bool) *bool { return &v }

func TestLoader_StationRetentionOverride(t *testing.T) {
	def := stations.Definition{
		StationID: "FAST", StationName: "Fast",
		Retention: &stations.StationRetention{Period: "24h"},
	}
	spec, err := stations.SpecFromDefinition(def)
	if err != nil {
		t.Fatalf("SpecFromDefinition: %v", err)
	}
	if spec.Retention == nil || spec.Retention.Period != "24h" {
		t.Fatalf("retention = %#v", spec.Retention)
	}
	edited := def
	edited.Retention = &stations.StationRetention{Period: "48h"}
	editSpec, err := stations.SpecFromDefinition(edited)
	if err != nil {
		t.Fatal(err)
	}
	if spec.ContentHash == editSpec.ContentHash {
		t.Fatal("retention edit did not change content hash")
	}

	optOut := stations.Definition{
		StationID: "KEEP", StationName: "Keep",
		Retention: &stations.StationRetention{Enabled: boolPtr(false)},
	}
	if _, err := stations.SpecFromDefinition(optOut); err != nil {
		t.Fatalf("enabled:false override should validate: %v", err)
	}

	for _, bad := range []string{"0", "-1h", "bogus"} {
		d := stations.Definition{
			StationID: "BAD", StationName: "Bad",
			Retention: &stations.StationRetention{Period: bad},
		}
		if _, err := stations.SpecFromDefinition(d); err == nil || !strings.Contains(err.Error(), "retention.period") {
			t.Fatalf("period %q err = %v", bad, err)
		}
	}
}

func TestConfigView_IncludesRetentionOverride(t *testing.T) {
	ctx := context.Background()
	spec, err := stations.SpecFromDefinition(stations.Definition{
		StationID: "FAST", StationName: "Fast",
		Retention: &stations.StationRetention{Period: "14d"},
	})
	if err != nil {
		t.Fatal(err)
	}
	st := openStore(t)
	reg := stations.NewRegistry()
	if err := reg.Seed(ctx, st, spec); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	ov := reg.RetentionOverrides()
	if got, ok := ov["FAST"]; !ok || got.Period != "14d" {
		t.Fatalf("overrides = %#v", ov)
	}
	svc := stations.NewService(st, nil)
	svc.SetConfigSource(reg, reg, nil, nil)
	view, err := svc.ConfigView(ctx, "FAST")
	if err != nil {
		t.Fatalf("ConfigView: %v", err)
	}
	doc := view.Config.(map[string]any)
	ret, ok := doc["retention"].(map[string]any)
	if !ok || ret["period"] != "14d" {
		t.Fatalf("config view retention = %#v", doc["retention"])
	}
}
