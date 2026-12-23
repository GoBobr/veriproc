package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loadYAML(t *testing.T, yaml string) (*Config, error) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "instance.yaml")
	if err := os.WriteFile(p, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load([]string{"--config", p}, nil)
}

func TestRetentionConfig_ActivationAndValidation(t *testing.T) {
	cfg, err := loadYAML(t, `instance_id: test
rolling_archives:
  legacy:
    path: /tmp/legacy
    retention: keep-fixtures
    mode: read_only
`)
	if err != nil {
		t.Fatalf("legacy scalar should validate: %v", err)
	}
	if cfg.RollingArchives["legacy"].Retention.IsLegacy() != true {
		t.Fatal("legacy label not recognized")
	}

	if _, err := loadYAML(t, `instance_id: test
rolling_archives:
  ra:
    path: /tmp/ra
    mode: read_write
    retention: {period: 14d}
`); err == nil || !strings.Contains(err.Error(), "retention.schedule") {
		t.Fatalf("active rolling policy without schedule err = %v", err)
	}

	if _, err := loadYAML(t, `instance_id: test
rolling_archives:
  ro:
    path: /tmp/ro
    mode: read_only
    retention: {period: 14d}
retention:
  schedule: "0 0 3 * * *"
  scheduler_enabled: false
`); err == nil || !strings.Contains(strings.ToLower(err.Error()), "read-only") {
		t.Fatalf("read-only active policy err = %v", err)
	}

	cfg, err = loadYAML(t, `instance_id: test
retention:
  scheduler_enabled: false
  working_roots: {period: 14d}
`)
	if err != nil {
		t.Fatalf("disabled scheduler with missing schedule should validate: %v", err)
	}
	if cfg.RetentionSchedulerEnabled() {
		t.Fatal("scheduler should be disabled")
	}
	period, ok, err := cfg.RetentionWorkingRootPeriod()
	if err != nil || !ok || period != 14*24*time.Hour {
		t.Fatalf("period = %v ok=%v err=%v", period, ok, err)
	}

	for _, bad := range []string{"0", "-1h", "nope"} {
		_, err := loadYAML(t, `instance_id: test
retention:
  schedule: "0 0 3 * * *"
  working_roots: {period: "`+bad+`"}
`)
		if err == nil || !strings.Contains(err.Error(), "period") {
			t.Fatalf("invalid period %q err = %v", bad, err)
		}
	}
	if _, err := loadYAML(t, `instance_id: test
retention:
  schedule: "bad cron"
  scheduler_enabled: false
`); err == nil || !strings.Contains(err.Error(), "retention.schedule") {
		t.Fatalf("invalid schedule err = %v", err)
	}
}

func TestRetentionConfig_RollingOverridesAndKeepLast(t *testing.T) {
	cfg, err := loadYAML(t, `instance_id: test
retention:
  schedule: "0 0 3 * * *"
  scheduler_enabled: false
rolling_archives:
  ra:
    path: /tmp/ra
    mode: read_write
    retention:
      enabled: true
      period: 14d
      basis: mtime
      keep_last: 2
      overrides:
        - glob: "*SRFMAP_AX*"
          period: 400d
          keep_last: 1
        - glob: "*WATREF_AX*"
          keep_last: 3
`)
	if err != nil {
		t.Fatalf("valid overrides rejected: %v", err)
	}
	r := cfg.RollingArchives["ra"].Retention
	if r.KeepLastValue() != 2 {
		t.Fatalf("top-level keep_last = %d, want 2", r.KeepLastValue())
	}
	if len(r.Overrides) != 2 {
		t.Fatalf("overrides = %+v", r.Overrides)
	}
	if r.Overrides[0].Glob != "*SRFMAP_AX*" || r.Overrides[0].Period != "400d" || r.Overrides[0].KeepLast == nil || *r.Overrides[0].KeepLast != 1 {
		t.Fatalf("override[0] = %+v", r.Overrides[0])
	}
	if r.Overrides[1].Glob != "*WATREF_AX*" || r.Overrides[1].Period != "" || r.Overrides[1].KeepLast == nil || *r.Overrides[1].KeepLast != 3 {
		t.Fatalf("override[1] = %+v", r.Overrides[1])
	}

	cases := []struct {
		name string
		body string
		want string
	}{
		{"negative top keep_last", "      keep_last: -1\n", "keep_last"},
		{"negative override keep_last", "      overrides:\n        - glob: \"*X*\"\n          keep_last: -2\n", "keep_last"},
		{"empty glob", "      overrides:\n        - glob: \"\"\n          keep_last: 1\n", "glob"},
		{"malformed glob", "      overrides:\n        - glob: \"[bad\"\n          keep_last: 1\n", "glob"},
		{"invalid override period", "      overrides:\n        - glob: \"*X*\"\n          period: nope\n", "period"},
	}
	for _, tc := range cases {
		_, err := loadYAML(t, `instance_id: test
retention:
  schedule: "0 0 3 * * *"
  scheduler_enabled: false
rolling_archives:
  ra:
    path: /tmp/ra
    mode: read_write
    retention:
      enabled: true
      period: 14d
`+tc.body)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want containing %q", tc.name, err, tc.want)
		}
	}
}

func intPtr(v int) *int { return &v }

func TestRetentionConfig_WorkingRootOverrides(t *testing.T) {
	cfg, err := loadYAML(t, `instance_id: test
retention:
  schedule: "0 0 3 * * *"
  scheduler_enabled: false
  working_roots:
    period: 14d
    overrides:
      - station_id: watch
        period: 2d
        keep_last: 3
      - station_id: camsp
        period: 14d
      - station_id: s_ich
        keep_last: 2
`)
	if err != nil {
		t.Fatalf("valid working-root overrides rejected: %v", err)
	}
	wr := cfg.Retention.WorkingRoots
	if len(wr.Overrides) != 3 {
		t.Fatalf("overrides = %+v", wr.Overrides)
	}
	watch, ok := wr.OverrideForStation("watch")
	if !ok || watch.Period != "2d" || watch.KeepLast == nil || *watch.KeepLast != 3 {
		t.Fatalf("watch override = %+v ok=%v", watch, ok)
	}
	camsp, ok := wr.OverrideForStation("camsp")
	if !ok || camsp.Period != "14d" || camsp.KeepLast != nil {
		t.Fatalf("camsp override = %+v ok=%v", camsp, ok)
	}
	if _, ok := wr.OverrideForStation("missing"); ok {
		t.Fatal("missing override unexpectedly found")
	}

	cases := []struct {
		name string
		body string
		want string
	}{
		{"empty station_id", "      - station_id: \"\"\n        keep_last: 1\n", "station_id"},
		{"duplicate station_id", "      - station_id: watch\n        keep_last: 1\n      - station_id: watch\n        keep_last: 2\n", "station_id"},
		{"invalid period", "      - station_id: watch\n        period: nope\n", "period"},
		{"negative keep_last", "      - station_id: watch\n        keep_last: -1\n", "keep_last"},
		{"empty override", "      - station_id: watch\n", "period or keep_last"},
	}
	for _, tc := range cases {
		_, err := loadYAML(t, `instance_id: test
retention:
  schedule: "0 0 3 * * *"
  scheduler_enabled: false
  working_roots:
    period: 14d
    overrides:
`+tc.body)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want containing %q", tc.name, err, tc.want)
		}
	}

	if _, err := loadYAML(t, `instance_id: test
retention:
  schedule: "0 0 3 * * *"
  scheduler_enabled: false
  working_roots:
    enabled: false
    period: 14d
    overrides:
      - station_id: watch
        keep_last: 1
`); err == nil || !strings.Contains(err.Error(), "requires central retention.working_roots enabled") {
		t.Fatalf("disabled working_roots override err = %v", err)
	}
}

func TestRetentionConfig_LogDirValidation(t *testing.T) {
	base := t.TempDir()
	if _, err := loadYAML(t, `instance_id: test
storage:
  working_root_base: `+base+`/work
  log_dir: `+base+`/work/logs
retention:
  schedule: "0 0 3 * * *"
  working_roots: {period: 14d}
`); err == nil || !strings.Contains(err.Error(), "storage.log_dir") {
		t.Fatalf("log dir inside working root err = %v", err)
	}
	archive := base + "/archive"
	if _, err := loadYAML(t, `instance_id: test
storage:
  log_dir: `+archive+`/logs
retention:
  schedule: "0 0 3 * * *"
rolling_archives:
  ra:
    path: `+archive+`
    mode: read_write
    retention: {period: 14d}
`); err == nil || !strings.Contains(err.Error(), "storage.log_dir") {
		t.Fatalf("log dir inside archive err = %v", err)
	}
	if _, err := loadYAML(t, `instance_id: test
storage:
  working_root_base: `+base+`/work
  log_dir: `+base+`/logs
retention:
  schedule: "0 0 3 * * *"
  working_roots: {period: 14d}
`); err != nil {
		t.Fatalf("safe log dir rejected: %v", err)
	}
}
