package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Cleanup intent states.
const (
	CleanupIntentPending   = "pending"
	CleanupIntentClaimed   = "claimed"
	CleanupIntentCompleted = "completed"
)

// Cleanup intent kinds.
const (
	CleanupKindWorkingRoot  = "working_root"
	CleanupKindOrphanRoot   = "orphan_root"
	CleanupKindArchiveEntry = "archive_entry"
)

// Cleanup attempt states.
const (
	CleanupAttemptClaimed   = "claimed"
	CleanupAttemptSucceeded = "succeeded"
	CleanupAttemptFailed    = "failed"
)

// CleanupIntentRecord is one durable filesystem cleanup request.
type CleanupIntentRecord struct {
	IntentID       string
	DedupeKey      string
	Kind           string
	StationID      string
	ArchiveID      string
	TaskID         string
	RunID          string
	TargetPath     string
	State          string
	Attempts       int
	ClaimToken     string
	ClaimExpiresAt sql.NullTime
	LastError      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	CompletedAt    sql.NullTime
}

// CleanupAttemptRecord is one claim/execution attempt for an intent.
type CleanupAttemptRecord struct {
	AttemptID     string
	IntentID      string
	AttemptNo     int
	ClaimToken    string
	State         string
	FailureStage  string
	FailureReason string
	Outcome       string
	RecordedAt    time.Time
	CompletedAt   sql.NullTime
}

// CleanupCompletion is the worker result persisted for an attempt.
type CleanupCompletion struct {
	IntentID      string
	AttemptID     string
	ClaimToken    string
	Success       bool
	FailureStage  string
	FailureReason string
	Outcome       string
}

// CleanupIntentRepo persists cleanup intents and attempts.
type CleanupIntentRepo struct {
	q       querier
	dialect dialect
}

// CleanupIntents returns the cleanup intent repository bound to the pool.
func (s *Store) CleanupIntents() *CleanupIntentRepo {
	return &CleanupIntentRepo{q: s.db, dialect: s.dialect}
}

// CleanupIntents returns the cleanup intent repository bound to the transaction.
func (t *Tx) CleanupIntents() *CleanupIntentRepo {
	return &CleanupIntentRepo{q: t.tx, dialect: t.dialect}
}

// Insert persists a new pending intent. If an active intent with the same
// dedupe key already exists, that intent is returned with inserted=false.
func (r *CleanupIntentRepo) Insert(ctx context.Context, rec *CleanupIntentRecord) (*CleanupIntentRecord, bool, error) {
	if rec == nil {
		return nil, false, errors.New("store: nil cleanup intent")
	}
	if rec.IntentID == "" {
		rec.IntentID = "ci-" + uuid.NewString()
	}
	if rec.DedupeKey == "" {
		return nil, false, errors.New("store: cleanup intent dedupe_key required")
	}
	if rec.TargetPath == "" {
		return nil, false, errors.New("store: cleanup intent target_path required")
	}
	now := nowUTC()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	if rec.State == "" {
		rec.State = CleanupIntentPending
	}
	_, err := r.q.ExecContext(ctx, `
		INSERT INTO cleanup_intents
			(intent_id, dedupe_key, kind, station_id, archive_id, task_id, run_id, target_path,
			 state, attempts, claim_token, claim_expires_at, last_error, created_at, updated_at, completed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.IntentID, rec.DedupeKey, rec.Kind, nullStr(rec.StationID), nullStr(rec.ArchiveID),
		nullStr(rec.TaskID), nullStr(rec.RunID), rec.TargetPath, rec.State, rec.Attempts,
		nullStr(rec.ClaimToken), nullTime(rec.ClaimExpiresAt), nullStr(rec.LastError),
		rec.CreatedAt.UTC(), rec.UpdatedAt.UTC(), nullTime(rec.CompletedAt))
	if err == nil {
		return rec, true, nil
	}
	if r.dialect.IsUniqueViolation(err) {
		existing, ferr := r.FindActiveByDedupe(ctx, rec.DedupeKey)
		if ferr != nil {
			return nil, false, ferr
		}
		if existing != nil {
			return existing, false, nil
		}
	}
	return nil, false, err
}

// FindActiveByDedupe returns the pending/claimed intent for dedupeKey, or nil.
func (r *CleanupIntentRepo) FindActiveByDedupe(ctx context.Context, dedupeKey string) (*CleanupIntentRecord, error) {
	row := r.q.QueryRowContext(ctx, cleanupIntentSelect+`
		WHERE dedupe_key = ? AND state IN ('pending', 'claimed')
		ORDER BY created_at LIMIT 1`, dedupeKey)
	rec, err := scanCleanupIntent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return rec, err
}

// Get returns a cleanup intent by ID, or ErrNotFound.
func (r *CleanupIntentRepo) Get(ctx context.Context, intentID string) (*CleanupIntentRecord, error) {
	row := r.q.QueryRowContext(ctx, cleanupIntentSelect+` WHERE intent_id = ?`, intentID)
	rec, err := scanCleanupIntent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return rec, err
}

// List returns all cleanup intents ordered by creation time.
func (r *CleanupIntentRepo) List(ctx context.Context) ([]CleanupIntentRecord, error) {
	rows, err := r.q.QueryContext(ctx, cleanupIntentSelect+` ORDER BY created_at, intent_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CleanupIntentRecord
	for rows.Next() {
		rec, err := scanCleanupIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *rec)
	}
	return out, rows.Err()
}

// GetAttempt returns a cleanup attempt by ID, or ErrNotFound.
func (r *CleanupIntentRepo) GetAttempt(ctx context.Context, attemptID string) (*CleanupAttemptRecord, error) {
	row := r.q.QueryRowContext(ctx, cleanupAttemptSelect+` WHERE attempt_id = ?`, attemptID)
	rec, err := scanCleanupAttempt(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return rec, err
}

const cleanupIntentSelect = `
	SELECT intent_id, dedupe_key, kind, COALESCE(station_id, ''), COALESCE(archive_id, ''),
	       COALESCE(task_id, ''), COALESCE(run_id, ''), target_path, state, attempts,
	       COALESCE(claim_token, ''), claim_expires_at, COALESCE(last_error, ''),
	       created_at, updated_at, completed_at
	FROM cleanup_intents`

const cleanupAttemptSelect = `
	SELECT attempt_id, intent_id, attempt_no, claim_token, state,
	       COALESCE(failure_stage, ''), COALESCE(failure_reason, ''), COALESCE(outcome, ''),
	       recorded_at, completed_at
	FROM cleanup_attempts`

type cleanupRowScanner interface {
	Scan(dest ...any) error
}

func scanCleanupIntent(s cleanupRowScanner) (*CleanupIntentRecord, error) {
	var rec CleanupIntentRecord
	if err := s.Scan(&rec.IntentID, &rec.DedupeKey, &rec.Kind, &rec.StationID, &rec.ArchiveID,
		&rec.TaskID, &rec.RunID, &rec.TargetPath, &rec.State, &rec.Attempts,
		&rec.ClaimToken, &rec.ClaimExpiresAt, &rec.LastError,
		&rec.CreatedAt, &rec.UpdatedAt, &rec.CompletedAt); err != nil {
		return nil, err
	}
	rec.CreatedAt = rec.CreatedAt.UTC()
	rec.UpdatedAt = rec.UpdatedAt.UTC()
	if rec.ClaimExpiresAt.Valid {
		rec.ClaimExpiresAt.Time = rec.ClaimExpiresAt.Time.UTC()
	}
	if rec.CompletedAt.Valid {
		rec.CompletedAt.Time = rec.CompletedAt.Time.UTC()
	}
	return &rec, nil
}

func scanCleanupAttempt(s cleanupRowScanner) (*CleanupAttemptRecord, error) {
	var rec CleanupAttemptRecord
	if err := s.Scan(&rec.AttemptID, &rec.IntentID, &rec.AttemptNo, &rec.ClaimToken, &rec.State,
		&rec.FailureStage, &rec.FailureReason, &rec.Outcome, &rec.RecordedAt, &rec.CompletedAt); err != nil {
		return nil, err
	}
	rec.RecordedAt = rec.RecordedAt.UTC()
	if rec.CompletedAt.Valid {
		rec.CompletedAt.Time = rec.CompletedAt.Time.UTC()
	}
	return &rec, nil
}

// ClaimNextCleanupIntent atomically claims the oldest pending intent (or an
// expired claim) and records a new attempt with the supplied claim token.
// It returns (nil, nil, nil) when there is no work.
func (s *Store) ClaimNextCleanupIntent(ctx context.Context, now time.Time, ttl time.Duration, claimToken string) (*CleanupIntentRecord, *CleanupAttemptRecord, error) {
	if claimToken == "" {
		return nil, nil, errors.New("store: cleanup claim token required")
	}
	now = now.UTC()
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	var intent *CleanupIntentRecord
	var attempt *CleanupAttemptRecord
	err := s.InTx(ctx, func(tx *Tx) error {
		if err := recoverCleanupClaimsTx(ctx, tx, now); err != nil {
			return err
		}
		row := tx.tx.QueryRowContext(ctx, cleanupIntentSelect+`
			WHERE state = 'pending'
			ORDER BY attempts ASC, created_at, intent_id LIMIT 1`)
		rec, err := scanCleanupIntent(row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		attemptNo := rec.Attempts + 1
		expires := now.Add(ttl)
		if _, err := tx.tx.ExecContext(ctx, `
			UPDATE cleanup_intents
			SET state = 'claimed', attempts = ?, claim_token = ?, claim_expires_at = ?, updated_at = ?
			WHERE intent_id = ?`,
			attemptNo, claimToken, expires, now, rec.IntentID); err != nil {
			return err
		}
		att := &CleanupAttemptRecord{
			AttemptID:  fmt.Sprintf("%s-a%d", rec.IntentID, attemptNo),
			IntentID:   rec.IntentID,
			AttemptNo:  attemptNo,
			ClaimToken: claimToken,
			State:      CleanupAttemptClaimed,
			RecordedAt: now,
		}
		if _, err := tx.tx.ExecContext(ctx, `
			INSERT INTO cleanup_attempts
				(attempt_id, intent_id, attempt_no, claim_token, state, recorded_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			att.AttemptID, att.IntentID, att.AttemptNo, att.ClaimToken, att.State, att.RecordedAt); err != nil {
			return err
		}
		rec.State = CleanupIntentClaimed
		rec.Attempts = attemptNo
		rec.ClaimToken = claimToken
		rec.ClaimExpiresAt = sql.NullTime{Time: expires, Valid: true}
		rec.UpdatedAt = now
		intent = rec
		attempt = att
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return intent, attempt, nil
}

// RecoverCleanupClaims recovers claims whose lease expired at or before now.
// Interrupted attempts are marked failed and their intents become pending.
func (s *Store) RecoverCleanupClaims(ctx context.Context, now time.Time) error {
	return s.InTx(ctx, func(tx *Tx) error {
		return recoverCleanupClaimsTx(ctx, tx, now.UTC())
	})
}

func recoverCleanupClaimsTx(ctx context.Context, tx *Tx, now time.Time) error {
	rows, err := tx.tx.QueryContext(ctx, `
		SELECT intent_id, claim_token FROM cleanup_intents
		WHERE state = 'claimed' AND (claim_expires_at IS NULL OR claim_expires_at <= ?)`, now)
	if err != nil {
		return err
	}
	type stale struct{ id, token string }
	var claims []stale
	for rows.Next() {
		var c stale
		if err := rows.Scan(&c.id, &c.token); err != nil {
			rows.Close()
			return err
		}
		claims = append(claims, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, c := range claims {
		if _, err := tx.tx.ExecContext(ctx, `
			UPDATE cleanup_attempts
			SET state = 'failed', failure_stage = 'recovery',
			    failure_reason = 'worker stopped before reporting outcome', completed_at = ?
			WHERE intent_id = ? AND state = 'claimed'`, now, c.id); err != nil {
			return err
		}
		if _, err := tx.tx.ExecContext(ctx, `
			UPDATE cleanup_intents
			SET state = 'pending', claim_token = NULL, claim_expires_at = NULL,
			    last_error = 'recovered stale claim', updated_at = ?
			WHERE intent_id = ?`, now, c.id); err != nil {
			return err
		}
	}
	return nil
}

// CompleteCleanupIntent persists a worker result. It is idempotent for an
// already-terminal attempt. Failed results return the intent to pending for
// retry and preserve the failure on the attempt record.
func (s *Store) CompleteCleanupIntent(ctx context.Context, comp CleanupCompletion) error {
	if comp.AttemptID == "" || comp.IntentID == "" {
		return errors.New("store: cleanup completion requires intent_id and attempt_id")
	}
	now := nowUTC()
	return s.InTx(ctx, func(tx *Tx) error {
		row := tx.tx.QueryRowContext(ctx, cleanupAttemptSelect+` WHERE attempt_id = ?`, comp.AttemptID)
		att, err := scanCleanupAttempt(row)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: cleanup attempt %s", ErrNotFound, comp.AttemptID)
		}
		if err != nil {
			return err
		}
		if att.IntentID != comp.IntentID {
			return fmt.Errorf("%w: attempt %s belongs to intent %s", ErrConflict, comp.AttemptID, att.IntentID)
		}
		if att.State != CleanupAttemptClaimed {
			return nil
		}
		if comp.ClaimToken != "" && att.ClaimToken != comp.ClaimToken {
			return fmt.Errorf("%w: cleanup claim token mismatch for attempt %s", ErrConflict, comp.AttemptID)
		}
		attState := CleanupAttemptFailed
		if comp.Success {
			attState = CleanupAttemptSucceeded
		}
		if _, err := tx.tx.ExecContext(ctx, `
			UPDATE cleanup_attempts
			SET state = ?, failure_stage = ?, failure_reason = ?, outcome = ?, completed_at = ?
			WHERE attempt_id = ?`,
			attState, nullStr(comp.FailureStage), nullStr(comp.FailureReason), nullStr(comp.Outcome), now, comp.AttemptID); err != nil {
			return err
		}
		if comp.Success {
			_, err = tx.tx.ExecContext(ctx, `
				UPDATE cleanup_intents
				SET state = 'completed', claim_token = NULL, claim_expires_at = NULL,
				    last_error = NULL, updated_at = ?, completed_at = ?
				WHERE intent_id = ?`, now, now, comp.IntentID)
			return err
		}
		errMsg := comp.FailureReason
		if errMsg == "" {
			errMsg = comp.FailureStage
		}
		if errMsg == "" {
			errMsg = "cleanup failed"
		}
		_, err = tx.tx.ExecContext(ctx, `
			UPDATE cleanup_intents
			SET state = 'pending', claim_token = NULL, claim_expires_at = NULL,
			    last_error = ?, updated_at = ?
			WHERE intent_id = ?`, errMsg, now, comp.IntentID)
		return err
	})
}

// ---- retention task selection and purge ----------------------------------

// RunRetentionInfo identifies a run and its working root.
type RunRetentionInfo struct {
	RunID       string
	WorkingRoot string
	State       string
}

// TaskRetentionInfo describes a task with its runs for retention decisions.
type TaskRetentionInfo struct {
	TaskID    string
	StationID string
	State     string
	CreatedAt time.Time
	Runs      []RunRetentionInfo
}

// RetentionTaskSelection is the result of station working-root retention
// candidate selection.
type RetentionTaskSelection struct {
	Terminal    []TaskRetentionInfo
	Skipped     []TaskRetentionInfo
	KeptByFloor []TaskRetentionInfo
}

// RetentionTaskCandidates returns terminal tasks older than cutoff for station,
// plus skipped older tasks that are active or have non-terminal runs.
func (s *Store) RetentionTaskCandidates(ctx context.Context, stationID string, cutoff time.Time) (terminal []TaskRetentionInfo, skipped []TaskRetentionInfo, err error) {
	sel, err := s.RetentionTaskSelection(ctx, stationID, cutoff, 0)
	if err != nil {
		return nil, nil, err
	}
	return sel.Terminal, sel.Skipped, nil
}

// RetentionTaskSelection returns expired terminal tasks, expired active tasks
// skipped for activity, and expired eligible terminal tasks retained by the
// station's newest-N keep_last floor. Active/non-terminal tasks do not consume
// floor slots.
func (s *Store) RetentionTaskSelection(ctx context.Context, stationID string, cutoff time.Time, keepLast int) (*RetentionTaskSelection, error) {
	sel := &RetentionTaskSelection{}
	protected := make(map[string]bool)
	if keepLast > 0 {
		rows, err := s.db.QueryContext(ctx, `
			SELECT t.task_id, COALESCE(t.destination_station_id, ''), t.state, t.created_at
			FROM tasks t
			WHERE t.destination_station_id = ?
			  AND t.state IN ('completed', 'failed', 'cancelled')
			  AND NOT EXISTS (
				SELECT 1 FROM runs r
				WHERE r.task_id = t.task_id
				  AND COALESCE(r.state, '') NOT IN ('complete', 'failed', 'cancelled')
			  )
			ORDER BY t.created_at DESC, t.task_id DESC
			LIMIT ?`, stationID, keepLast)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var t TaskRetentionInfo
			if err := rows.Scan(&t.TaskID, &t.StationID, &t.State, &t.CreatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			t.CreatedAt = t.CreatedAt.UTC()
			protected[t.TaskID] = true
			if !t.CreatedAt.After(cutoff.UTC()) {
				sel.KeptByFloor = append(sel.KeptByFloor, t)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT task_id, COALESCE(destination_station_id, ''), state, created_at
		FROM tasks
		WHERE destination_station_id = ? AND created_at <= ?
		ORDER BY created_at, task_id`, stationID, cutoff.UTC())
	if err != nil {
		return nil, err
	}
	var tasks []TaskRetentionInfo
	for rows.Next() {
		var t TaskRetentionInfo
		if err := rows.Scan(&t.TaskID, &t.StationID, &t.State, &t.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		t.CreatedAt = t.CreatedAt.UTC()
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range tasks {
		if protected[tasks[i].TaskID] {
			continue
		}
		runs, rerr := loadRunsForRetention(ctx, s.db, tasks[i].TaskID)
		if rerr != nil {
			return nil, rerr
		}
		tasks[i].Runs = runs
		if isTaskRetentionEligible(tasks[i]) {
			sel.Terminal = append(sel.Terminal, tasks[i])
		} else {
			sel.Skipped = append(sel.Skipped, tasks[i])
		}
	}
	return sel, nil
}

func loadRunsForRetention(ctx context.Context, q querier, taskID string) ([]RunRetentionInfo, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT run_id, COALESCE(working_root, ''), state
		FROM runs WHERE task_id = ? ORDER BY run_id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunRetentionInfo
	for rows.Next() {
		var r RunRetentionInfo
		if err := rows.Scan(&r.RunID, &r.WorkingRoot, &r.State); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func isTaskStateTerminal(state string) bool {
	switch state {
	case "completed", "failed", "cancelled":
		return true
	}
	return false
}

func isRunStateTerminal(state string) bool {
	switch state {
	case "complete", "failed", "cancelled":
		return true
	}
	return false
}

func isTaskRetentionEligible(t TaskRetentionInfo) bool {
	if !isTaskStateTerminal(t.State) {
		return false
	}
	for _, r := range t.Runs {
		if !isRunStateTerminal(r.State) {
			return false
		}
	}
	return true
}

// RetentionPurgeResult reports tasks purged together with cleanup intents.
type RetentionPurgeResult struct {
	PurgeResult
	RemovedTasks []TaskRetentionInfo
	Intents      []CleanupIntentRecord
}

// PurgeTasksForRetention transactionally re-validates selected tasks, performs
// a non-cascade purge, and inserts working-root cleanup intents in the same
// commit. Tasks that became active are skipped.
func (s *Store) PurgeTasksForRetention(ctx context.Context, taskIDs []string) (*RetentionPurgeResult, error) {
	out := &RetentionPurgeResult{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	err := s.InTx(ctx, func(tx *Tx) error {
		if err := tx.deferForeignKeys(ctx); err != nil {
			return err
		}
		var eligible []TaskRetentionInfo
		for _, id := range taskIDs {
			row := tx.tx.QueryRowContext(ctx, `
				SELECT task_id, COALESCE(destination_station_id, ''), state, created_at
				FROM tasks WHERE task_id = ?`, id)
			var t TaskRetentionInfo
			if err := row.Scan(&t.TaskID, &t.StationID, &t.State, &t.CreatedAt); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return err
			}
			t.CreatedAt = t.CreatedAt.UTC()
			runs, err := loadRunsForRetention(ctx, tx.tx, id)
			if err != nil {
				return err
			}
			t.Runs = runs
			if isTaskRetentionEligible(t) {
				eligible = append(eligible, t)
			}
		}
		if len(eligible) == 0 {
			return nil
		}
		ids := make([]string, 0, len(eligible))
		var runIDs, roots []string
		for _, t := range eligible {
			ids = append(ids, t.TaskID)
			for _, r := range t.Runs {
				runIDs = append(runIDs, r.RunID)
				if r.WorkingRoot != "" {
					roots = append(roots, r.WorkingRoot)
				}
			}
		}
		if err := purgeTasksNullifyRowsTx(ctx, tx, ids, runIDs, &out.Counts); err != nil {
			return err
		}
		out.TaskIDs = ids
		out.RunIDs = runIDs
		out.WorkingRoots = roots
		out.RemovedTasks = eligible

		now := nowUTC()
		for _, t := range eligible {
			for _, r := range t.Runs {
				if r.WorkingRoot == "" {
					continue
				}
				dedupe := "working_root:" + r.RunID
				if r.RunID == "" {
					dedupe = "working_root:" + r.WorkingRoot
				}
				existing, err := tx.CleanupIntents().FindActiveByDedupe(ctx, dedupe)
				if err != nil {
					return err
				}
				if existing != nil {
					out.Intents = append(out.Intents, *existing)
					continue
				}
				rec := &CleanupIntentRecord{
					IntentID:   "ci-" + uuid.NewString(),
					DedupeKey:  dedupe,
					Kind:       CleanupKindWorkingRoot,
					StationID:  t.StationID,
					TaskID:     t.TaskID,
					RunID:      r.RunID,
					TargetPath: r.WorkingRoot,
					State:      CleanupIntentPending,
					CreatedAt:  now,
					UpdatedAt:  now,
				}
				inserted, _, err := tx.CleanupIntents().Insert(ctx, rec)
				if err != nil {
					return err
				}
				out.Intents = append(out.Intents, *inserted)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AllWorkingRoots returns the set of working-root paths referenced by any run.
func (s *Store) AllWorkingRoots(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT working_root FROM runs WHERE working_root IS NOT NULL AND working_root <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out[p] = true
	}
	return out, rows.Err()
}

// TaskDestinationIDs returns distinct destination station IDs present on tasks.
func (s *Store) TaskDestinationIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT destination_station_id FROM tasks
		WHERE destination_station_id IS NOT NULL AND destination_station_id <> ''
		ORDER BY destination_station_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// countCleanupIntents is a test helper-friendly query.
func (r *CleanupIntentRepo) Count(ctx context.Context) (int, error) {
	var n int
	err := r.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM cleanup_intents`).Scan(&n)
	return n, err
}

var _ = strings.TrimSpace
