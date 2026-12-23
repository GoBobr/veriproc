package config

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/gobobr/veriproc/internal/duration"
	"github.com/gobobr/veriproc/internal/triggers"
)

// RetentionConfig is the optional central retention policy. Its presence
// enables retention configuration; all deletion remains opt-in per scope.
type RetentionConfig struct {
	Schedule         string                 `yaml:"schedule,omitempty"`
	SchedulerEnabled *bool                  `yaml:"scheduler_enabled,omitempty"`
	SweepOrphanRoots *bool                  `yaml:"sweep_orphan_roots,omitempty"`
	WorkingRoots     *WorkingRootsRetention `yaml:"working_roots,omitempty"`
}

// WorkingRootsRetention configures central task/run/working-root retention.
type WorkingRootsRetention struct {
	Enabled   *bool                          `yaml:"enabled,omitempty"`
	Period    string                         `yaml:"period,omitempty"`
	Basis     string                         `yaml:"basis,omitempty"`
	Overrides []WorkingRootRetentionOverride `yaml:"overrides,omitempty"`
}

// WorkingRootRetentionOverride is one per-station working-root retention
// deviation keyed by station_id.
type WorkingRootRetentionOverride struct {
	StationID string `yaml:"station_id"`
	Period    string `yaml:"period,omitempty"`
	KeepLast  *int   `yaml:"keep_last,omitempty"`
}

// OverrideForStation returns the working-root override matching stationID.
func (w *WorkingRootsRetention) OverrideForStation(stationID string) (WorkingRootRetentionOverride, bool) {
	if w == nil {
		return WorkingRootRetentionOverride{}, false
	}
	for _, ov := range w.Overrides {
		if strings.TrimSpace(ov.StationID) == stationID {
			return ov, true
		}
	}
	return WorkingRootRetentionOverride{}, false
}

// RollingArchiveRetention is the value of rolling_archives.<id>.retention.
// A scalar string is accepted as a legacy non-enforcing label. A mapping opts
// the archive into retention explicitly.
type RollingArchiveRetention struct {
	LegacyLabel string                            `yaml:"-"`
	Enabled     *bool                             `yaml:"enabled,omitempty"`
	Period      string                            `yaml:"period,omitempty"`
	Basis       string                            `yaml:"basis,omitempty"`
	KeepLast    *int                              `yaml:"keep_last,omitempty"`
	Overrides   []RollingArchiveRetentionOverride `yaml:"overrides,omitempty"`
}

// RollingArchiveRetentionOverride is one ordered filename-glob override within
// a rolling archive's structured retention policy.
type RollingArchiveRetentionOverride struct {
	Glob     string `yaml:"glob"`
	Period   string `yaml:"period,omitempty"`
	KeepLast *int   `yaml:"keep_last,omitempty"`
}

// UnmarshalYAML supports both the legacy scalar label form and the structured
// mapping form.
func (r *RollingArchiveRetention) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Tag == "!!null" {
			return nil
		}
		var label string
		if err := node.Decode(&label); err != nil {
			return err
		}
		r.LegacyLabel = strings.TrimSpace(label)
		return nil
	case yaml.MappingNode:
		type raw RollingArchiveRetention
		var tmp raw
		if err := node.Decode(&tmp); err != nil {
			return err
		}
		*r = RollingArchiveRetention(tmp)
		return nil
	default:
		return fmt.Errorf("rolling archive retention must be a scalar label or mapping")
	}
}

// IsLegacy reports whether the value is the legacy scalar label form.
func (r RollingArchiveRetention) IsLegacy() bool { return r.LegacyLabel != "" }

// IsConfigured reports whether the value is a structured retention mapping.
func (r RollingArchiveRetention) IsConfigured() bool {
	return !r.IsLegacy() && (r.Enabled != nil || r.Period != "" || r.Basis != "" || r.KeepLast != nil || len(r.Overrides) > 0)
}

// KeepLastValue returns the configured keep_last floor, defaulting to 0.
func (r RollingArchiveRetention) KeepLastValue() int {
	if r.KeepLast == nil {
		return 0
	}
	return *r.KeepLast
}

// EnabledValue returns whether a structured policy is enabled (default true).
func (r RollingArchiveRetention) EnabledValue() bool { return r.Enabled == nil || *r.Enabled }

// SchedulerEnabled reports whether the automatic scheduler is enabled. The
// default is true when the retention block is present.
func (c *Config) RetentionSchedulerEnabled() bool {
	if c.Retention == nil || c.Retention.SchedulerEnabled == nil {
		return true
	}
	return *c.Retention.SchedulerEnabled
}

// WorkingRootRetentionEnabled reports whether central working-root retention
// has an active scope.
func (c *Config) WorkingRootRetentionEnabled() bool {
	return c.Retention != nil && c.Retention.WorkingRoots != nil && c.Retention.WorkingRoots.EnabledValue()
}

// WorkingRootsRetentionPolicy returns the central working-root retention block
// when present and enabled.
func (w *WorkingRootsRetention) EnabledValue() bool { return w.Enabled == nil || *w.Enabled }

// RetentionWorkingRootPeriod parses the central working-root period. A nil
// duration means the scope is not active.
func (c *Config) RetentionWorkingRootPeriod() (period time.Duration, ok bool, err error) {
	if c == nil || !c.WorkingRootRetentionEnabled() {
		return 0, false, nil
	}
	d, err := duration.ParsePositive(c.Retention.WorkingRoots.Period)
	if err != nil {
		return 0, false, err
	}
	return d, true, nil
}

// RetentionOrphanSweepEnabled reports whether orphan working-root sweeping is
// enabled. It defaults to true when the working-root scope is enabled.
func (c *Config) RetentionOrphanSweepEnabled() bool {
	if c == nil || c.Retention == nil {
		return false
	}
	if c.Retention.SweepOrphanRoots != nil {
		return *c.Retention.SweepOrphanRoots
	}
	return c.WorkingRootRetentionEnabled()
}

// validateRetention validates all retention-related configuration through the
// loaded config (central block, rolling archive policies, log dir).
func (c *Config) validateRetention() error {
	if c.Retention != nil {
		if c.Retention.Schedule != "" {
			if _, err := triggers.ParseSchedule(c.Retention.Schedule); err != nil {
				return fmt.Errorf("config: retention.schedule: %w", err)
			}
		}
	}
	if c.Retention != nil && c.Retention.WorkingRoots != nil {
		wr := c.Retention.WorkingRoots
		if wr.Basis != "" && strings.ToLower(strings.TrimSpace(wr.Basis)) != "processing-time" {
			return fmt.Errorf("config: retention.working_roots.basis %q invalid; supported value is %q", wr.Basis, "processing-time")
		}
		seen := make(map[string]int, len(wr.Overrides))
		for i, ov := range wr.Overrides {
			stationID := strings.TrimSpace(ov.StationID)
			if stationID == "" {
				return fmt.Errorf("config: retention.working_roots.overrides[%d].station_id must not be empty", i)
			}
			if prev, ok := seen[stationID]; ok {
				return fmt.Errorf("config: retention.working_roots.overrides[%d].station_id %q duplicates overrides[%d]", i, stationID, prev)
			}
			seen[stationID] = i
			if strings.TrimSpace(ov.Period) == "" && ov.KeepLast == nil {
				return fmt.Errorf("config: retention.working_roots.overrides[%d] must set period or keep_last", i)
			}
			if strings.TrimSpace(ov.Period) != "" {
				if _, err := duration.ParsePositive(ov.Period); err != nil {
					return fmt.Errorf("config: retention.working_roots.overrides[%d].period %q invalid: %w", i, ov.Period, err)
				}
			}
			if ov.KeepLast != nil && *ov.KeepLast < 0 {
				return fmt.Errorf("config: retention.working_roots.overrides[%d].keep_last must be a non-negative integer", i)
			}
		}
		if len(wr.Overrides) > 0 && !wr.EnabledValue() {
			return errors.New("config: retention.working_roots.overrides requires central retention.working_roots enabled")
		}
		if wr.EnabledValue() {
			if strings.TrimSpace(wr.Period) == "" {
				return errors.New("config: retention.working_roots.period must be a positive duration")
			}
			if _, err := duration.ParsePositive(wr.Period); err != nil {
				return fmt.Errorf("config: retention.working_roots.period %q invalid: %w", wr.Period, err)
			}
		} else if strings.TrimSpace(wr.Period) != "" {
			if _, err := duration.ParsePositive(wr.Period); err != nil {
				return fmt.Errorf("config: retention.working_roots.period %q invalid: %w", wr.Period, err)
			}
		}
	}

	activeRolling := false
	configuredRolling := false
	for id, a := range c.RollingArchives {
		r := a.Retention
		if r.IsLegacy() {
			continue
		}
		if !r.IsConfigured() {
			continue
		}
		configuredRolling = true
		basis := strings.ToLower(strings.TrimSpace(r.Basis))
		if basis != "" && basis != "mtime" {
			return fmt.Errorf("config: rolling_archives.%s.retention.basis %q invalid; supported value is %q", id, r.Basis, "mtime")
		}
		if r.KeepLast != nil && *r.KeepLast < 0 {
			return fmt.Errorf("config: rolling_archives.%s.retention.keep_last must be a non-negative integer", id)
		}
		for i, ov := range r.Overrides {
			if strings.TrimSpace(ov.Glob) == "" {
				return fmt.Errorf("config: rolling_archives.%s.retention.overrides[%d].glob must not be empty", id, i)
			}
			if _, err := path.Match(ov.Glob, "probe"); err != nil {
				return fmt.Errorf("config: rolling_archives.%s.retention.overrides[%d].glob %q invalid: %w", id, i, ov.Glob, err)
			}
			if ov.KeepLast != nil && *ov.KeepLast < 0 {
				return fmt.Errorf("config: rolling_archives.%s.retention.overrides[%d].keep_last must be a non-negative integer", id, i)
			}
			if strings.TrimSpace(ov.Period) != "" {
				if _, err := duration.ParsePositive(ov.Period); err != nil {
					return fmt.Errorf("config: rolling_archives.%s.retention.overrides[%d].period %q invalid: %w", id, i, ov.Period, err)
				}
			}
		}
		if r.EnabledValue() {
			if strings.TrimSpace(r.Period) == "" {
				return fmt.Errorf("config: rolling_archives.%s.retention.period must be a positive duration", id)
			}
			if _, err := duration.ParsePositive(r.Period); err != nil {
				return fmt.Errorf("config: rolling_archives.%s.retention.period %q invalid: %w", id, r.Period, err)
			}
			if strings.EqualFold(strings.TrimSpace(a.Mode), "read_only") {
				return fmt.Errorf("config: rolling_archives.%s.retention: read-only archives cannot have retention", id)
			}
			activeRolling = true
		} else if strings.TrimSpace(r.Period) != "" {
			if _, err := duration.ParsePositive(r.Period); err != nil {
				return fmt.Errorf("config: rolling_archives.%s.retention.period %q invalid: %w", id, r.Period, err)
			}
		}
	}

	activeCentral := c.WorkingRootRetentionEnabled() && c.Retention.WorkingRoots != nil && strings.TrimSpace(c.Retention.WorkingRoots.Period) != ""
	if activeCentral || activeRolling {
		if c.RetentionSchedulerEnabled() && (c.Retention == nil || strings.TrimSpace(c.Retention.Schedule) == "") {
			return errors.New("config: active retention policy requires central retention.schedule")
		}
	}

	if strings.TrimSpace(c.Storage.LogDir) != "" {
		logDir, err := absPath(c.Storage.LogDir)
		if err != nil {
			return fmt.Errorf("config: storage.log_dir %q invalid: %w", c.Storage.LogDir, err)
		}
		if strings.TrimSpace(c.Storage.WorkingRootBase) != "" {
			base, err := absPath(c.Storage.WorkingRootBase)
			if err != nil {
				return fmt.Errorf("config: storage.working_root_base %q invalid: %w", c.Storage.WorkingRootBase, err)
			}
			if pathWithin(logDir, base) {
				return fmt.Errorf("config: storage.log_dir %q must not be inside working_root_base %q", c.Storage.LogDir, c.Storage.WorkingRootBase)
			}
		}
		for id, a := range c.RollingArchives {
			r := a.Retention
			if r.IsLegacy() || !r.IsConfigured() {
				continue
			}
			if strings.TrimSpace(a.Path) == "" {
				continue
			}
			root, err := absPath(a.Path)
			if err != nil {
				return fmt.Errorf("config: rolling_archives.%s.path %q invalid: %w", id, a.Path, err)
			}
			if pathWithin(logDir, root) {
				return fmt.Errorf("config: storage.log_dir %q must not be inside opted-in archive root %q", c.Storage.LogDir, a.Path)
			}
		}
		_ = configuredRolling
	}
	return nil
}

// pathWithin reports whether candidate is root or a descendant of root.
func pathWithin(candidate, root string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func absPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}
