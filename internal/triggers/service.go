package triggers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/store"
)

// StationSource resolves loaded station revisions and lists station IDs.
type StationSource interface {
	StationIDs() []string
	Resolve(ctx context.Context, stationID string) (*store.StationRevisionRecord, error)
}

// TaskRequest describes a trigger-created task to submit.
type TaskRequest struct {
	StationID   string
	TriggerID   string
	Slot        time.Time
	Watermark   time.Time
	WindowStart time.Time
	WindowEnd   time.Time
	Force       bool
}

// TaskCreateResult reports the outcome of a scheduled task submission.
type TaskCreateResult struct {
	TaskID    string
	Duplicate bool
}

// TaskCreator creates a task (and atomically its slot/watermark). A duplicate
// slot returns Duplicate=true without error.
type TaskCreator func(ctx context.Context, req TaskRequest) (*TaskCreateResult, error)

// Config configures the trigger scheduler service.
type Config struct {
	Store      *store.Store
	Stations   StationSource
	CreateTask TaskCreator
	Clock      func() time.Time
	Interval   time.Duration
	Logger     zerolog.Logger
}

// Service evaluates station triggers and creates due tasks.
type Service struct {
	store      *store.Store
	stations   StationSource
	createTask TaskCreator
	clock      func() time.Time
	interval   time.Duration
	lastPass   time.Time
	logger     zerolog.Logger
}

// New constructs a trigger scheduler service.
func New(cfg Config) *Service {
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	start := clock().UTC().Truncate(time.Second).Add(-time.Second)
	return &Service{
		store:      cfg.Store,
		stations:   cfg.Stations,
		createTask: cfg.CreateTask,
		clock:      clock,
		interval:   interval,
		lastPass:   start,
		logger:     cfg.Logger,
	}
}

// Run evaluates triggers on the configured interval until ctx is cancelled.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Tick(ctx); err != nil {
				s.logger.Warn().Err(err).Msg("trigger scheduler: tick failed")
			}
		}
	}
}

// Tick evaluates all loaded station triggers once.
func (s *Service) Tick(ctx context.Context) error {
	if s.store == nil || s.stations == nil || s.createTask == nil {
		return fmt.Errorf("trigger scheduler: not fully configured")
	}
	now := s.clock().UTC().Truncate(time.Second)
	lastPass := s.lastPass
	s.lastPass = now

	paused, err := s.store.StationControls().ListPaused(ctx)
	if err != nil {
		return fmt.Errorf("trigger scheduler: list paused stations: %w", err)
	}
	ids := append([]string(nil), s.stations.StationIDs()...)
	sort.Strings(ids)
	var errs []error
	for _, stationID := range ids {
		rec, rerr := s.stations.Resolve(ctx, stationID)
		if rerr != nil || rec == nil || rec.DeclaredTriggers == "" {
			if rerr != nil {
				errs = append(errs, rerr)
			}
			continue
		}
		var trigs []Trigger
		if uerr := json.Unmarshal([]byte(rec.DeclaredTriggers), &trigs); uerr != nil {
			errs = append(errs, fmt.Errorf("station %s: decode triggers: %w", stationID, uerr))
			continue
		}
		for _, tr := range trigs {
			tr = NormalizeTrigger(tr)
			if terr := s.evaluateTrigger(ctx, stationID, tr, now, lastPass, paused[stationID]); terr != nil {
				s.logger.Warn().Err(terr).Str("station_id", stationID).Str("trigger_id", tr.ID).Msg("trigger scheduler: trigger failed")
				errs = append(errs, fmt.Errorf("station %s trigger %s: %w", stationID, tr.ID, terr))
			}
		}
	}
	return errors.Join(errs...)
}

func (s *Service) evaluateTrigger(ctx context.Context, stationID string, tr Trigger, now, lastPass time.Time, paused bool) error {
	sched, err := ParseSchedule(tr.Schedule)
	if err != nil {
		return err
	}
	state, err := s.store.Triggers().GetState(ctx, stationID, tr.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if errors.Is(err, store.ErrNotFound) {
		latest, ok := latestSlotLE(sched, now)
		if !ok {
			return fmt.Errorf("schedule %q has no slot at or before %s", tr.Schedule, now)
		}
		return s.store.Triggers().SetState(ctx, &store.TriggerStateRecord{
			StationID:         stationID,
			TriggerID:         tr.ID,
			LastEvaluatedSlot: latest,
			UpdatedAt:         now,
		})
	}

	watermark := state.LastEvaluatedSlot.UTC()
	// Slots up to lastPass elapsed without evaluation (daemon downtime or a
	// previous stalled pass): apply the missed policy. Slots after lastPass up
	// to now are normal due slots.
	missedUntil := lastPass
	if missedUntil.After(now) {
		missedUntil = now
	}
	missedLatest, hasMissed := latestSlotLE(sched, missedUntil)
	if hasMissed && !missedLatest.After(watermark) {
		hasMissed = false
	}

	// Paused stations skip every due slot and advance the watermark.
	if paused {
		latest, ok := latestSlotLE(sched, now)
		if !ok || !latest.After(watermark) {
			return nil
		}
		return s.store.Triggers().SetState(ctx, &store.TriggerStateRecord{
			StationID:         stationID,
			TriggerID:         tr.ID,
			LastEvaluatedSlot: latest,
			UpdatedAt:         now,
		})
	}

	if hasMissed {
		if tr.EffectiveMissed() == "once" {
			if err := s.processSlot(ctx, stationID, tr, sched, missedLatest, missedLatest); err != nil {
				return err
			}
			watermark = missedLatest
		} else {
			if err := s.store.Triggers().SetState(ctx, &store.TriggerStateRecord{
				StationID:         stationID,
				TriggerID:         tr.ID,
				LastEvaluatedSlot: missedLatest,
				UpdatedAt:         now,
			}); err != nil {
				return err
			}
			watermark = missedLatest
		}
	}

	// Normal due slots strictly after both the watermark and lastPass.
	after := watermark
	if lastPass.After(after) {
		after = lastPass
	}
	for slot := sched.Next(after); !slot.IsZero() && !slot.After(now); slot = sched.Next(slot) {
		if err := s.processSlot(ctx, stationID, tr, sched, slot, slot); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) processSlot(ctx context.Context, stationID string, tr Trigger, sched *Schedule, slot, watermark time.Time) error {
	if existing, err := s.store.Triggers().GetSlot(ctx, stationID, tr.ID, slot); err == nil && existing != nil {
		// Already evaluated: nothing to create; make sure the watermark is at
		// least this slot.
		return s.advanceWatermark(ctx, stationID, tr.ID, watermark, s.clock().UTC())
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}

	if tr.EffectiveConcurrency() == "skip" {
		active, err := s.store.Triggers().HasActiveTask(ctx, stationID, tr.ID)
		if err != nil {
			return err
		}
		if active {
			return s.recordSkipped(ctx, stationID, tr.ID, slot, watermark)
		}
	}

	start, end, err := WindowForSlot(tr, slot)
	if err != nil {
		return err
	}
	res, err := s.createTask(ctx, TaskRequest{
		StationID:   stationID,
		TriggerID:   tr.ID,
		Slot:        slot,
		Watermark:   watermark,
		WindowStart: start,
		WindowEnd:   end,
		Force:       tr.ForceEnabled(),
	})
	if err != nil {
		return err
	}
	if res != nil && res.Duplicate {
		return s.advanceWatermark(ctx, stationID, tr.ID, watermark, s.clock().UTC())
	}
	return nil
}

func (s *Service) recordSkipped(ctx context.Context, stationID, triggerID string, slot, watermark time.Time) error {
	now := s.clock().UTC()
	return s.store.InTx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Triggers().InsertSlot(ctx, &store.TriggerSlotRecord{
			StationID:  stationID,
			TriggerID:  triggerID,
			Slot:       slot,
			Outcome:    store.TriggerSlotSkippedOverlap,
			RecordedAt: now,
		}); err != nil {
			return err
		}
		return tx.Triggers().SetState(ctx, &store.TriggerStateRecord{
			StationID:         stationID,
			TriggerID:         triggerID,
			LastEvaluatedSlot: watermark.UTC(),
			UpdatedAt:         now,
		})
	})
}

func (s *Service) advanceWatermark(ctx context.Context, stationID, triggerID string, watermark, at time.Time) error {
	return s.store.Triggers().SetState(ctx, &store.TriggerStateRecord{
		StationID:         stationID,
		TriggerID:         triggerID,
		LastEvaluatedSlot: watermark.UTC(),
		UpdatedAt:         at.UTC(),
	})
}

// latestSlotLE returns the latest schedule slot at or before t.
func latestSlotLE(sched *Schedule, t time.Time) (time.Time, bool) {
	return sched.Prev(t.UTC().Truncate(time.Second).Add(time.Second))
}
