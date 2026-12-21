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
