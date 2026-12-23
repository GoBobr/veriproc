package retention

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gobobr/veriproc/internal/config"
	"github.com/gobobr/veriproc/internal/duration"
	"github.com/gobobr/veriproc/internal/stations"
)

// ValidateStationRetention cross-validates station retention overrides
// against the instance configuration. It is called during daemon startup
// after stations are loaded.
func ValidateStationRetention(cfg *config.Config, overrides map[string]stations.StationRetention) error {
	if cfg == nil {
		return errors.New("retention: nil config")
	}
	activeOverride := false
	for id, ov := range overrides {
		if strings.TrimSpace(ov.Period) != "" {
			if _, err := duration.ParsePositive(ov.Period); err != nil {
				return fmt.Errorf("station %s retention.period %q invalid: %w", id, ov.Period, err)
			}
		}
		if ov.EnabledValue() {
			if strings.TrimSpace(ov.Period) == "" {
				return fmt.Errorf("station %s retention.period must be a positive duration", id)
			}
			if !cfg.WorkingRootRetentionEnabled() {
				return fmt.Errorf("station %s retention override requires central retention.working_roots enabled", id)
			}
			activeOverride = true
		}
	}
	anyActive := cfg.WorkingRootRetentionEnabled() && cfg.Retention != nil && cfg.Retention.WorkingRoots != nil && strings.TrimSpace(cfg.Retention.WorkingRoots.Period) != ""
	for _, a := range cfg.RollingArchives {
		r := a.Retention
		if r.IsLegacy() || !r.IsConfigured() || !r.EnabledValue() {
			continue
		}
		if strings.TrimSpace(r.Period) != "" {
			anyActive = true
		}
	}
	if activeOverride {
		anyActive = true
	}
	if anyActive && cfg.RetentionSchedulerEnabled() && (cfg.Retention == nil || strings.TrimSpace(cfg.Retention.Schedule) == "") {
		return errors.New("config: active retention policy requires central retention.schedule")
	}
	return nil
}

// effectiveWorkingPeriod returns the effective working-root period for a
// station. enabled=false means the station is opted out or central scope is
// disabled.
func (s *Service) effectiveWorkingPeriod(stationID string) (time.Duration, bool, error) {
	if s.cfg == nil || !s.cfg.WorkingRootRetentionEnabled() {
		return 0, false, nil
	}
	if s.stations != nil {
		if ov, ok := s.stations.RetentionOverrides()[stationID]; ok && !ov.EnabledValue() {
			return 0, false, nil
		}
	}
	if s.cfg.Retention != nil && s.cfg.Retention.WorkingRoots != nil {
		if ov, ok := s.cfg.Retention.WorkingRoots.OverrideForStation(stationID); ok && strings.TrimSpace(ov.Period) != "" {
			d, err := duration.ParsePositive(ov.Period)
			if err != nil {
				return 0, false, fmt.Errorf("retention.working_roots.overrides station %s period %q invalid: %w", stationID, ov.Period, err)
			}
			return d, true, nil
		}
	}
	if s.stations != nil {
		if ov, ok := s.stations.RetentionOverrides()[stationID]; ok {
			if strings.TrimSpace(ov.Period) != "" {
				d, err := duration.ParsePositive(ov.Period)
				if err != nil {
					return 0, false, fmt.Errorf("station %s retention.period %q invalid: %w", stationID, ov.Period, err)
				}
				return d, true, nil
			}
		}
	}
	if s.cfg.Retention == nil || s.cfg.Retention.WorkingRoots == nil {
		return 0, false, nil
	}
	d, err := duration.ParsePositive(s.cfg.Retention.WorkingRoots.Period)
	if err != nil {
		return 0, false, fmt.Errorf("retention.working_roots.period %q invalid: %w", s.cfg.Retention.WorkingRoots.Period, err)
	}
	return d, true, nil
}

func (s *Service) effectiveWorkingKeepLast(stationID string) (int, error) {
	if s.cfg == nil || s.cfg.Retention == nil || s.cfg.Retention.WorkingRoots == nil {
		return 0, nil
	}
	ov, ok := s.cfg.Retention.WorkingRoots.OverrideForStation(stationID)
	if !ok || ov.KeepLast == nil {
		return 0, nil
	}
	if *ov.KeepLast < 0 {
		return 0, fmt.Errorf("retention.working_roots.overrides station %s keep_last must be a non-negative integer", stationID)
	}
	return *ov.KeepLast, nil
}
