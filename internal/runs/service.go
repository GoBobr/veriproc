// Package runs implements the run lifecycle: it prepares runs for tasks,
// freezes input manifests, computes processing fingerprints, dispatches work
// through an executor, observes job progress, and finalizes runs by recording
// log artifacts and electing canonical runs.
//
// Spec references:
//   - §3.7 Run identity, retry, working root
//   - §3.8 Resolved input manifest (frozen at preparation)
//   - §3.15 Processing fingerprint
//   - §5.6 Run completion gate
//   - §7.5 Lifecycle scenarios
package runs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	osExec "os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/canonjson"
	"github.com/gobobr/veriproc/internal/executor"
	"github.com/gobobr/veriproc/internal/policy"
	"github.com/gobobr/veriproc/internal/stations"
	"github.com/gobobr/veriproc/internal/store"
	"github.com/gobobr/veriproc/internal/triggers"
)

// Sentinel errors. Package-level so HTTP handlers can map them to API codes.
var (
	ErrRunNotFound            = errors.New("runs: run not found")
	ErrInvalidStateTransition = errors.New("runs: invalid state transition")
	ErrTaskNotFound           = errors.New("runs: task not found")
	ErrUnknownStation         = errors.New("runs: unknown station")
	ErrJobNotFound            = errors.New("runs: job not found")
	// ErrReconciliationInProgress is returned by Cancel/PromoteCanonical when
	// the reconciler currently holds soft ownership of the run (Spec §3.13 /
	// §7.8). The HTTP layer maps this to 409 reconciliation_in_progress.
	ErrReconciliationInProgress = errors.New("runs: reconciliation in progress")
	// ErrFatalPrepare is returned by PrepareRun when the failure is permanent
	// and the task must not be retried automatically. The dispatcher uses this
	// to transition the task to "failed" instead of looping indefinitely.
	// Examples: mandatory input not found for a non-join task, working root
	// cannot be created.
	ErrFatalPrepare = errors.New("runs: fatal preparation error")
	// ErrWaitingInputs is returned by PrepareRun for join-created tasks whose
	// mandatory inputs are not all available yet. The dispatcher parks these
	// tasks in waiting_inputs until another join producer wakes them.
	ErrWaitingInputs = errors.New("runs: waiting for mandatory inputs")
	// ErrFatalDispatch is returned by Dispatch when the failure is permanent
	// and the run must not be retried automatically. Examples: executor type
	// not configured in instance.yaml.
	ErrFatalDispatch = errors.New("runs: fatal dispatch error")
	// ErrPublicationPending means finalization is waiting for the asynchronous
	// publication worker; it is not a failure.
	ErrPublicationPending = errors.New("runs: publication pending")
	// ErrPublicationBlocked means a required publication failed or conflicted.
	// The run is terminally failed with failure_stage=publication and keeps its
	// validated artifacts; audited same-run republication can reopen it.
	ErrPublicationBlocked = errors.New("runs: publication blocked")
	// ErrFinalizationInProgress means another finalizer owns the completion
	// transaction; the caller can simply re-read the run.
	ErrFinalizationInProgress = errors.New("runs: finalization in progress")
)

// Service drives the run lifecycle. It is safe for concurrent use; per-run
// state transitions are guarded by conditional UPDATE statements at the store
// layer (Spec §5.6 lag tolerance).
type Service struct {
	store               *store.Store
	execRegistry        *executor.Registry
	resolver            stations.Resolver
	workingRootBase     string
	clock               func() time.Time
	idFactory           func() string
	registerGroup       GroupRegistrar
	notifyGroupComplete GroupCompleteNotifier
	instanceID          string
	instanceRoot        string
	definitions         map[string]any
	executionEnv        map[string]string
	facility            map[string]string
	rollingArchives     map[string]string
	productCategories   map[string][]string
	generators          map[string]string
	jobOrderPaths       string // "relative" or "absolute"
	naming              policy.Naming
	integrity           policy.Integrity
	logger              zerolog.Logger
	// publicationLogMu serializes append-and-register updates to each run's
	// publication.log so concurrent workers cannot interleave lines or race
	// the log artifact's size metadata.
	publicationLogMu sync.Mutex
}

// GroupRegistrar is the optional callback invoked after PrepareRun when a
// task carries a non-empty SplitGroupID (Spec §3.11). The runs package does
// not import the groups package directly to keep the dependency one-way.
type GroupRegistrar func(ctx context.Context, splitGroupID, runID, taskID string) error

// GroupCompleteNotifier is the optional callback invoked after a run is
// finalised as canonical and belongs to a split group. The caller is
// responsible for aggregating the group and triggering any downstream action
// (e.g. auto-submitting the fan-in station). Called asynchronously in a
// goroutine so it does not block finalization.
type GroupCompleteNotifier func(ctx context.Context, splitGroupID string)

// Config configures a Service.
type Config struct {
	Store               *store.Store
	Executors           *executor.Registry
	Resolver            stations.Resolver
	WorkingRootBase     string
	Clock               func() time.Time
	IDFactory           func() string
	RegisterGroup       GroupRegistrar
	NotifyGroupComplete GroupCompleteNotifier
	InstanceID          string
	InstanceRoot        string
	Definitions         map[string]any
	ExecutionEnv        map[string]string
	Facility            map[string]string
	RollingArchives     map[string]string
	ProductCategories   map[string][]string
	Generators          map[string]string
	JobOrderPaths       string // "relative" (default) or "absolute"
	Naming              policy.Naming
	Integrity           policy.Integrity
	Logger              zerolog.Logger
}

// NewService constructs a Service. WorkingRootBase defaults to
// $XDG_CACHE_HOME/veriproc/runs (via os.UserCacheDir) when empty;
// tests typically supply a t.TempDir().
func NewService(cfg Config) *Service {
	if cfg.Clock == nil {
		cfg.Clock = func() time.Time { return time.Now().UTC() }
	}
	if cfg.IDFactory == nil {
		cfg.IDFactory = defaultRunID
	}
	if cfg.WorkingRootBase == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			base = os.TempDir()
		}
		cfg.WorkingRootBase = filepath.Join(base, "veriproc", "runs")
	}
	if abs, err := filepath.Abs(cfg.WorkingRootBase); err == nil {
		cfg.WorkingRootBase = abs
	}
	cfg.RollingArchives = absPathMap(cfg.RollingArchives)
	cfg.Naming = cfg.Naming.WithDefaults()
	cfg.Integrity = cfg.Integrity.WithDefaults()
	return &Service{
		store:               cfg.Store,
		execRegistry:        cfg.Executors,
		resolver:            cfg.Resolver,
		workingRootBase:     cfg.WorkingRootBase,
		clock:               cfg.Clock,
		idFactory:           cfg.IDFactory,
		registerGroup:       cfg.RegisterGroup,
		notifyGroupComplete: cfg.NotifyGroupComplete,
		instanceID:          cfg.InstanceID,
		instanceRoot:        cfg.InstanceRoot,
		definitions:         cloneAnyMap(cfg.Definitions),
		executionEnv:        cloneStringMap(cfg.ExecutionEnv),
		facility:            cloneStringMap(cfg.Facility),
		rollingArchives:     cloneStringMap(cfg.RollingArchives),
		productCategories:   cloneStringSliceMap(cfg.ProductCategories),
		generators:          cloneStringMap(cfg.Generators),
		jobOrderPaths:       cfg.JobOrderPaths,
		naming:              cfg.Naming,
		integrity:           cfg.Integrity,
		logger:              cfg.Logger,
	}
}

func defaultRunID() string {
	id, err := uuid.NewV7()
	if err != nil {
		// Fall back to v4 to avoid surfacing clock errors; collisions are
		// astronomically unlikely.
		id = uuid.New()
	}
	return "run-" + id.String()
}

// PrepareRun creates a new run for a task, freezes its (stub) manifest,
// computes its processing fingerprint, and transitions it to "ready".
//
// The retry index is assigned by counting existing runs for the task; the
// UNIQUE(task_id, retry_index) constraint serializes any race.
//
// Spec §3.7, §3.8, §3.10, §7.5.2.
func (s *Service) PrepareRun(ctx context.Context, taskID string) (*store.RunRecord, error) {
	task, err := s.store.Tasks().Get(ctx, taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrTaskNotFound
		}
		return nil, err
	}
	rev, err := s.resolver.Resolve(ctx, task.DestinationStationID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnknownStation, err)
	}

	maxRetry, err := s.store.Runs().MaxRetryIndex(ctx, taskID)
	if err != nil {
		return nil, err
	}
	retryIndex := maxRetry + 1

	runID := s.idFactory()
	now := s.clock().UTC()
	workingRoot := s.workingRootPath(rev, task, runID, retryIndex, now)

	run := &store.RunRecord{
		RunID:             runID,
		TaskID:            taskID,
		StationRevisionID: rev.RevisionID,
		RetryIndex:        retryIndex,
		WorkingRoot:       workingRoot,
		State:             "preparing",
		Canonicality:      "pending",
		CreatedAt:         now,
	}

	if err := materializeWorkingRoot(workingRoot); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFatalPrepare, err)
	}
	runRef := fmt.Sprintf("%s/r%d", taskID, retryIndex)
	manifest, err := s.resolveManifest(ctx, runID, runRef, task, rev, workingRoot)
	if err != nil {
		_ = os.RemoveAll(workingRoot)
		var missing *missingMandatoryInputError
		if errors.As(err, &missing) && isJoinTask(task) {
			return nil, fmt.Errorf("%w: %w", ErrWaitingInputs, err)
		}
		return nil, fmt.Errorf("%w: %w", ErrFatalPrepare, err)
	}
	// Trigger parameters are resolved and frozen into the execution context
	// during run preparation so they participate in the processing
	// fingerprint. Non-triggered runs omit the trigger block entirely and keep
	// their existing fingerprint payload unchanged.
	runCtx := s.buildRunContext(run, task, rev, "")
	triggerArgs, triggerEnv, terr := s.resolveTriggerExecution(rev, task, runCtx)
	if terr != nil {
		_ = os.RemoveAll(workingRoot)
		return nil, fmt.Errorf("%w: %w", ErrFatalPrepare, terr)
	}
	fingerprintValue := computeFingerprint(rev, manifest, task.Force, task.WindowStart, task.WindowEnd, task.TriggerID, task.ScheduledSlot, triggerArgs, triggerEnv)

	// Spec §3.15: if the fingerprint is already canonically owned and this
	// run is not forced, fail before creating any DB records or dispatching.
	// Forced runs bypass this check so operators can always trigger a fresh
	// execution; if execution actually happens the run will go downstream
	// regardless of canonicality (§3.8, §3.12).
	if !task.Force {
		if fp, gerr := s.store.Fingerprints().GetByValue(ctx, fingerprintValue); gerr == nil && fp.CanonicalRunID != "" {
			_ = os.RemoveAll(workingRoot)
			canonRef := fp.CanonicalRunID // fallback to raw ID
			if cr, rerr := s.store.Runs().Get(ctx, fp.CanonicalRunID); rerr == nil {
				canonRef = fmt.Sprintf("%s/r%d", cr.TaskID, cr.RetryIndex)
			}
			return nil, fmt.Errorf("%w: duplicate fingerprint — already canonically processed as %s", ErrFatalPrepare, canonRef)
		}
	}

	err = s.store.InTx(ctx, func(tx *store.Tx) error {
		if err := tx.Runs().Insert(ctx, run); err != nil {
			return err
		}
		if err := tx.Manifests().Insert(ctx, manifest); err != nil {
			return err
		}
		if _, err := tx.Fingerprints().Upsert(ctx, fingerprintValue); err != nil {
			return err
		}
		if err := tx.Runs().MarkPrepared(ctx, runID, fingerprintValue, now); err != nil {
			return err
		}
		return tx.Tasks().SetLatestRun(ctx, taskID, retryIndex)
	})
	if err != nil {
		return nil, err
	}
	if s.registerGroup != nil && task.SplitGroupID != "" {
		if err := s.registerGroup(ctx, task.SplitGroupID, runID, taskID); err != nil {
			return nil, fmt.Errorf("register split group: %w", err)
		}
	}
	prepared, err := s.store.Runs().Get(ctx, runID)
	if err != nil {
		return nil, err
	}
	trigger := "client"
	if task.ParentTaskID != "" {
		if task.ParentRunRetryIndex.Valid {
			trigger = fmt.Sprintf("%s/r%d", task.ParentTaskID, task.ParentRunRetryIndex.Int64)
		} else {
			trigger = "task:" + task.ParentTaskID
		}
	}
	s.logger.Info().
		Str("run_ref", runRef).
		Str("station", rev.StationID).
		Str("working_root", prepared.WorkingRoot).
		Time("window_start", task.WindowStart).
		Time("window_end", task.WindowEnd).
		Str("trigger", trigger).
		Msg("run prepared")
	return prepared, nil
}

// Dispatch submits a "ready" run to the executor and records the resulting
// job. Idempotent: if the run is already dispatched (or further), it returns
// the existing run unchanged.
//
// Spec §3.9, §7.5.3.
func (s *Service) Dispatch(ctx context.Context, runID string) (*store.RunRecord, error) {
	run, err := s.store.Runs().Get(ctx, runID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	switch run.State {
	case "dispatched", "running", "finalizing", "complete", "failed", "cancelled":
		return run, nil
	case "ready":
		// continue
	default:
		return nil, fmt.Errorf("%w: cannot dispatch run in state %q", ErrInvalidStateTransition, run.State)
	}

	jobOrderPath, jobOrderArtifact, err := s.writeJobOrder(ctx, run)
	if err != nil {
		return nil, fmt.Errorf("%w: write job-order: %w", ErrFatalDispatch, err)
	}

	taskHistoryArtifact, err := s.writeTaskHistory(ctx, run)
	if err != nil {
		return nil, fmt.Errorf("write task history: %w", err)
	}

	// Resolve the station execution from the station revision's declared execution.
	var executable string
	var resolvedArgs []string
	var execCfg stations.Execution
	rev, rerr := s.store.Stations().Get(ctx, run.StationRevisionID)
	if rerr != nil {
		return nil, rerr
	}

	task, err := s.store.Tasks().Get(ctx, run.TaskID)
	if err != nil {
		return nil, fmt.Errorf("dispatch: fetch task: %w", err)
	}

	runCtx := s.buildRunContext(run, task, rev, jobOrderPath)
	if rev.DeclaredExecution != "" {
		if jerr := json.Unmarshal([]byte(rev.DeclaredExecution), &execCfg); jerr == nil {
			executable = execCfg.Executable
			// Build runtime context and resolve args.
			resolvedArgs, err = stations.ResolveArgs(execCfg.Args, runCtx)
			if err != nil {
				return nil, fmt.Errorf("dispatch: resolve execution args: %w", err)
			}
		}
	}
	triggerArgs, triggerEnv, err := s.resolveTriggerExecution(rev, task, runCtx)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve trigger execution: %w", ErrFatalDispatch, err)
	}
	resolvedArgs = append(resolvedArgs, triggerArgs...)
	mergedEnv := cloneStringMap(s.executionEnv)
	for k, v := range triggerEnv {
		mergedEnv[k] = v
	}

	runRef := fmt.Sprintf("%s/r%d", run.TaskID, run.RetryIndex)
	desc := executor.JobDescription{
		RunID:        run.RunID,
		WorkingRoot:  run.WorkingRoot,
		JobOrderPath: jobOrderPath,
		StationID:    rev.StationID,
		TaskID:       run.TaskID,
		RetryIndex:   run.RetryIndex,
		RunRef:       runRef,
		Executable:   executable,
		Args:         resolvedArgs,
		WindowStart:  task.WindowStart,
		WindowEnd:    task.WindowEnd,
		Mode:         execCfg.Mode,
		Resources: executor.ResourceRequest{
			CPUsPerTask:            execCfg.Resources.CPUsPerTask,
			MemGB:                  execCfg.Resources.MemGB,
			Walltime:               execCfg.Resources.Walltime,
			EnforceContainerLimits: execCfg.Resources.EnforceContainerLimits,
		},
		Slurm: executor.SlurmOverrides{
			Partition: execCfg.Slurm.Partition,
			Account:   execCfg.Slurm.Account,
			QOS:       execCfg.Slurm.QOS,
			ExtraArgs: append([]string(nil), execCfg.Slurm.ExtraArgs...),
		},
		Container: executor.ContainerConfig{
			Image:      execCfg.Container.Image,
			Mounts:     append([]string(nil), execCfg.Container.Mounts...),
			User:       execCfg.Container.User,
			Entrypoint: execCfg.Container.Entrypoint,
		},
		Environment:       mergedEnv,
		SplitGroupID:      task.SplitGroupID,
		StationConfigDir:  filepath.Dir(executable),
		InstanceRoot:      s.instanceRoot,
		ScheduleTriggerID: task.TriggerID,
		ScheduledSlot:     taskScheduledSlot(task),
	}
	exec, err := s.execRegistry.Resolve(desc.Mode)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFatalDispatch, err)
	}
	submission, err := exec.Submit(ctx, desc)
	if err != nil {
		// Permanent infrastructure failures (command not in PATH, SSH transport
		// error, missing executable, etc.) must not be retried indefinitely.
		if errors.Is(err, osExec.ErrNotFound) || errors.Is(err, executor.ErrFatalSubmit) {
			return nil, fmt.Errorf("%w: executor submit: %w", ErrFatalDispatch, err)
		}
		return nil, fmt.Errorf("executor submit: %w", err)
	}
	if submission.ExecutorType == "" {
		submission.ExecutorType = exec.Type()
	}

	now := s.clock().UTC()
	job := &store.JobRecord{
		JobID:             "job-" + sha12(run.RunID+"-"+submission.SchedulerID),
		RunID:             run.RunID,
		Executor:          submission.ExecutorType,
		SchedulerID:       submission.SchedulerID,
		SchedulerState:    string(executor.StatusQueued),
		SubmissionAttempt: 1,
		SubmittedAt:       nullTime(now),
		LastObservedAt:    nullTime(now),
	}
	err = s.store.InTx(ctx, func(tx *store.Tx) error {
		if err := tx.Jobs().Insert(ctx, job); err != nil {
			return err
		}
		if jobOrderArtifact != nil {
			if err := tx.Artifacts().Insert(ctx, jobOrderArtifact); err != nil {
				return err
			}
		}
		if taskHistoryArtifact != nil {
			if err := tx.Artifacts().Insert(ctx, taskHistoryArtifact); err != nil {
				return err
			}
		}
		return tx.Runs().MarkDispatched(ctx, run.RunID, now)
	})
	if err != nil {
		return nil, err
	}
	s.logger.Debug().
		Str("run_ref", runRef).
		Str("station", rev.StationID).
		Time("window_start", task.WindowStart).
		Time("window_end", task.WindowEnd).
		Str("executor", submission.ExecutorType).
		Str("scheduler_id", submission.SchedulerID).
		Msg("run dispatched")
	return s.store.Runs().Get(ctx, run.RunID)
}

// Poll observes the active job for a run and advances run state per the
// observation. Returns the (possibly updated) run.
//
// Spec §5.6: completion of a scheduler job alone does NOT mark the run
// complete; Poll only transitions running→finalizing on a SUCCEEDED
// observation. Finalize handles the actual completion gate.
func (s *Service) Poll(ctx context.Context, runID string) (*store.RunRecord, error) {
	run, err := s.store.Runs().Get(ctx, runID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	jobs, err := s.store.Jobs().ListByRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if len(jobs) == 0 {
		return run, nil
	}
	job := jobs[len(jobs)-1]
	if job.SchedulerID == "" {
		return run, nil
	}
	exec, err := s.execRegistry.Resolve(job.Executor)
	if err != nil {
		return nil, fmt.Errorf("executor poll: resolve executor %q for job %s: %w", job.Executor, job.JobID, err)
	}
	obs, err := exec.Poll(ctx, job.SchedulerID)
	if err != nil {
		return nil, fmt.Errorf("executor poll: %w", err)
	}
	now := s.clock().UTC()
	if err := s.store.Jobs().UpdateState(ctx, job.JobID, string(obs.Status), now, obs.Status.IsTerminal()); err != nil {
		return nil, err
	}
	if obs.Node != "" {
		_ = s.store.Jobs().SetNode(ctx, job.JobID, obs.Node) // best-effort; non-fatal
	}
	if obs.Elapsed != "" {
		_ = s.store.Jobs().SetElapsedTime(ctx, job.JobID, obs.Elapsed) // best-effort; non-fatal
	}

	runRef := fmt.Sprintf("%s/r%d", run.TaskID, run.RetryIndex)
	switch obs.Status {
	case executor.StatusRunning:
		if run.State == "dispatched" {
			if err := s.store.Runs().MarkRunning(ctx, runID, now); err != nil && !errors.Is(err, store.ErrInvalidTransition) {
				return nil, err
			}
			_ = s.store.Tasks().SetState(ctx, run.TaskID, "running", "")
			ev := s.logger.Info().Str("run_ref", runRef).Str("executor", job.Executor)
			if obs.Node != "" {
				ev = ev.Str("node", obs.Node)
			}
			ev.Msg("job started")
		}
	case executor.StatusSucceeded:
		// Move to finalizing; Finalize() will gate completion on artifacts.
		if err := s.store.Runs().MarkReadyForFinalization(ctx, runID); err != nil && !errors.Is(err, store.ErrInvalidTransition) {
			return nil, err
		}
		ev := s.logger.Info().Str("run_ref", runRef).Str("status", "succeeded").Str("executor", job.Executor)
		if obs.Node != "" {
			ev = ev.Str("node", obs.Node)
		}
		ev.Msg("job finished")
	case executor.StatusFailed:
		reason := obs.FailureMsg
		if reason == "" {
			reason = "executor reported failure"
		}
		_ = s.store.Runs().SetFailureStage(ctx, runID, "execution")
		markErr := s.store.Runs().MarkFailed(ctx, runID, reason, now)
		if markErr != nil && !errors.Is(markErr, store.ErrInvalidTransition) {
			return nil, markErr
		}
		ev := s.logger.Info().Str("run_ref", runRef).Str("status", "failed").Str("reason", reason).Str("executor", job.Executor)
		if obs.Node != "" {
			ev = ev.Str("node", obs.Node)
		}
		ev.Msg("job finished")
		_ = s.store.Tasks().SetState(ctx, run.TaskID, "failed", reason)
		if logArts, werr := s.collectRunLogs(run); werr == nil {
			for _, logArt := range logArts {
				logArt.ValidationStatus = "failed"
				_ = s.store.Artifacts().Insert(ctx, logArt)
			}
		}
		// Only contribute to join downstream on the actual state transition (not
		// on repeated poll ticks where the run is already failed).
		if markErr == nil {
			if err := s.contributeToJoinDownstream(ctx, run, now); err != nil {
				s.logger.Warn().Err(err).Str("run_ref", runRef).Msg("join downstream contribution after run failure")
			}
		}
	case executor.StatusCancelled:
		_ = s.store.Runs().SetFailureStage(ctx, runID, "execution")
		markErr := s.store.Runs().MarkFailed(ctx, runID, "cancelled", now)
		if markErr != nil && !errors.Is(markErr, store.ErrInvalidTransition) {
			return nil, markErr
		}
		ev := s.logger.Info().Str("run_ref", runRef).Str("status", "cancelled").Str("executor", job.Executor)
		if obs.Node != "" {
			ev = ev.Str("node", obs.Node)
		}
		ev.Msg("job finished")
		_ = s.store.Tasks().SetState(ctx, run.TaskID, "failed", "cancelled")
		if markErr == nil {
			if err := s.contributeToJoinDownstream(ctx, run, now); err != nil {
				s.logger.Warn().Err(err).Str("run_ref", runRef).Msg("join downstream contribution after run cancellation")
			}
		}
	case executor.StatusUnknown:
		// Safety net: if sacct returns an unrecognised state but cancellation was
		// requested, treat the job as cancelled so the run doesn't stay stuck.
		if run.CancellationRequestedAt.Valid {
			_ = s.store.Runs().SetFailureStage(ctx, runID, "execution")
			markErr := s.store.Runs().MarkFailed(ctx, runID, "cancelled", now)
			if markErr != nil && !errors.Is(markErr, store.ErrInvalidTransition) {
				return nil, markErr
			}
			s.logger.Info().Str("run_ref", runRef).Str("status", "cancelled").Str("executor", job.Executor).Msg("job finished (unknown state, cancellation requested)")
			_ = s.store.Tasks().SetState(ctx, run.TaskID, "failed", "cancelled")
			if markErr == nil {
				if err := s.contributeToJoinDownstream(ctx, run, now); err != nil {
					s.logger.Warn().Err(err).Str("run_ref", runRef).Msg("join downstream contribution after run cancellation")
				}
			}
		}
	}
	return s.store.Runs().Get(ctx, runID)
}

// GetRun returns a run by id.
func (s *Service) GetRun(ctx context.Context, runID string) (*store.RunRecord, error) {
	r, err := s.store.Runs().Get(ctx, runID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return r, nil
}

func (s *Service) IsStationPausedForRun(ctx context.Context, stationRevisionID string) (bool, error) {
	rev, err := s.store.Stations().Get(ctx, stationRevisionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, ErrUnknownStation
		}
		return false, err
	}
	return s.store.StationControls().IsPaused(ctx, rev.StationID)
}

func (s *Service) GetTask(ctx context.Context, taskID string) (*store.TaskRecord, error) {
	t, err := s.store.Tasks().Get(ctx, taskID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrTaskNotFound
	}
	return t, err
}

// ListRuns paginates runs.
func (s *Service) ListRuns(ctx context.Context, f store.RunListFilter) (*store.RunListPage, error) {
	return s.store.Runs().List(ctx, f)
}

// ListJobsForRun returns all jobs of a run.
func (s *Service) ListJobsForRun(ctx context.Context, runID string) ([]*store.JobRecord, error) {
	return s.store.Jobs().ListByRun(ctx, runID)
}

// GetJob returns a job by id.
func (s *Service) GetJob(ctx context.Context, jobID string) (*store.JobRecord, error) {
	j, err := s.store.Jobs().Get(ctx, jobID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrJobNotFound
		}
		return nil, err
	}
	return j, nil
}

// ListArtifacts returns artifacts produced by a run.
func (s *Service) ListArtifacts(ctx context.Context, runID, logicalType string) ([]*store.ArtifactRecord, error) {
	return s.store.Artifacts().ListByRun(ctx, runID, logicalType)
}

// GetArtifact returns a single artifact.
func (s *Service) GetArtifact(ctx context.Context, artifactID string) (*store.ArtifactRecord, error) {
	a, err := s.store.Artifacts().Get(ctx, artifactID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return a, nil
}

// ListPublicationsByArtifact returns all rolling-archive publications for an
// artifact (Spec §5.5.6). Returns nil on missing artifact rather than an
// error so the caller can simply omit the publication summary.
func (s *Service) ListPublicationsByArtifact(ctx context.Context, artifactID string) ([]*store.PublicationRecord, error) {
	return s.store.Publications().ListByArtifact(ctx, artifactID)
}

// ----- helpers --------------------------------------------------------------

func mapStoreErr(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return ErrRunNotFound
	}
	if errors.Is(err, store.ErrInvalidTransition) {
		return ErrInvalidStateTransition
	}
	return err
}

func materializeWorkingRoot(root string) error {
	for _, rel := range []string{"input", "output", "logs", "temp", "manifest"} {
		if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) resolveManifest(ctx context.Context, runID string, runRef string, task *store.TaskRecord, rev *store.StationRevisionRecord, workingRoot string) (*store.ManifestRecord, error) {
	manifest := &store.ManifestRecord{ManifestID: "mf-" + sha12(runID), RunID: runID}
	if rev.DeclaredInputs == "" {
		return manifest, nil
	}
	var inputs []stations.InputDefinition
	if err := json.Unmarshal([]byte(rev.DeclaredInputs), &inputs); err != nil {
		return nil, fmt.Errorf("parse declared inputs: %w", err)
	}
	var rollingFolders map[string][]string
	if rev.RollingFolders != "" {
		if err := json.Unmarshal([]byte(rev.RollingFolders), &rollingFolders); err != nil {
			return nil, fmt.Errorf("parse rolling folders: %w", err)
		}
	}
	// resolvedWinnerComponents accumulates the parsed filename components for
	// every winner that has been selected so far, keyed by file_type. Filter
	// rules referencing a source_file_type read from this map.
	resolvedWinnerComponents := make(map[string][]map[string]string)
	seqCounter := 0
	for inputIdx, input := range inputs {
		if input.Source == "upstream" {
			candidates, err := s.upstreamSelectCandidates(task, input)
			if err != nil {
				return nil, err
			}
			for winnerIdx, winner := range candidates {
				entry := store.ManifestEntry{
					EntryID:          fmt.Sprintf("ent-%s-%02d-%02d", sha12(runID+":"+input.FileType), inputIdx, winnerIdx),
					ObjectSequence:   seqCounter,
					FileType:         input.FileType,
					Category:         input.Category,
					Optional:         input.Optional,
					ObjectKind:       winner.ObjectKind,
					SelectionReason:  winner.Reason,
					SourcePrecedence: winner.FolderPriority + 1,
				}
				seqCounter++
				info, err := os.Stat(winner.Path)
				if err != nil {
					return nil, fmt.Errorf("upstream input %s: %w", input.FileType, err)
				}
				linkName := safeInputLinkName(seqCounter-1, input.FileType, filepath.Base(winner.Path))
				linkPath := filepath.Join(workingRoot, "input", linkName)
				_ = os.Remove(linkPath)
				if err := os.Symlink(winner.Path, linkPath); err != nil {
					return nil, fmt.Errorf("symlink upstream input %s: %w", input.FileType, err)
				}
				entry.Path = filepath.ToSlash(filepath.Join("input", linkName))
				entry.Present = true
				entry.Size = info.Size()
				entry.MTime = nullTime(info.ModTime().UTC())
				entry.Checksum, entry.ChecksumAlgo, entry.ChecksumSource = availableChecksum(winner.Path, s.integrity)
				entry.VersionMetadata = versionMetadata(winner.Path)
				manifest.Entries = append(manifest.Entries, entry)
			}
			if len(candidates) == 0 {
				return nil, &missingMandatoryInputError{FileType: input.FileType, Category: input.Category, Reason: missingUpstreamInputReason(task, input.FileType)}
			}
			continue
		}
		effectivePattern := s.effectiveInputFilenamePattern(input)
		windowMatch := defaultWindowMatch(effectivePattern, s.naming, input)
		folders := s.productCategories[input.Category]
		if override := rollingFolders[input.Category]; len(override) > 0 {
			folders = override
		}
		winners, missingReason, err := s.classicalSelectCandidates(runRef, input, folders, task, resolvedWinnerComponents)
		if err != nil {
			return nil, err
		}
		if len(winners) == 0 {
			entry := store.ManifestEntry{
				EntryID:                  fmt.Sprintf("ent-%s-%02d-miss", sha12(runID+":"+input.FileType), inputIdx),
				ObjectSequence:           seqCounter,
				FileType:                 input.FileType,
				Category:                 input.Category,
				Optional:                 input.Optional,
				Present:                  false,
				EffectiveFilenamePattern: effectivePattern,
				WindowMatch:              windowMatch,
				SelectionReason:          missingReason,
			}
			seqCounter++
			manifest.Entries = append(manifest.Entries, entry)
			if !input.Optional {
				return nil, &missingMandatoryInputError{FileType: input.FileType, Category: input.Category, Reason: missingReason}
			}
			s.logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
				Str("input_key", input.FileType).Bool("optional", input.Optional).
				Str("reason", missingReason).Msg("matcher: missing optional input")
			continue
		}
		for winnerIdx, winner := range winners {
			// Accumulate parsed components for use by subsequent filter rules.
			if winner.FilenameComponents != "" {
				var comps map[string]string
				if err := json.Unmarshal([]byte(winner.FilenameComponents), &comps); err == nil {
					resolvedWinnerComponents[input.FileType] = append(resolvedWinnerComponents[input.FileType], comps)
				}
			}
			entry := store.ManifestEntry{
				EntryID:                  fmt.Sprintf("ent-%s-%02d-%02d", sha12(runID+":"+input.FileType), inputIdx, winnerIdx),
				ObjectSequence:           seqCounter,
				FileType:                 input.FileType,
				Category:                 input.Category,
				Optional:                 input.Optional,
				EffectiveFilenamePattern: winner.EffectivePattern,
				FilenameComponents:       winner.FilenameComponents,
				WindowMatch:              winner.WindowMatch,
				ObjectKind:               winner.ObjectKind,
				SourceArchiveID:          winner.ArchiveID,
				SourcePrecedence:         winner.FolderPriority + 1,
				SelectionReason:          winner.Reason,
				IntervalGroupKey:         winner.IntervalGroupKey,
				FolderPriority:           winner.FolderPriority,
				Discriminator:            winner.Discriminator,
				WinnerMetadata:           winner.WinnerMetadata,
			}
			seqCounter++
			info, err := os.Stat(winner.Path)
			if err != nil {
				return nil, err
			}
			linkName := safeInputLinkName(seqCounter-1, input.FileType, filepath.Base(winner.Path))
			linkPath := filepath.Join(workingRoot, "input", linkName)
			_ = os.Remove(linkPath)
			if err := os.Symlink(winner.Path, linkPath); err != nil {
				return nil, fmt.Errorf("symlink input %s: %w", input.FileType, err)
			}
			entry.Path = filepath.ToSlash(filepath.Join("input", linkName))
			entry.Present = true
			if winner.ObjectKind == store.ObjectKindRegularFile {
				entry.Size = info.Size()
			}
			entry.MTime = nullTime(info.ModTime().UTC())
			if winner.ObjectKind == store.ObjectKindRegularFile {
				entry.Checksum, entry.ChecksumAlgo, entry.ChecksumSource = availableChecksum(winner.Path, s.integrity)
			}
			entry.VersionMetadata = versionMetadata(winner.Path)
			manifest.Entries = append(manifest.Entries, entry)
		}
	}
	_ = ctx
	return manifest, nil
}

// upstreamPayload is the persisted task-out `inputs:` declaration shape:
// a JSON array of {file_type, files} (see taskOutInputYAML in finalize.go).
type upstreamPayload struct {
	FileType string   `json:"file_type"`
	Files    []string `json:"files"`
}

// missingUpstreamInputReason explains why an upstream-sourced input found no
// file list.
func missingUpstreamInputReason(task *store.TaskRecord, fileType string) string {
	if len(task.DeclaredInputs) == 0 {
		return "task has no upstream-declared inputs payload (created without task-out inputs:)"
	}
	return "upstream-declared inputs payload does not list file_type " + fileType
}

// upstreamSelectCandidates returns the upstream-declared file list for the
// input from the task's stored task-out payload. It requires no window
// matching or folder scanning; staging is handled by the caller.
func (s *Service) upstreamSelectCandidates(task *store.TaskRecord, input stations.InputDefinition) ([]selectedInputCandidate, error) {
	if len(task.DeclaredInputs) == 0 {
		return nil, nil
	}
	var payload []upstreamPayload
	if err := json.Unmarshal(task.DeclaredInputs, &payload); err != nil {
		return nil, fmt.Errorf("parse task declared inputs: %w", err)
	}
	for _, in := range payload {
		if in.FileType != input.FileType {
			continue
		}
		candidates := make([]selectedInputCandidate, 0, len(in.Files))
		for _, f := range in.Files {
			candidates = append(candidates, selectedInputCandidate{
				Path:          f,
				ObjectKind:    store.ObjectKindRegularFile,
				Reason:        "upstream-declared (task-out inputs)",
				Discriminator: filepath.Base(f),
			})
		}
		return candidates, nil
	}
	return nil, nil
}

// selectedInputCandidate is one winner produced by the classical matcher.
type selectedInputCandidate struct {
	Path               string
	ObjectKind         string
	ArchiveID          string
	FolderPriority     int
	Reason             string
	EffectivePattern   string
	FilenameComponents string
	WindowMatch        string
	IntervalGroupKey   string
	Discriminator      string
	WinnerMetadata     string
}

type missingMandatoryInputError struct {
	FileType string
	Category string
	Reason   string
}

func (e *missingMandatoryInputError) Error() string {
	return fmt.Sprintf("mandatory input %s not found in category %s: %s", e.FileType, e.Category, e.Reason)
}

func isJoinTask(task *store.TaskRecord) bool {
	if task == nil || len(task.RoutingContent) == 0 {
		return false
	}
	var routing map[string]any
	if err := json.Unmarshal(task.RoutingContent, &routing); err != nil {
		return false
	}
	if mode, ok := routing["routing_mode"].(string); ok && mode == "join" {
		return true
	}
	_, ok := routing["join_id"].(string)
	return ok
}

// joinExpectedCount returns the number of upstream producers for a join target
// by delegating to the optional JoinCounter capability of the resolver.
// Returns 0 when the resolver does not implement JoinCounter.
func (s *Service) joinExpectedCount(joinID, targetStationID string) int {
	if jc, ok := s.resolver.(stations.JoinCounter); ok {
		return jc.CountJoinProducers(joinID, targetStationID)
	}
	return 0
}

// classicalCandidate is an internal struct holding a parsed candidate during
// classical matching before winner selection.
type classicalCandidate struct {
	Path             string
	ObjectKind       string
	ArchiveID        string
	FolderPriority   int // 0-indexed; 0 = first (highest-priority) configured folder
	EffectivePattern string
	WindowMatch      string
	ParsedComponents map[string]string
	GenTimeStr       string
	GenTime          time.Time
	IsSentinel       bool   // true when GenTimeStr cannot be parsed as a real timestamp
	Discriminator    string // captured suffix from post-generation wildcard
	IntervalGroupKey string // file_type|start_time|end_time, or just file_type when unstructured
	UnreadableErr    error  // non-nil: entry could not be inspected; excluded from selection
}

// classicalSelectCandidates implements the classical input matching algorithm.
// It scans all configured folders, groups valid candidates by logical interval,
// and selects one winner per group using the classical comparison order:
//  1. Newest real parsed generation time (sentinels rank last).
//  2. Lexicographically greatest discriminator/suffix when generation time ties.
//  3. Lowest folder-priority index (first configured folder) when discriminator ties.
//  4. Lexicographically smallest full source path as a stable fallback.
//
// resolvedWinnerComponents maps file_type → list of parsed filename component
// maps for winners already selected earlier in the same manifest resolution.
// Filter rules declared on input may use these to constrain the candidate set.
//
// It returns one selectedInputCandidate per logical interval group. The second
// return value is the reason string for a missing-input entry when the slice is empty.
func (s *Service) classicalSelectCandidates(
	runRef string,
	input stations.InputDefinition,
	folders []string,
	task *store.TaskRecord,
	resolvedWinnerComponents map[string][]map[string]string,
) ([]selectedInputCandidate, string, error) {
	effectivePattern := s.effectiveInputFilenamePattern(input)
	windowMatch := defaultWindowMatch(effectivePattern, s.naming, input)
	patternHasFileType := s.inputPatternHasFileType(input)

	s.logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
		Str("input_key", input.FileType).
		Str("file_type", input.FileType).
		Str("category", input.Category).
		Str("object_kind", input.ObjectKind).
		Bool("optional", input.Optional).
		Str("effective_pattern", effectivePattern).
		Str("window_match", windowMatch).
		Msg("matcher: resolving input")

	if len(folders) == 0 {
		s.logger.Warn().Str("run_ref", runRef).Str("component", "matcher").
			Str("input_key", input.FileType).Msg("matcher: no configured folders")
		return nil, "no configured folders", nil
	}

	// Collect all valid candidates from all folders.
	var allCandidates []classicalCandidate
	for priority, folderRef := range folders {
		folder, archiveID, err := s.resolveFolderRef(folderRef)
		if err != nil {
			return nil, "", err
		}
		s.logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
			Str("input_key", input.FileType).
			Int("folder_priority", priority).
			Str("folder_ref", folderRef).
			Str("folder", folder).
			Str("archive_id", archiveID).
			Msg("matcher: scanning folder")
		rawCandidates, err := s.inputCandidatesInFolder(folder, input, effectivePattern, runRef)
		if err != nil {
			return nil, "", err
		}
		for _, raw := range rawCandidates {
			candidate := classicalCandidate{
				Path:             raw.Path,
				ObjectKind:       raw.ObjectKind,
				ArchiveID:        archiveID,
				FolderPriority:   priority,
				EffectivePattern: effectivePattern,
				WindowMatch:      windowMatch,
				UnreadableErr:    raw.UnreadableErr,
			}
			if effectivePattern != "" {
				// Components were parsed during discovery, after the name filter
				// and before any filesystem inspection of the entry.
				components := raw.Components
				if components == nil {
					var perr error
					components, perr = policy.ParseFilename(filepath.Base(raw.Path), effectivePattern, s.naming.Filenames.Components)
					if perr != nil {
						s.logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
							Str("input_key", input.FileType).
							Str("path", raw.Path).
							Str("parse_error", perr.Error()).
							Msg("matcher: candidate parse failure")
						continue
					}
				}
				if patternHasFileType {
					components["file_type"] = input.FileType
				}
				if !candidateMatchesWindow(components, windowMatch, input, task) {
					s.logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
						Str("input_key", input.FileType).
						Str("path", raw.Path).
						Str("window_policy", windowMatch).
						Msg("matcher: candidate rejected by window policy")
					continue
				}
				genTimeStr := components["generation_time"]
				genTime, gtErr := policy.ParseFilenameTime(genTimeStr)
				candidate.GenTimeStr = genTimeStr
				candidate.GenTime = genTime
				candidate.IsSentinel = gtErr != nil
				candidate.Discriminator = components["suffix"]
				candidate.ParsedComponents = components
				candidate.IntervalGroupKey = input.FileType + "|" + components["start_time"] + "|" + components["end_time"]
				s.logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
					Str("input_key", input.FileType).
					Str("path", raw.Path).
					Str("interval_group_key", candidate.IntervalGroupKey).
					Str("generation_time", genTimeStr).
					Bool("is_sentinel", candidate.IsSentinel).
					Str("discriminator", candidate.Discriminator).
					Int("folder_priority", priority).
					Msg("matcher: candidate accepted")
			} else {
				// No structured pattern: single group per declared input.
				candidate.IntervalGroupKey = input.FileType
			}
			allCandidates = append(allCandidates, candidate)
		}
	}

	if len(allCandidates) == 0 {
		s.logger.Warn().Str("run_ref", runRef).Str("component", "matcher").
			Str("input_key", input.FileType).Msg("matcher: no matching candidates")
		return nil, "no matching candidate", nil
	}

	// Apply declared filters to the candidate set. All rules are ANDed.
	for _, f := range input.Filters {
		before := len(allCandidates)
		allCandidates = applyInputFilter(allCandidates, f, resolvedWinnerComponents, s.definitions, s.logger, runRef, input.FileType)
		if len(allCandidates) != before {
			s.logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
				Str("input_key", input.FileType).
				Str("filter_rule", f.Rule).
				Int("before", before).
				Int("after", len(allCandidates)).
				Msg("matcher: filter applied")
		}
		if len(allCandidates) == 0 {
			s.logger.Warn().Str("run_ref", runRef).Str("component", "matcher").
				Str("input_key", input.FileType).
				Str("filter_rule", f.Rule).
				Msg("matcher: all candidates rejected by filter")
			return nil, fmt.Sprintf("no candidate survived filter rule %q", f.Rule), nil
		}
	}

	// Group by interval key preserving first-seen order.
	groupOrder := []string{}
	groups := map[string][]classicalCandidate{}
	for _, c := range allCandidates {
		if _, ok := groups[c.IntervalGroupKey]; !ok {
			groupOrder = append(groupOrder, c.IntervalGroupKey)
		}
		groups[c.IntervalGroupKey] = append(groups[c.IntervalGroupKey], c)
	}

	winners := make([]selectedInputCandidate, 0, len(groups))
	for _, groupKey := range groupOrder {
		groupCandidates := groups[groupKey]
		// Sort best-first: winner is groupCandidates[0].
		sort.Slice(groupCandidates, func(i, j int) bool {
			ci, cj := groupCandidates[i], groupCandidates[j]
			// Non-sentinel beats sentinel.
			if ci.IsSentinel != cj.IsSentinel {
				return !ci.IsSentinel
			}
			// Both real: newest generation time first.
			if !ci.IsSentinel && !cj.IsSentinel && !ci.GenTime.Equal(cj.GenTime) {
				return ci.GenTime.After(cj.GenTime)
			}
			// Both sentinels: greatest gen-time string first (lexicographic).
			if ci.IsSentinel && cj.IsSentinel && ci.GenTimeStr != cj.GenTimeStr {
				return ci.GenTimeStr > cj.GenTimeStr
			}
			// Greatest discriminator first.
			if ci.Discriminator != cj.Discriminator {
				return ci.Discriminator > cj.Discriminator
			}
			// Lowest folder-priority index first (highest user priority).
			if ci.FolderPriority != cj.FolderPriority {
				return ci.FolderPriority < cj.FolderPriority
			}
			// Stable fallback: smallest path first.
			return ci.Path < cj.Path
		})
		winner := groupCandidates[0]

		// Winner readability validation: selection depends only on parsed
		// filename metadata and folder priority (determinism contract), so a
		// momentarily unreadable non-selected candidate never influences the
		// outcome or fails the task. Only the selected winner must be
		// inspectable — it is the object that will be manifested and staged.
		if winner.UnreadableErr != nil {
			return nil, "", fmt.Errorf("input %s candidate %s: %w", input.FileType, winner.Path, winner.UnreadableErr)
		}

		winnerMeta := map[string]any{
			"generation_time": winner.GenTimeStr,
			"is_sentinel":     winner.IsSentinel,
			"discriminator":   winner.Discriminator,
			"folder_priority": winner.FolderPriority,
			"source_path":     winner.Path,
			"candidate_count": len(groupCandidates),
		}
		winnerMetaJSON, _ := canonjson.Marshal(winnerMeta)

		var filenameComponentsJSON string
		if winner.ParsedComponents != nil {
			b, err := canonjson.Marshal(winner.ParsedComponents)
			if err != nil {
				return nil, "", err
			}
			filenameComponentsJSON = string(b)
		}

		s.logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
			Str("input_key", input.FileType).
			Str("interval_group_key", groupKey).
			Str("winner_path", winner.Path).
			Str("generation_time", winner.GenTimeStr).
			Bool("is_sentinel", winner.IsSentinel).
			Str("discriminator", winner.Discriminator).
			Int("folder_priority", winner.FolderPriority).
			Int("candidates_in_group", len(groupCandidates)).
			Msg("matcher: selected winner")

		winners = append(winners, selectedInputCandidate{
			Path:               winner.Path,
			ObjectKind:         winner.ObjectKind,
			ArchiveID:          winner.ArchiveID,
			FolderPriority:     winner.FolderPriority,
			EffectivePattern:   winner.EffectivePattern,
			WindowMatch:        winner.WindowMatch,
			FilenameComponents: filenameComponentsJSON,
			IntervalGroupKey:   winner.IntervalGroupKey,
			Discriminator:      winner.Discriminator,
			WinnerMetadata:     string(winnerMetaJSON),
			Reason:             "classical-matcher: selected by generation_time, discriminator, folder_priority, path",
		})
	}
	return winners, "", nil
}

// applyInputFilter applies a single InputFilter to the candidate slice and
// returns a filtered copy. Candidates with no ParsedComponents are passed
// through unchanged (filters only operate on structured filenames).
func applyInputFilter(
	candidates []classicalCandidate,
	f stations.InputFilter,
	resolvedWinnerComponents map[string][]map[string]string,
	definitions map[string]any,
	logger zerolog.Logger,
	runRef, inputKey string,
) []classicalCandidate {
	switch f.Rule {
	case "filename_component":
		if f.EqualsTo != "" {
			return applyFilenameComponentEqualsFilter(candidates, f, definitions, logger, runRef, inputKey)
		}
		return applyFilenameComponentFilter(candidates, f, resolvedWinnerComponents, logger, runRef, inputKey)
	default:
		// Unknown rules are a no-op at runtime (validation catches them at load
		// time). Log a warning so operators can diagnose unexpected behaviour.
		logger.Warn().Str("run_ref", runRef).Str("component", "matcher").
			Str("input_key", inputKey).
			Str("filter_rule", f.Rule).
			Msg("matcher: unknown filter rule — skipped")
		return candidates
	}
}

// applyFilenameComponentFilter implements the "filename_component" filter rule.
// It retains only candidates whose parsed filename component (named by
// f.Component) equals the value from the first winner already resolved for
// f.SourceFileType. When the source has not been resolved yet or produced no
// winners, the filter is skipped and all candidates are returned unchanged.
func applyFilenameComponentFilter(
	candidates []classicalCandidate,
	f stations.InputFilter,
	resolvedWinnerComponents map[string][]map[string]string,
	logger zerolog.Logger,
	runRef, inputKey string,
) []classicalCandidate {
	componentKey := strings.ToLower(f.Component)
	sourceWinners := resolvedWinnerComponents[f.SourceFileType]
	if len(sourceWinners) == 0 {
		logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
			Str("input_key", inputKey).
			Str("filter_rule", "filename_component").
			Str("source_file_type", f.SourceFileType).
			Msg("matcher: source file type not yet resolved — filter skipped")
		return candidates
	}
	wantValue, ok := sourceWinners[0][componentKey]
	if !ok {
		logger.Warn().Str("run_ref", runRef).Str("component", "matcher").
			Str("input_key", inputKey).
			Str("filter_rule", "filename_component").
			Str("component", componentKey).
			Str("source_file_type", f.SourceFileType).
			Msg("matcher: component not found in source winner components — filter skipped")
		return candidates
	}
	out := candidates[:0:0]
	for _, c := range candidates {
		if c.ParsedComponents == nil {
			// Unstructured candidates (no parsed components) are passed through.
			out = append(out, c)
			continue
		}
		if c.ParsedComponents[componentKey] == wantValue {
			out = append(out, c)
		} else {
			logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
				Str("input_key", inputKey).
				Str("filter_rule", "filename_component").
				Str("component", componentKey).
				Str("want", wantValue).
				Str("got", c.ParsedComponents[componentKey]).
				Str("path", c.Path).
				Msg("matcher: candidate rejected by filename_component filter")
		}
	}
	return out
}

// applyFilenameComponentEqualsFilter implements the equals_to variant of the
// "filename_component" rule. It retains only candidates whose parsed filename
// component (named by f.Component) equals the constant string f.EqualsTo,
// which may contain station context references (<key> / <key.subkey>) resolved
// against the instance definitions at filter time.
//
// Comparison is case-insensitive on the component key but case-sensitive on the
// resolved value, consistent with the source_file_type variant.
func applyFilenameComponentEqualsFilter(
	candidates []classicalCandidate,
	f stations.InputFilter,
	definitions map[string]any,
	logger zerolog.Logger,
	runRef, inputKey string,
) []classicalCandidate {
	componentKey := strings.ToLower(f.Component)

	// Resolve any context references in equals_to against instance definitions.
	rawResolved, err := stations.ResolveString(f.EqualsTo, definitions)
	if err != nil {
		logger.Warn().Str("run_ref", runRef).Str("component", "matcher").
			Str("input_key", inputKey).
			Str("filter_rule", "filename_component").
			Str("component", componentKey).
			Str("equals_to", f.EqualsTo).
			Err(err).
			Msg("matcher: equals_to context resolution failed — filter skipped")
		return candidates
	}
	wantValue, ok := rawResolved.(string)
	if !ok {
		logger.Warn().Str("run_ref", runRef).Str("component", "matcher").
			Str("input_key", inputKey).
			Str("filter_rule", "filename_component").
			Str("component", componentKey).
			Str("equals_to", f.EqualsTo).
			Msg("matcher: equals_to resolved to non-string value — filter skipped")
		return candidates
	}

	out := candidates[:0:0]
	for _, c := range candidates {
		if c.ParsedComponents == nil {
			out = append(out, c)
			continue
		}
		if c.ParsedComponents[componentKey] == wantValue {
			out = append(out, c)
		} else {
			logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
				Str("input_key", inputKey).
				Str("filter_rule", "filename_component").
				Str("component", componentKey).
				Str("want", wantValue).
				Str("got", c.ParsedComponents[componentKey]).
				Str("path", c.Path).
				Msg("matcher: candidate rejected by filename_component equals_to filter")
		}
	}
	return out
}

func (s *Service) effectiveInputFilenamePattern(input stations.InputDefinition) string {
	return policy.EffectiveFilenamePattern(s.naming.Filenames.FilenamePattern, input.FilenamePattern, input.FileType)
}

func (s *Service) inputPatternHasFileType(input stations.InputDefinition) bool {
	pattern := strings.TrimSpace(s.naming.Filenames.FilenamePattern)
	if strings.TrimSpace(input.FilenamePattern) != "" {
		pattern = strings.TrimSpace(input.FilenamePattern)
	}
	return strings.Contains(pattern, "<FILE_TYPE>")
}

type inputCandidate struct {
	Path       string
	ObjectKind string
	// Components holds the structured filename components parsed from the entry
	// name during discovery (structured-pattern branch). Carrying them back
	// avoids re-parsing the same name in classicalSelectCandidates.
	Components map[string]string
	// UnreadableErr is non-nil when the entry's name satisfies the input's
	// name contract but its filesystem object could not be inspected (dangling
	// symlink, permission error). Such candidates are excluded from selection:
	// they lose to any readable candidate and can never be manifested or
	// staged; they only fail preparation when they are the winner of their
	// logical interval group.
	UnreadableErr error
}

// inputCandidatesInFolder scans one folder for candidates of the declared input.
//
// Entries are filtered by the input's name contract (the effective filename
// pattern, or the glob/declared pattern in the unstructured branch) BEFORE any
// filesystem inspection: an entry whose name cannot belong to this input is
// never stat'ed, so an unrelated broken symlink in a shared folder cannot fail
// the task. A name-matching entry that cannot be inspected is returned with
// UnreadableErr set so winner selection can exclude it (see classicalSelectCandidates).
func (s *Service) inputCandidatesInFolder(folder string, input stations.InputDefinition, effectivePattern, runRef string) ([]inputCandidate, error) {
	if effectivePattern == "" {
		pattern := input.Pattern
		if pattern == "" {
			pattern = "*" + input.FileType + "*"
		}
		matches, err := filepath.Glob(filepath.Join(folder, pattern))
		if err != nil {
			return nil, err
		}
		candidates := make([]inputCandidate, 0, len(matches))
		for _, match := range matches {
			if strings.HasSuffix(match, ".sha256") {
				continue
			}
			// The glob is the name contract here: filter by the declared file
			// type before inspecting the entry.
			if !filenameMatchesInput(filepath.Base(match), input) {
				continue
			}
			info, err := os.Stat(match)
			if err != nil {
				s.logUnreadableCandidate(runRef, input.FileType, match, err)
				candidates = append(candidates, inputCandidate{Path: match, UnreadableErr: err})
				continue
			}
			kind := objectKindFromInfo(info)
			if input.ObjectKind != "" && input.ObjectKind != kind {
				continue
			}
			candidates = append(candidates, inputCandidate{Path: match, ObjectKind: kind})
		}
		return candidates, nil
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	candidates := make([]inputCandidate, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".sha256") {
			continue
		}
		// Parse the name against the effective pattern first: entries failing
		// the name contract are skipped without touching the filesystem.
		components, err := policy.ParseFilename(name, effectivePattern, s.naming.Filenames.Components)
		if err != nil {
			s.logger.Trace().Str("run_ref", runRef).Str("component", "matcher").
				Str("input_key", input.FileType).
				Str("path", filepath.Join(folder, name)).
				Str("parse_error", err.Error()).
				Msg("matcher: candidate parse failure")
			continue
		}
		path := filepath.Join(folder, name)
		// Use os.Stat (which follows symlinks) so that a symlink to a directory
		// is classified as a directory, matching the behaviour of the
		// unstructured-pattern branch above. An entry that cannot be inspected
		// is kept as an unreadable candidate: it loses to any readable one and
		// only fails preparation if it ends up being the winner.
		info, err := os.Stat(path)
		if err != nil {
			s.logUnreadableCandidate(runRef, input.FileType, path, err)
			candidates = append(candidates, inputCandidate{Path: path, Components: components, UnreadableErr: err})
			continue
		}
		kind := objectKindFromInfo(info)
		if input.ObjectKind != "" && input.ObjectKind != kind {
			continue
		}
		candidates = append(candidates, inputCandidate{Path: path, ObjectKind: kind, Components: components})
	}
	return candidates, nil
}

// logUnreadableCandidate records a name-matching entry whose filesystem object
// could not be inspected. The entry is excluded from selection; if it ends up
// being the only candidate, preparation fails with this path in the error.
func (s *Service) logUnreadableCandidate(runRef, fileType, path string, err error) {
	s.logger.Warn().Str("run_ref", runRef).Str("component", "matcher").
		Str("input_key", fileType).
		Str("path", path).
		Err(err).
		Msg("matcher: candidate unreadable — excluded from selection")
}

func (s *Service) workingRootPath(rev *store.StationRevisionRecord, task *store.TaskRecord, runID string, retryIndex int, created time.Time) string {
	// taskValues uses the task's own CreatedAt so that all retries of the same
	// task share the same task-level segment. runValues uses the run's
	// creation time for the run-level segment.
	taskValues := map[string]string{
		"station_id":   rev.StationID,
		"task_id":      task.TaskID,
		"start":        policy.CompactTaskWindow(task.WindowStart),
		"end":          policy.CompactTaskWindow(task.WindowEnd),
		"created":      policy.CompactRuntimeEvent(task.CreatedAt),
		"short_run_id": policy.ShortRunID(runID),
	}
	runValues := map[string]string{
		"station_id":   rev.StationID,
		"task_id":      task.TaskID,
		"retry_index":  fmt.Sprintf("%d", retryIndex),
		"start":        policy.CompactTaskWindow(task.WindowStart),
		"end":          policy.CompactTaskWindow(task.WindowEnd),
		"created":      policy.CompactRuntimeEvent(created),
		"short_run_id": policy.ShortRunID(runID),
	}
	station := policy.ExpandWorkingRootSegment(s.naming.WorkingRoot.StationSegment, taskValues, s.naming)
	taskSegment := policy.ExpandWorkingRootSegment(s.naming.WorkingRoot.TaskSegment, taskValues, s.naming)
	runSegment := policy.ExpandWorkingRootSegment(s.naming.WorkingRoot.RunSegment, runValues, s.naming)

	// Expand path template with the normalized segment values.
	tmpl := s.naming.WorkingRoot.PathTemplate
	relative := policy.ExpandWorkingRootTemplate(tmpl, station, taskSegment, runSegment)
	relative = filepath.Clean(relative)

	// Containment safety: if the cleaned relative path escapes the base
	// (e.g. due to a misconfigured template), fall back to a safe nested layout.
	if relative == ".." || strings.HasPrefix(relative, "../") || filepath.IsAbs(relative) {
		relative = filepath.Join(station, taskSegment, runSegment)
	}

	full := filepath.Join(s.workingRootBase, relative)
	if _, err := os.Stat(full); errors.Is(err, os.ErrNotExist) {
		return full
	}
	// Collision disambiguation: append suffix to the final expanded path
	// component only, preserving all readable tokens in their original order.
	suffix := policy.ExpandWorkingRootSegment(s.naming.WorkingRoot.CollisionSuffix, runValues, s.naming)
	dir := filepath.Dir(full)
	base := filepath.Base(full)
	return filepath.Join(dir, base+suffix)
}

func (s *Service) resolveFolderRef(ref string) (string, string, error) {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "rolling:") {
		archiveID := strings.TrimPrefix(ref, "rolling:")
		path := s.rollingArchives[archiveID]
		if path == "" {
			return "", "", fmt.Errorf("unknown rolling archive %q", archiveID)
		}
		return path, archiveID, nil
	}
	if abs, err := filepath.Abs(ref); err == nil {
		return abs, "", nil
	}
	return ref, "", nil
}

func safeInputLinkName(_ int, _ string, base string) string {
	return base
}

func filenameMatchesInput(name string, input stations.InputDefinition) bool {
	if input.Pattern != "" {
		return true
	}
	return strings.Contains(name, input.FileType)
}

func defaultWindowMatch(effectivePattern string, naming policy.Naming, input stations.InputDefinition) string {
	if match := canonicalWindowMatch(input.WindowMatch); match != "" {
		return match
	}
	if effectivePattern != "" && strings.Contains(effectivePattern, "<START_TIME>") && strings.Contains(effectivePattern, "<END_TIME>") {
		return "overlaps"
	}
	_ = naming
	return ""
}

func canonicalWindowMatch(match string) string {
	switch strings.ToLower(strings.TrimSpace(match)) {
	case "", "none":
		return ""
	case "overlaps", "cross":
		return "overlaps"
	case "within_window", "fully_within":
		return "within_window"
	case "covers_window", "surrender":
		return "covers_window"
	default:
		return strings.ToLower(strings.TrimSpace(match))
	}
}

func candidateMatchesWindow(components map[string]string, match string, input stations.InputDefinition, task *store.TaskRecord) bool {
	match = canonicalWindowMatch(match)
	if match == "" {
		return true
	}
	if task == nil {
		return false
	}
	candidateStart, err := policy.ParseFilenameTime(components["start_time"])
	if err != nil {
		return false
	}
	candidateEnd, err := policy.ParseFilenameTime(components["end_time"])
	if err != nil || candidateEnd.Before(candidateStart) {
		return false
	}
	windowStart, windowEnd := effectiveInputWindow(task.WindowStart, task.WindowEnd, input.Margins)
	switch match {
	case "overlaps":
		// Half-open interval semantics: [candidateStart, candidateEnd) overlaps [windowStart, windowEnd)
		// iff candidateEnd > windowStart AND candidateStart < windowEnd.
		// A candidate ending exactly at the window start (or starting exactly at the window end)
		// is not considered overlapping.
		return candidateEnd.After(windowStart) && candidateStart.Before(windowEnd)
	case "within_window":
		return !candidateStart.Before(windowStart) && !candidateEnd.After(windowEnd)
	case "covers_window":
		return !candidateStart.After(windowStart) && !candidateEnd.Before(windowEnd)
	default:
		return false
	}
}

func effectiveInputWindow(start, end time.Time, margins []int) (time.Time, time.Time) {
	before, after := 0, 0
	if len(margins) == 1 {
		before, after = margins[0], margins[0]
	} else if len(margins) >= 2 {
		before, after = margins[0], margins[1]
	}
	return start.UTC().Add(-time.Duration(before) * time.Second), end.UTC().Add(time.Duration(after) * time.Second)
}

func availableChecksum(path string, integrity policy.Integrity) (string, string, string) {
	if integrity.ChecksumPolicy == policy.ChecksumNone {
		return "", "", ""
	}
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return "", "", ""
	}
	for _, sidecar := range []string{path + ".sha256", strings.TrimSuffix(path, filepath.Ext(path)) + ".sha256"} {
		body, err := os.ReadFile(sidecar)
		if err != nil {
			continue
		}
		fields := strings.Fields(string(body))
		if len(fields) > 0 && len(fields[0]) == 64 {
			return fields[0], "sha256", "sidecar"
		}
	}
	return "", "", ""
}

func objectKindFromInfo(info os.FileInfo) string {
	if info != nil && info.IsDir() {
		return store.ObjectKindDirectory
	}
	return store.ObjectKindRegularFile
}

func versionMetadata(path string) string {
	base := filepath.Base(path)
	parts := strings.Split(base, "_")
	for _, part := range parts {
		if strings.HasPrefix(strings.ToLower(part), "v") && len(part) > 1 {
			return part
		}
	}
	return ""
}

// buildRunContext assembles the station context namespace for a given run.
// It merges instance definitions (lowest priority) with reserved runtime keys
// (highest priority). The resulting map is used by the context resolver to
// expand <name> and <name.path> references in execution args and joborder include.
func (s *Service) buildRunContext(run *store.RunRecord, task *store.TaskRecord, rev *store.StationRevisionRecord, jobOrderPath string) map[string]any {
	ctx := make(map[string]any, len(s.definitions)+12)
	for k, v := range s.definitions {
		ctx[k] = v
	}
	// Reserved runtime keys always override definitions.
	runRef := fmt.Sprintf("%s/r%d", run.TaskID, run.RetryIndex)
	ctx["station_id"] = rev.StationID
	ctx["station_name"] = rev.StationName
	ctx["task_id"] = run.TaskID
	ctx["retry_index"] = run.RetryIndex
	ctx["run_ref"] = runRef
	ctx["start"] = task.WindowStart.UTC().Format("20060102T150405")
	ctx["end"] = task.WindowEnd.UTC().Format("20060102T150405")
	ctx["working_root"] = run.WorkingRoot
	if s.instanceRoot != "" {
		ctx["instance_root"] = s.instanceRoot
	}
	if jobOrderPath != "" {
		ctx["joborder"] = map[string]any{
			"path": jobOrderPath,
		}
	}
	return ctx
}

func cloneStringMap(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func absPathMap(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		if abs, err := filepath.Abs(v); err == nil {
			out[k] = abs
		} else {
			out[k] = v
		}
	}
	return out
}

func cloneStringSliceMap(in map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// resolveTriggerExecution resolves trigger args/env from the frozen station
// revision snapshot for a trigger-created task. Non-triggered tasks return
// empty parameters and no error.
func (s *Service) resolveTriggerExecution(rev *store.StationRevisionRecord, task *store.TaskRecord, runCtx map[string]any) ([]string, map[string]string, error) {
	if task == nil || task.TriggerID == "" {
		return nil, nil, nil
	}
	if rev == nil || rev.DeclaredTriggers == "" {
		return nil, nil, fmt.Errorf("task trigger %q not found in station revision", task.TriggerID)
	}
	var trigs []triggers.Trigger
	if err := json.Unmarshal([]byte(rev.DeclaredTriggers), &trigs); err != nil {
		return nil, nil, fmt.Errorf("parse declared triggers: %w", err)
	}
	var found *triggers.Trigger
	for i := range trigs {
		if trigs[i].ID == task.TriggerID {
			found = &trigs[i]
			break
		}
	}
	if found == nil {
		return nil, nil, fmt.Errorf("trigger %q not found in station revision", task.TriggerID)
	}
	args, err := stations.ResolveArgs(found.Args, runCtx)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve trigger args: %w", err)
	}
	env := make(map[string]string, len(found.Env))
	keys := make([]string, 0, len(found.Env))
	for k := range found.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, rerr := stations.ResolveString(found.Env[k], runCtx)
		if rerr != nil {
			return nil, nil, fmt.Errorf("resolve trigger env %q: %w", k, rerr)
		}
		sv, ok := envScalarString(v)
		if !ok {
			return nil, nil, fmt.Errorf("resolve trigger env %q: non-scalar value %T", k, v)
		}
		env[k] = sv
	}
	return args, env, nil
}

func envScalarString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return fmt.Sprintf("%t", x), true
	case int:
		return fmt.Sprintf("%d", x), true
	case int64:
		return fmt.Sprintf("%d", x), true
	case float64:
		return fmt.Sprintf("%v", x), true
	default:
		return "", false
	}
}

func taskScheduledSlot(task *store.TaskRecord) time.Time {
	if task != nil && task.ScheduledSlot.Valid {
		return task.ScheduledSlot.Time.UTC()
	}
	return time.Time{}
}

// computeFingerprint hashes the canonical JSON of {station_revision_id,
// manifest summary, task window, force, resolved_execution_args, declared_joborder}.
// Spec §3.15 requires the fingerprint to be a deterministic function of the
// inputs that govern processing equivalence. The task window is included
// because the same input file processed for different time windows represents
// distinct computations (e.g. fan-out workers each covering a sub-window of
// a shared parent product). Resolved execution args and joborder configuration
// are included because they capture resolved context values (e.g., instance
// definitions) that affect processing.
func computeFingerprint(rev *store.StationRevisionRecord, m *store.ManifestRecord, force bool, windowStart, windowEnd time.Time, triggerID string, scheduledSlot sql.NullTime, triggerArgs []string, triggerEnv map[string]string) string {
	entries := make([]any, 0, len(m.Entries))
	for _, e := range m.Entries {
		entries = append(entries, map[string]any{
			"file_type":        e.FileType,
			"category":         e.Category,
			"path":             e.Path,
			"version_metadata": e.VersionMetadata,
		})
	}
	payload := map[string]any{
		"station_revision_id":           rev.RevisionID,
		"station_revision_content_hash": rev.ContentHash,
		"manifest":                      entries,
		"window_start":                  windowStart.UTC().Format(time.RFC3339Nano),
		"window_end":                    windowEnd.UTC().Format(time.RFC3339Nano),
		"force":                         force,
		"declared_execution":            rev.DeclaredExecution,
		"declared_joborder":             rev.DeclaredJobOrder,
	}
	if triggerID != "" {
		args := triggerArgs
		if args == nil {
			args = []string{}
		}
		env := triggerEnv
		if env == nil {
			env = map[string]string{}
		}
		slot := ""
		if scheduledSlot.Valid {
			slot = scheduledSlot.Time.UTC().Format(time.RFC3339)
		}
		payload["trigger"] = map[string]any{
			"trigger_id":     triggerID,
			"scheduled_slot": slot,
			"args":           args,
			"env":            env,
		}
	}
	raw, err := canonjson.Marshal(payload)
	if err != nil {
		// canonjson on simple maps cannot fail; fall back to a sentinel hash.
		raw = []byte(fmt.Sprintf(`{"err":%q}`, err.Error()))
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sha12(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

func nullTime(t time.Time) sql.NullTime {
	if t.IsZero() {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: t.UTC(), Valid: true}
}
