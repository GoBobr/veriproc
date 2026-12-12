// Package console implements the VeriProc operator web console gateway
// described in Spec §8. The gateway aggregates state from one or more
// upstream veriprocd instances, persists console-local state in its own
// SQLite database, serves UI-oriented endpoints to a browser frontend, and
// provides direct read-only filesystem access to run working roots.
package console

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// FlexDuration is a time.Duration that can be unmarshaled from YAML as either
// a Go duration string (e.g. "30s") or the bare integer 0, which is
// interpreted as "no timeout" (unlimited). Using any other bare integer is an
// error; use an explicit duration unit instead.
//
// The zero value of FlexDuration means "not configured" (a default will be
// applied), distinct from an explicitly configured zero (unlimited).
type FlexDuration struct {
	D   time.Duration
	Set bool // true when the field was explicitly present in YAML
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (f *FlexDuration) UnmarshalYAML(value *yaml.Node) error {
	switch value.Tag {
	case "!!int":
		n, err := strconv.ParseInt(value.Value, 10, 64)
		if err != nil {
			return fmt.Errorf("duration: invalid integer %q: %w", value.Value, err)
		}
		if n != 0 {
			return fmt.Errorf("duration: bare integer %d is not supported; use a Go duration string (e.g. \"30s\") or 0 for no timeout", n)
		}
		f.D = 0
		f.Set = true
		return nil
	case "!!str":
		d, err := time.ParseDuration(value.Value)
		if err != nil {
			return fmt.Errorf("duration: %w", err)
		}
		f.D = d
		f.Set = true
		return nil
	default:
		return fmt.Errorf("duration: cannot unmarshal YAML tag %s into a duration", value.Tag)
	}
}

// Config is the top-level console-gateway configuration loaded from YAML.
//
// Spec §8.6.
type Config struct {
	SchemaVersion string           `yaml:"schema_version"`
	HTTP          HTTPConfig       `yaml:"http"`
	UI            UIConfig         `yaml:"ui"`
	DB            DBConfig         `yaml:"db"`
	Auth          AuthConfig       `yaml:"auth"`
	Instances     []InstanceConfig `yaml:"instances"`
	WebappDir     string           `yaml:"webapp_dir"`
}

// HTTPConfig configures the console gateway HTTP server.
type HTTPConfig struct {
	BindAddr        string        `yaml:"bind_addr"`
	ReadTimeout     time.Duration `yaml:"read_timeout"`
	WriteTimeout    time.Duration `yaml:"write_timeout"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout"`
}

// TaskOrder selects the console-wide ordering policy for non-empty station
// row occupants.
type TaskOrder string

const (
	TaskOrderStatusGrouped TaskOrder = "status_grouped"
	TaskOrderTaskID        TaskOrder = "task_id"
	TaskOrderCreatedAt     TaskOrder = "created_at"
)

// UIConfig contains dashboard rendering defaults.
type UIConfig struct {
	RefreshInterval  time.Duration `yaml:"refresh_interval"`
	VisibleSlotCount int           `yaml:"visible_slot_count"`
	// TaskOrder controls dashboard task ordering. Defaults to
	// status_grouped; accepted values are task_id, created_at, and
	// status_grouped.
	TaskOrder              TaskOrder     `yaml:"task_order"`
	CompletedVisibility    FlexDuration  `yaml:"completed_visibility_timeout"`
	DefaultStatsSince      time.Duration `yaml:"default_stats_since"`
	UpstreamSummaryTimeout time.Duration `yaml:"upstream_summary_timeout"`
	PreviewMaxBytes        int64         `yaml:"preview_max_bytes"`
	CardMinWidth           int           `yaml:"card_min_width_px"`
	CardMaxWidth           int           `yaml:"card_max_width_px"`
	// StationRunsPageSize is the default page size for the station activity
	// view's run table. Defaults to 50 when not configured.
	StationRunsPageSize int `yaml:"station_runs_page_size"`
	// PageTitle is the browser tab title and the top-bar heading shown by
	// the web console. Defaults to "VeriProc Operator Console".
	PageTitle string `yaml:"page_title"`
}

// DBConfig is the console-local persistence handle.
type DBConfig struct {
	DSN string `yaml:"dsn"`
}

// AuthConfig configures console-local users and tokens.
//
// Two source modes are supported:
//   - Profile (preferred): a shared access-profile file, the same file the
//     managed daemons read. When ProfilePath is set it is the sole credential
//     source and the inline Tokens list no longer authenticates anyone.
//   - Legacy: users declared inline with a hashed token reference, used only
//     when no profile is configured.
//
// Tokens may also be provided via the VERIPROC_CONSOLE_TOKENS environment
// variable using the format "subject:role:token;...".
type AuthConfig struct {
	TokensEnv  string       `yaml:"tokens_env"`
	TokensFile string       `yaml:"tokens_file"`
	Tokens     []TokenEntry `yaml:"tokens"`
	// ProfilePath is the shared access-profile file used to authenticate
	// console users. When set it replaces the inline token list.
	ProfilePath string `yaml:"profile_path"`
	// AllowAnonymousBrowsing admits credential-less read requests to the
	// console API as a read-only principal, so the dashboard opens without a
	// login. Mutating requests always require a credential. This setting is
	// independent of each managed daemon's own anonymous-reader setting.
	AllowAnonymousBrowsing bool `yaml:"allow_anonymous_browsing"`
}

// TokenEntry binds a literal bearer token to a console subject and role.
//
// Plaintext tokens are accepted for local sandbox setups; production
// deployments should prefer file-backed secrets or an external manager.
type TokenEntry struct {
	Subject string `yaml:"subject"`
	Role    string `yaml:"role"`
	Token   string `yaml:"token"`
}

// InstanceConfig declares a single upstream veriprocd instance the console
// gateway should poll and act against.
type InstanceConfig struct {
	ID                string   `yaml:"id"`
	Title             string   `yaml:"title"`
	BaseURL           string   `yaml:"base_url"`
	Token             string   `yaml:"token"`
	TokenEnv          string   `yaml:"token_env"`
	TokenFile         string   `yaml:"token_file"`
	WorkingRootBase   string   `yaml:"working_root_base"`
	AllowedRoots      []string `yaml:"allowed_roots"`
	UpstreamTimeoutMS int      `yaml:"upstream_timeout_ms"`
	InsecureSkipTLS   bool     `yaml:"insecure_skip_tls"`
}

// LoadConfig reads and validates the supplied YAML configuration file.
func LoadConfig(path string) (*Config, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("console: read config %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(body, &cfg); err != nil {
		return nil, fmt.Errorf("console: parse config %s: %w", path, err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// applyDefaults fills in the documented default values for missing fields.
func (c *Config) applyDefaults() {
	if c.SchemaVersion == "" {
		c.SchemaVersion = "veriproc.console/v1"
	}
	if c.HTTP.BindAddr == "" {
		c.HTTP.BindAddr = "127.0.0.1:8090"
	}
	if c.HTTP.ReadTimeout == 0 {
		c.HTTP.ReadTimeout = 15 * time.Second
	}
	if c.HTTP.WriteTimeout == 0 {
		c.HTTP.WriteTimeout = 30 * time.Second
	}
	if c.HTTP.ShutdownTimeout == 0 {
		c.HTTP.ShutdownTimeout = 15 * time.Second
	}
	if c.UI.RefreshInterval == 0 {
		c.UI.RefreshInterval = 10 * time.Second
	}
	if c.UI.VisibleSlotCount == 0 {
		c.UI.VisibleSlotCount = 12
	}
	if c.UI.TaskOrder == "" {
		c.UI.TaskOrder = TaskOrderStatusGrouped
	}
	if !c.UI.CompletedVisibility.Set {
		c.UI.CompletedVisibility = FlexDuration{D: 30 * time.Second, Set: true}
	}
	if c.UI.DefaultStatsSince == 0 {
		c.UI.DefaultStatsSince = 24 * time.Hour
	}
	if c.UI.UpstreamSummaryTimeout == 0 {
		c.UI.UpstreamSummaryTimeout = 30 * time.Second
	}
	if c.UI.PreviewMaxBytes == 0 {
		c.UI.PreviewMaxBytes = 1 << 20
	}
	if c.UI.CardMinWidth == 0 {
		c.UI.CardMinWidth = 380
	}
	if c.UI.CardMaxWidth == 0 {
		c.UI.CardMaxWidth = 520
	}
	if c.UI.StationRunsPageSize == 0 {
		c.UI.StationRunsPageSize = 50
	}
	if c.UI.PageTitle == "" {
		c.UI.PageTitle = "VeriProc Operator Console"
	}
}

// SchemaVersionExpected is the only schema string this gateway accepts.
const SchemaVersionExpected = "veriproc.console/v1"

// Validate enforces the documented invariants required by Spec §8.6.
func (c *Config) Validate() error {
	if c.SchemaVersion != SchemaVersionExpected {
		return fmt.Errorf("console: unsupported schema_version %q (want %q)", c.SchemaVersion, SchemaVersionExpected)
	}
	// Direct Config construction (as used by embedders and tests) gets the
	// same default as LoadConfig before validation.
	if c.UI.TaskOrder == "" {
		c.UI.TaskOrder = TaskOrderStatusGrouped
	}
	switch c.UI.TaskOrder {
	case TaskOrderTaskID, TaskOrderCreatedAt, TaskOrderStatusGrouped:
	default:
		return fmt.Errorf("console: unsupported ui.task_order %q (valid values: task_id, created_at, status_grouped)", c.UI.TaskOrder)
	}
	if c.UI.VisibleSlotCount <= 0 {
		return errors.New("console: ui.visible_slot_count must be positive")
	}
	if c.UI.PreviewMaxBytes <= 0 {
		return errors.New("console: ui.preview_max_bytes must be positive")
	}
	if len(c.Instances) == 0 {
		return errors.New("console: at least one instance must be configured")
	}
	seen := map[string]bool{}
	for i := range c.Instances {
		inst := &c.Instances[i]
		if inst.ID == "" {
			return fmt.Errorf("console: instance #%d missing id", i)
		}
		if seen[inst.ID] {
			return fmt.Errorf("console: duplicate instance id %q", inst.ID)
		}
		seen[inst.ID] = true
		if inst.BaseURL == "" {
			return fmt.Errorf("console: instance %q missing base_url", inst.ID)
		}
		if inst.Title == "" {
			inst.Title = inst.ID
		}
		inst.BaseURL = strings.TrimRight(inst.BaseURL, "/")
		if inst.UpstreamTimeoutMS <= 0 {
			inst.UpstreamTimeoutMS = 10_000
		}
		// Allowed roots default to the working root base when explicitly empty.
		if len(inst.AllowedRoots) == 0 && inst.WorkingRootBase != "" {
			inst.AllowedRoots = []string{inst.WorkingRootBase}
		}
		// Normalize roots to absolute, cleaned paths.
		for j, r := range inst.AllowedRoots {
			abs, err := filepath.Abs(r)
			if err != nil {
				return fmt.Errorf("console: instance %q allowed_roots[%d]: %w", inst.ID, j, err)
			}
			inst.AllowedRoots[j] = filepath.Clean(abs)
		}
	}
	return nil
}

// ResolveInstanceToken returns the effective bearer token for the supplied
// instance, evaluating literal, env, and file sources in that order.
func ResolveInstanceToken(inst InstanceConfig) (string, error) {
	if inst.Token != "" {
		return inst.Token, nil
	}
	if inst.TokenEnv != "" {
		if v := os.Getenv(inst.TokenEnv); v != "" {
			return v, nil
		}
	}
	if inst.TokenFile != "" {
		body, err := os.ReadFile(inst.TokenFile)
		if err != nil {
			return "", fmt.Errorf("console: read upstream token file %s: %w", inst.TokenFile, err)
		}
		return strings.TrimSpace(string(body)), nil
	}
	return "", nil
}
