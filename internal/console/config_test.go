package console

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadConfig_Defaults(t *testing.T) {
	dir := t.TempDir()
	body := `schema_version: veriproc.console/v1
http:
  bind_addr: 127.0.0.1:9000
db:
  dsn: file:` + filepath.Join(dir, "console.db") + `
instances:
  - id: vp1
    base_url: http://localhost:8080
    working_root_base: ` + dir + `
`
	p := filepath.Join(dir, "cfg.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.UI.VisibleSlotCount != 12 {
		t.Errorf("visible_slot_count default = %d, want 12", cfg.UI.VisibleSlotCount)
	}
	if cfg.UI.CompletedVisibility.D != 30*time.Second {
		t.Errorf("completed_visibility default = %s", cfg.UI.CompletedVisibility.D)
	}
	if cfg.UI.PreviewMaxBytes != 1<<20 {
		t.Errorf("preview_max_bytes default = %d", cfg.UI.PreviewMaxBytes)
	}
	if cfg.UI.CardMinWidth != 380 {
		t.Errorf("card_min_width_px default = %d, want 380", cfg.UI.CardMinWidth)
	}
	if cfg.UI.CardMaxWidth != 520 {
		t.Errorf("card_max_width_px default = %d, want 520", cfg.UI.CardMaxWidth)
	}
	if cfg.UI.PageTitle != "VeriProc Operator Console" {
		t.Errorf("page_title default = %q, want %q", cfg.UI.PageTitle, "VeriProc Operator Console")
	}
	if cfg.UI.TaskOrder != TaskOrderStatusGrouped {
		t.Errorf("task_order default = %q, want %q", cfg.UI.TaskOrder, TaskOrderStatusGrouped)
	}
	if len(cfg.Instances[0].AllowedRoots) != 1 {
		t.Errorf("allowed_roots should default from working_root_base")
	}
}

func TestLoadConfig_TaskOrder(t *testing.T) {
	cases := []struct {
		name    string
		value   string // empty means omit ui.task_order
		want    TaskOrder
		wantErr bool
	}{
		{name: "omitted defaults to status_grouped", want: TaskOrderStatusGrouped},
		{name: "task_id", value: "task_id", want: TaskOrderTaskID},
		{name: "created_at", value: "created_at", want: TaskOrderCreatedAt},
		{name: "status_grouped", value: "status_grouped", want: TaskOrderStatusGrouped},
		{name: "invalid", value: "slot_order", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			ui := ""
			if tc.value != "" {
				ui = "ui:\n  task_order: " + tc.value + "\n"
			}
			body := `schema_version: veriproc.console/v1
` + ui + `instances:
  - id: vp1
    base_url: http://localhost:8080
    working_root_base: ` + dir + "\n"
			p := filepath.Join(dir, "cfg.yaml")
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(p)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected invalid task_order error, got config %+v", cfg.UI)
				}
				for _, valid := range []string{"task_id", "created_at", "status_grouped"} {
					if !strings.Contains(err.Error(), valid) {
						t.Errorf("error %q does not name accepted value %q", err, valid)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if cfg.UI.TaskOrder != tc.want {
				t.Errorf("task_order = %q, want %q", cfg.UI.TaskOrder, tc.want)
			}
		})
	}
}

func TestLoadConfig_LongerCompletedTimeoutNowAllowed(t *testing.T) {
	dir := t.TempDir()
	body := `schema_version: veriproc.console/v1
ui:
  completed_visibility_timeout: 60s
  upstream_summary_timeout: 30s
instances:
  - id: vp1
    base_url: http://localhost:8080
    working_root_base: ` + dir + `
`
	p := filepath.Join(dir, "cfg.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p); err != nil {
		t.Errorf("expected no error with completed_visibility_timeout > upstream_summary_timeout, got: %v", err)
	}
}

func TestLoadConfig_PageTitleOverride(t *testing.T) {
	dir := t.TempDir()
	body := `schema_version: veriproc.console/v1
ui:
  page_title: ADPP Processing Console
instances:
  - id: vp1
    base_url: http://localhost:8080
    working_root_base: ` + dir + `
`
	p := filepath.Join(dir, "cfg.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.UI.PageTitle != "ADPP Processing Console" {
		t.Errorf("page_title = %q, want override", cfg.UI.PageTitle)
	}
}

func TestLoadConfig_RejectsBadSchema(t *testing.T) {
	dir := t.TempDir()
	body := `schema_version: veriproc.console/v0
instances:
  - id: vp1
    base_url: http://x
`
	p := filepath.Join(dir, "cfg.yaml")
	_ = os.WriteFile(p, []byte(body), 0o644)
	if _, err := LoadConfig(p); err == nil {
		t.Error("expected schema rejection")
	}
}

func TestAuth_PrincipalRoles(t *testing.T) {
	cases := []struct {
		in        string
		want      Role
		wantError bool
	}{
		{"viewer", RoleViewer, false},
		{"reader", RoleViewer, false},
		{"operator", RoleOperator, false},
		{"OPERATOR", RoleOperator, false},
		{"unknown", "", true},
	}
	for _, c := range cases {
		got, err := NormalizeRole(c.in)
		if c.wantError {
			if err == nil {
				t.Errorf("NormalizeRole(%q) expected error", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeRole(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("NormalizeRole(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
