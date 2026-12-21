package retention

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/cleanup"
	"github.com/gobobr/veriproc/internal/config"
	"github.com/gobobr/veriproc/internal/store"
)

// StoreCleanupAdapter bridges the transport-neutral cleanup worker boundary
// to the durable cleanup intent store.
type StoreCleanupAdapter struct {
	Store    *store.Store
	Config   *config.Config
	Audit    *AuditLogger
	Logger   zerolog.Logger
	Clock    func() time.Time
	ClaimTTL time.Duration
}

// NewStoreCleanupAdapter constructs the store-backed cleanup adapter.
func NewStoreCleanupAdapter(st *store.Store, cfg *config.Config, audit *AuditLogger, logger zerolog.Logger) *StoreCleanupAdapter {
	return &StoreCleanupAdapter{
		Store:    st,
		Config:   cfg,
		Audit:    audit,
		Logger:   logger,
		Clock:    func() time.Time { return time.Now().UTC() },
		ClaimTTL: 5 * time.Minute,
	}
}

// Next claims the next cleanup intent and resolves its assignment roots.
func (a *StoreCleanupAdapter) Next(ctx context.Context) (*cleanup.Assignment, error) {
	if a.Store == nil {
		return nil, nil
	}
	clock := a.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	ttl := a.ClaimTTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	token := uuid.NewString()
	intent, attempt, err := a.Store.ClaimNextCleanupIntent(ctx, clock().UTC(), ttl, token)
	if err != nil {
		return nil, err
	}
	if intent == nil {
		return nil, nil
	}
	root, rel := a.resolveAssignment(intent)
	return &cleanup.Assignment{
		IntentID:   intent.IntentID,
		AttemptID:  attempt.AttemptID,
		ClaimToken: attempt.ClaimToken,
		Kind:       intent.Kind,
		StationID:  intent.StationID,
		ArchiveID:  intent.ArchiveID,
		TaskID:     intent.TaskID,
		RunID:      intent.RunID,
		Root:       root,
		Path:       rel,
	}, nil
}

func (a *StoreCleanupAdapter) resolveAssignment(intent *store.CleanupIntentRecord) (root, rel string) {
	if a.Config == nil {
		return "", ""
	}
	switch intent.Kind {
	case store.CleanupKindWorkingRoot, store.CleanupKindOrphanRoot:
		base := normalizePath(a.Config.Storage.WorkingRootBase)
		target := normalizePath(intent.TargetPath)
		if base == "" {
			return "", intent.TargetPath
		}
		r, err := filepath.Rel(base, target)
		if err != nil {
			return base, "../invalid-target"
		}
		if r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			if !strings.HasPrefix(r, "..") {
				r = "../" + r
			}
			return base, filepath.ToSlash(r)
		}
		return base, filepath.ToSlash(r)
	case store.CleanupKindArchiveEntry:
		archive, ok := a.Config.RollingArchives[intent.ArchiveID]
		if !ok || strings.TrimSpace(archive.Path) == "" {
			return "", intent.TargetPath
		}
		return normalizePath(archive.Path), filepath.ToSlash(intent.TargetPath)
	default:
		return "", intent.TargetPath
	}
}

// Submit persists a worker result and appends an outcome audit line. Logging
// failure never reverses or fails the durable cleanup result.
func (a *StoreCleanupAdapter) Submit(ctx context.Context, result cleanup.Result) error {
	if a.Store == nil {
		return nil
	}
	if err := a.Store.CompleteCleanupIntent(ctx, store.CleanupCompletion{
		IntentID:      result.IntentID,
		AttemptID:     result.AttemptID,
		ClaimToken:    result.ClaimToken,
		Success:       result.Success,
		FailureStage:  result.FailureStage,
		FailureReason: result.FailureReason,
		Outcome:       result.Outcome,
	}); err != nil {
		return err
	}
	outcome := result.Outcome
	if !result.Success {
		outcome = "failed"
	}
	if outcome == "" {
		outcome = "completed"
	}
	intent, err := a.Store.CleanupIntents().Get(ctx, result.IntentID)
	if err == nil && intent != nil {
		var line string
		switch intent.Kind {
		case store.CleanupKindWorkingRoot:
			line = "scope=working_root station_id=" + intent.StationID +
				" task_id=" + intent.TaskID + " run_id=" + intent.RunID +
				" path=" + intent.TargetPath + " result=" + outcome
		case store.CleanupKindOrphanRoot:
			line = "scope=orphan_root path=" + intent.TargetPath + " result=" + outcome
		case store.CleanupKindArchiveEntry:
			line = "scope=archive_entry archive_id=" + intent.ArchiveID +
				" path=" + intent.TargetPath + " result=" + outcome
		}
		if line != "" && a.Audit != nil {
			if lerr := a.Audit.Write(line); lerr != nil {
				a.Logger.Warn().Err(lerr).Msg("retention: cleanup audit log write failed")
			}
		}
	}
	a.Logger.Info().
		Str("intent_id", result.IntentID).
		Bool("success", result.Success).
		Str("outcome", outcome).
		Str("failure_stage", result.FailureStage).
		Str("failure_reason", result.FailureReason).
		Msg("retention: cleanup result recorded")
	return nil
}
