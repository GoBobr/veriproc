package retention

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/config"
	"github.com/gobobr/veriproc/internal/duration"
	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/triggers"
)

// StationSource supplies loaded station retention overrides and station IDs.
type StationSource interface {
	RetentionOverrides() map[string]stations.StationRetention
	StationIDs() []string
}

// Config configures the retention service.
type Config struct {
	Store    *store.Store
	Config   *config.Config
	Stations StationSource
	Scanner  Scanner
	Audit    *AuditLogger
	Logger   zerolog.Logger
	Clock    func() time.Time
}

// Service evaluates configured retention policies and enqueues durable cleanup
// intents. It never removes filesystem paths directly.
type Service struct {
	store    *store.Store
	cfg      *config.Config
	stations StationSource
	scanner  Scanner
	audit    *AuditLogger
	logger   zerolog.Logger
	clock    func() time.Time
}

// New constructs a retention Service.
func New(cfg Config) *Service {
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	scanner := cfg.Scanner
	if scanner == nil {
		scanner = LocalScanner{}
	}
	audit := cfg.Audit
	if audit == nil && cfg.Config != nil {
		audit = NewAuditLogger(cfg.Config.Storage.LogDir)
	}
	return &Service{
		store:    cfg.Store,
		cfg:      cfg.Config,
		stations: cfg.Stations,
		scanner:  scanner,
		audit:    audit,
		logger:   cfg.Logger,
		clock:    clock,
	}
}

// RunOptions tunes an on-demand retention sweep.
type RunOptions struct {
	DryRun    bool
	StationID string
}

// HasAnyPolicy reports whether any retention policy (enabled or disabled) is
// declared. With no policy the daemon must not create logs or touch data.
func (s *Service) HasAnyPolicy() bool {
	if s.cfg == nil {
		return false
	}
	if s.cfg.Retention != nil {
		return true
	}
	for _, a := range s.cfg.RollingArchives {
		r := a.Retention
		if !r.IsLegacy() && r.IsConfigured() {
			return true
		}
	}
	if s.stations != nil && len(s.stations.RetentionOverrides()) > 0 {
		return true
	}
	return false
}

// SchedulerEnabled reports whether the daemon should start the automatic cron
// loop. A present schedule is only active when scheduler_enabled is not false.
func (s *Service) SchedulerEnabled() bool {
	if s.cfg == nil || s.cfg.Retention == nil {
		return false
	}
	return s.cfg.RetentionSchedulerEnabled() && strings.TrimSpace(s.cfg.Retention.Schedule) != ""
}

func (s *Service) hasEnabledScope() bool {
	if s.cfg == nil {
		return false
	}
	if s.cfg.WorkingRootRetentionEnabled() {
		if _, ok, err := s.cfg.RetentionWorkingRootPeriod(); err == nil && ok {
			return true
		}
	}
	for _, a := range s.cfg.RollingArchives {
		r := a.Retention
		if r.IsLegacy() || !r.IsConfigured() || !r.EnabledValue() {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(a.Mode), "read_only") {
			continue
		}
		if _, err := duration.ParsePositive(r.Period); err == nil {
			return true
		}
	}
	return false
}

// Run waits for central schedule slots and runs a sweep without creating any
// task/run records. It returns immediately when the scheduler is disabled.
func (s *Service) Run(ctx context.Context) {
	if !s.SchedulerEnabled() {
		return
	}
	sched, err := triggers.ParseSchedule(s.cfg.Retention.Schedule)
	if err != nil {
		s.logger.Error().Err(err).Msg("retention: invalid schedule")
		return
	}
	after := s.clock().UTC()
	for {
		if ctx.Err() != nil {
			return
		}
		next := sched.Next(after)
		if next.IsZero() {
			return
		}
		wait := next.Sub(s.clock().UTC())
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			after = next
			rep, rerr := s.RunNow(ctx, RunOptions{})
			if rerr != nil {
				s.logger.Warn().Err(rerr).Msg("retention: scheduled sweep failed")
				continue
			}
			s.logger.Info().
				Int("tasks_removed", rep.TasksRemoved).
				Int("runs_removed", rep.RunsRemoved).
				Int("working_roots", len(rep.WorkingRoots)).
				Int("orphan_roots", len(rep.OrphanRoots)).
				Int("archive_entries", len(rep.ArchiveEntries)).
				Int("errors", len(rep.Errors)).
				Msg("retention: scheduled sweep completed")
		}
	}
}

// RunNow executes one retention sweep using configured policies.
func (s *Service) RunNow(ctx context.Context, opts RunOptions) (*Report, error) {
	rep := &Report{DryRun: opts.DryRun, StationID: opts.StationID}
	if s.store == nil || s.cfg == nil {
		return rep, errors.New("retention: service not fully configured")
	}
	if !s.HasAnyPolicy() || !s.hasEnabledScope() {
		return rep, nil
	}
	if opts.StationID != "" {
		if s.stations != nil {
			known := false
			for _, id := range s.stations.StationIDs() {
				if id == opts.StationID {
					known = true
					break
				}
			}
			if !known {
				return rep, nil
			}
		}
	}
	if err := s.preflight(ctx, opts); err != nil {
		return rep, err
	}
	now := s.clock().UTC()
	if !opts.DryRun {
		s.logger.Info().Bool("dry_run", false).Str("station_id", opts.StationID).Msg("retention: sweep started")
	}

	s.sweepWorkingRoots(ctx, rep, opts, now)

	if opts.StationID == "" {
		s.sweepOrphans(ctx, rep, opts, now)
		s.sweepRollingArchives(ctx, rep, opts, now)
	}

	if !opts.DryRun {
		s.writeAudit(rep, fmt.Sprintf("scope=sweep station_id=%s tasks_removed=%d runs_removed=%d working_roots=%d orphan_roots=%d archive_entries=%d errors=%d",
			opts.StationID, rep.TasksRemoved, rep.RunsRemoved, len(rep.WorkingRoots), len(rep.OrphanRoots), len(rep.ArchiveEntries), len(rep.Errors)))
		s.logger.Info().
			Int("tasks_removed", rep.TasksRemoved).
			Int("runs_removed", rep.RunsRemoved).
			Int("working_roots", len(rep.WorkingRoots)).
			Int("orphan_roots", len(rep.OrphanRoots)).
			Int("archive_entries", len(rep.ArchiveEntries)).
			Int("errors", len(rep.Errors)).
			Msg("retention: sweep completed")
	}
	return rep, nil
}

func (s *Service) sweepWorkingRoots(ctx context.Context, rep *Report, opts RunOptions, now time.Time) {
	if !s.cfg.WorkingRootRetentionEnabled() {
		return
	}
	var stationsToCheck []string
	if opts.StationID != "" {
		stationsToCheck = []string{opts.StationID}
	} else {
		set := map[string]bool{}
		if ids, err := s.store.TaskDestinationIDs(ctx); err == nil {
			for _, id := range ids {
				set[id] = true
			}
		} else {
			rep.addError(fmt.Errorf("list task destinations: %w", err))
		}
		if s.stations != nil {
			for _, id := range s.stations.StationIDs() {
				set[id] = true
			}
		}
		for id := range set {
			stationsToCheck = append(stationsToCheck, id)
		}
		sort.Strings(stationsToCheck)
	}
	for _, stationID := range stationsToCheck {
		if err := ctx.Err(); err != nil {
			rep.addError(err)
			return
		}
		s.sweepStation(ctx, rep, opts, now, stationID)
	}
}

func skipReason(t store.TaskRetentionInfo) string {
	switch t.State {
	case "completed", "failed", "cancelled":
		for _, r := range t.Runs {
			switch r.State {
			case "complete", "failed", "cancelled":
			default:
				return "active_run"
			}
		}
		return "active"
	default:
		return "active_task"
	}
}

func (s *Service) sweepStation(ctx context.Context, rep *Report, opts RunOptions, now time.Time, stationID string) {
	period, enabled, err := s.effectiveWorkingPeriod(stationID)
	if err != nil {
		rep.addError(fmt.Errorf("station %s: %w", stationID, err))
		rep.Stations = append(rep.Stations, StationReport{StationID: stationID, Errors: []string{err.Error()}})
		return
	}
	if !enabled {
		return
	}
	keepLast, err := s.effectiveWorkingKeepLast(stationID)
	if err != nil {
		rep.addError(fmt.Errorf("station %s: %w", stationID, err))
		rep.Stations = append(rep.Stations, StationReport{StationID: stationID, Period: period.String(), Errors: []string{err.Error()}})
		return
	}
	cutoff := now.Add(-period)
	sel, err := s.store.RetentionTaskSelection(ctx, stationID, cutoff, keepLast)
	if err != nil {
		rep.addError(fmt.Errorf("station %s select tasks: %w", stationID, err))
		rep.Stations = append(rep.Stations, StationReport{StationID: stationID, Period: period.String(), Errors: []string{err.Error()}})
		return
	}
	terminal, skipped, keptByFloor := sel.Terminal, sel.Skipped, sel.KeptByFloor
	sr := StationReport{StationID: stationID, Period: period.String(), TasksSelected: len(terminal), Skipped: len(skipped) + len(keptByFloor)}
	for _, t := range skipped {
		reason := skipReason(t)
		rep.addSkippedTask(stationID, t.TaskID, reason)
		s.logger.Info().Str("scope", "working_root").Str("station_id", stationID).Str("task_id", t.TaskID).Str("reason", reason).Msg("retention: task skipped")
	}
	for _, t := range keptByFloor {
		rep.addSkippedTask(stationID, t.TaskID, "keep_last")
		s.logger.Info().Str("scope", "working_root").Str("station_id", stationID).Str("task_id", t.TaskID).Str("reason", "keep_last").Msg("retention: task skipped")
	}
	if len(terminal) == 0 {
		if len(skipped)+len(keptByFloor) > 0 {
			rep.Stations = append(rep.Stations, sr)
		}
		return
	}
	if opts.DryRun {
		for _, t := range terminal {
			sr.TasksRemoved++
			for _, r := range t.Runs {
				sr.RunsRemoved++
				if r.WorkingRoot != "" {
					sr.WorkingRoots++
					rep.WorkingRoots = append(rep.WorkingRoots, r.WorkingRoot)
				}
			}
			rep.TasksRemoved++
			rep.RunsRemoved += len(t.Runs)
		}
		rep.Stations = append(rep.Stations, sr)
		return
	}
	ids := make([]string, 0, len(terminal))
	for _, t := range terminal {
		ids = append(ids, t.TaskID)
	}
	res, err := s.store.PurgeTasksForRetention(ctx, ids)
	if err != nil {
		rep.addError(fmt.Errorf("station %s purge tasks: %w", stationID, err))
		sr.Errors = append(sr.Errors, err.Error())
		rep.Stations = append(rep.Stations, sr)
		return
	}
	sr.TasksRemoved = res.Counts.Tasks
	sr.RunsRemoved = res.Counts.Runs
	sr.WorkingRoots = len(res.WorkingRoots)
	rep.TasksRemoved += res.Counts.Tasks
	rep.RunsRemoved += res.Counts.Runs
	rep.WorkingRoots = append(rep.WorkingRoots, res.WorkingRoots...)
	for _, intent := range res.Intents {
		rep.CleanupIntents = append(rep.CleanupIntents, intent.IntentID)
	}
	for _, t := range res.RemovedTasks {
		if len(t.Runs) == 0 {
			s.logger.Info().Str("scope", "working_root").Str("station_id", stationID).Str("task_id", t.TaskID).Msg("retention: task purged")
			s.writeAudit(rep, fmt.Sprintf("scope=working_root station_id=%s task_id=%s run_id= path= result=queued", stationID, t.TaskID))
			continue
		}
		for _, r := range t.Runs {
			s.logger.Info().
				Str("scope", "working_root").
				Str("station_id", stationID).
				Str("task_id", t.TaskID).
				Str("run_id", r.RunID).
				Str("path", r.WorkingRoot).
				Msg("retention: working root queued for cleanup")
			s.writeAudit(rep, fmt.Sprintf("scope=working_root station_id=%s task_id=%s run_id=%s path=%s result=queued",
				stationID, t.TaskID, r.RunID, r.WorkingRoot))
		}
	}
	rep.Stations = append(rep.Stations, sr)
}

func (s *Service) sweepOrphans(ctx context.Context, rep *Report, opts RunOptions, now time.Time) {
	if !s.cfg.WorkingRootRetentionEnabled() || !s.cfg.RetentionOrphanSweepEnabled() {
		return
	}
	base := strings.TrimSpace(s.cfg.Storage.WorkingRootBase)
	if base == "" {
		return
	}
	period, ok, err := s.cfg.RetentionWorkingRootPeriod()
	if err != nil || !ok {
		if err != nil {
			rep.addError(fmt.Errorf("orphan sweep: %w", err))
		}
		return
	}
	entries, err := s.scanner.ScanWorkingRootOrphans(ctx, base)
	if err != nil {
		rep.addError(fmt.Errorf("orphan sweep: %w", err))
		return
	}
	refs, err := s.store.AllWorkingRoots(ctx)
	if err != nil {
		rep.addError(fmt.Errorf("orphan sweep references: %w", err))
		return
	}
	refSet := make(map[string]bool, len(refs))
	for p := range refs {
		refSet[normalizePath(p)] = true
	}
	cutoff := now.Add(-period)
	for _, e := range entries {
		if refSet[normalizePath(e.Path)] {
			continue
		}
		if e.ModTime.After(cutoff) {
			continue
		}
		rep.OrphanRoots = append(rep.OrphanRoots, e.Path)
		if opts.DryRun {
			continue
		}
		rec := &store.CleanupIntentRecord{
			IntentID:   "ci-" + uuid.NewString(),
			DedupeKey:  "orphan_root:" + normalizePath(e.Path),
			Kind:       store.CleanupKindOrphanRoot,
			TargetPath: normalizePath(e.Path),
			State:      store.CleanupIntentPending,
		}
		inserted, _, err := s.store.CleanupIntents().Insert(ctx, rec)
		if err != nil {
			rep.addError(fmt.Errorf("orphan root %s: %w", e.Path, err))
			continue
		}
		rep.CleanupIntents = append(rep.CleanupIntents, inserted.IntentID)
		s.logger.Info().Str("scope", "orphan_root").Str("path", e.Path).Msg("retention: orphan root queued for cleanup")
		s.writeAudit(rep, fmt.Sprintf("scope=orphan_root path=%s result=queued", e.Path))
	}
}

func (s *Service) sweepRollingArchives(ctx context.Context, rep *Report, opts RunOptions, now time.Time) {
	ids := make([]string, 0, len(s.cfg.RollingArchives))
	for id := range s.cfg.RollingArchives {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			rep.addError(err)
			return
		}
		a := s.cfg.RollingArchives[id]
		r := a.Retention
		if r.IsLegacy() || !r.IsConfigured() || !r.EnabledValue() {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(a.Mode), "read_only") {
			continue
		}
		period, err := duration.ParsePositive(r.Period)
		if err != nil {
			rep.addError(fmt.Errorf("archive %s: retention.period %q invalid: %w", id, r.Period, err))
			continue
		}
		if strings.TrimSpace(a.Path) == "" {
			rep.addError(fmt.Errorf("archive %s: path is empty", id))
			continue
		}
		entries, err := s.scanner.ScanArchiveEntries(ctx, id, a.Path)
		if err != nil {
			rep.addError(err)
			continue
		}
		defaultKeepLast := r.KeepLastValue()
		rules := make([]archiveRetentionRule, 0, len(r.Overrides))
		for i, ov := range r.Overrides {
			if _, err := path.Match(ov.Glob, "probe"); err != nil {
				rep.addError(fmt.Errorf("archive %s: retention.overrides[%d].glob %q invalid: %w", id, i, ov.Glob, err))
				continue
			}
			ovPeriod := period
			if strings.TrimSpace(ov.Period) != "" {
				ovPeriod, err = duration.ParsePositive(ov.Period)
				if err != nil {
					rep.addError(fmt.Errorf("archive %s: retention.overrides[%d].period %q invalid: %w", id, i, ov.Period, err))
					continue
				}
			}
			keepLast := defaultKeepLast
			if ov.KeepLast != nil {
				if *ov.KeepLast < 0 {
					rep.addError(fmt.Errorf("archive %s: retention.overrides[%d].keep_last must be a non-negative integer", id, i))
					continue
				}
				keepLast = *ov.KeepLast
			}
			rules = append(rules, archiveRetentionRule{glob: ov.Glob, period: ovPeriod, keepLast: keepLast})
		}

		// Group entries by their effective rule: first matching override wins,
		// and unmatched entries use the top-level policy (last group).
		groups := make([][]ArchiveEntry, len(rules)+1)
		for _, e := range entries {
			idx := len(rules)
			for i := range rules {
				if ok, _ := path.Match(rules[i].glob, e.Name); ok {
					idx = i
					break
				}
			}
			groups[idx] = append(groups[idx], e)
		}
		allRules := append(append([]archiveRetentionRule(nil), rules...), archiveRetentionRule{period: period, keepLast: defaultKeepLast})

		for gi, group := range groups {
			if len(group) == 0 {
				continue
			}
			rule := allRules[gi]
			protected := make(map[string]bool)
			if rule.keepLast > 0 {
				sorted := append([]ArchiveEntry(nil), group...)
				sort.SliceStable(sorted, func(i, j int) bool {
					if sorted[i].ModTime.Equal(sorted[j].ModTime) {
						return sorted[i].Name < sorted[j].Name
					}
					return sorted[i].ModTime.After(sorted[j].ModTime)
				})
				n := rule.keepLast
				if n > len(sorted) {
					n = len(sorted)
				}
				for _, e := range sorted[:n] {
					protected[e.Name] = true
				}
			}
			cutoff := now.Add(-rule.period)
			for _, e := range group {
				if e.ModTime.After(cutoff) {
					continue
				}
				if protected[e.Name] {
					rep.ArchiveKept = append(rep.ArchiveKept, ArchiveKeptReport{
						ArchiveID: id,
						Path:      e.Name,
						ModTime:   e.ModTime,
						Reason:    "keep_last",
					})
					s.logger.Info().Str("scope", "archive_entry").Str("archive_id", id).Str("path", e.Name).Str("reason", "keep_last").Msg("retention: archive entry kept")
					continue
				}
				entryRep := ArchiveEntryReport{
					ArchiveID: id,
					Path:      e.Name,
					Size:      e.Size,
					ModTime:   e.ModTime,
					IsDir:     e.IsDir,
					Result:    "planned",
				}
				if opts.DryRun {
					rep.ArchiveEntries = append(rep.ArchiveEntries, entryRep)
					continue
				}
				rec := &store.CleanupIntentRecord{
					IntentID:   "ci-" + uuid.NewString(),
					DedupeKey:  "archive_entry:" + id + ":" + e.Name,
					Kind:       store.CleanupKindArchiveEntry,
					ArchiveID:  id,
					TargetPath: e.Name,
					State:      store.CleanupIntentPending,
				}
				inserted, _, err := s.store.CleanupIntents().Insert(ctx, rec)
				if err != nil {
					rep.addError(fmt.Errorf("archive %s entry %s: %w", id, e.Name, err))
					continue
				}
				entryRep.Result = "queued"
				rep.ArchiveEntries = append(rep.ArchiveEntries, entryRep)
				rep.CleanupIntents = append(rep.CleanupIntents, inserted.IntentID)
				s.logger.Info().Str("scope", "archive_entry").Str("archive_id", id).Str("path", e.Name).Msg("retention: archive entry queued for cleanup")
				s.writeAudit(rep, fmt.Sprintf("scope=archive_entry archive_id=%s path=%s size=%d result=queued", id, e.Name, e.Size))
			}
		}
	}
}

type archiveRetentionRule struct {
	glob     string
	period   time.Duration
	keepLast int
}

func normalizePath(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func (s *Service) writeAudit(rep *Report, line string) {
	if s.audit == nil || rep.DryRun {
		return
	}
	if err := s.audit.Write(line); err != nil {
		rep.addError(err)
		s.logger.Warn().Err(err).Msg("retention: audit log write failed")
	}
}

// cleanup adapter ----------------------------------------------------------

// CleanupAllowedRoots returns the configured roots the local cleanup worker
// may delete within.
func CleanupAllowedRoots(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	var roots []string
	if strings.TrimSpace(cfg.Storage.WorkingRootBase) != "" {
		roots = append(roots, cfg.Storage.WorkingRootBase)
	}
	for _, a := range cfg.RollingArchives {
		if strings.TrimSpace(a.Path) != "" {
			roots = append(roots, a.Path)
		}
	}
	return roots
}
