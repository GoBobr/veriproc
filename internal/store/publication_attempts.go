package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Claim atomically transitions a pending publication to `publishing`,
// increments its attempt count, and inserts the matching in-progress attempt.
// Exactly one caller can win. The caller must already have validated policy
// and overwrite guards at the control-plane layer.
func (r *PublicationRepo) Claim(ctx context.Context, req ClaimRequest) (*PublicationAttempt, bool, error) {
	at := req.At
	if at.IsZero() {
		at = nowUTC()
	}
	at = at.UTC()
	attemptID := req.AttemptID
	if attemptID == "" {
		attemptID = "puba-" + randomToken()
	}
	claimToken := req.ClaimToken
	if claimToken == "" {
		claimToken = randomToken()
	}
	var attempt *PublicationAttempt
	err := r.transact(ctx, func(q querier) error {
		res, err := q.ExecContext(ctx, `
			UPDATE rolling_archive_publications
			SET publication_state = 'publishing', attempt_count = attempt_count + 1,
			    last_attempt_at = ?
			WHERE publication_id = ? AND publication_state = 'pending'`,
			at, req.PublicationID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrPublicationNotClaimable
		}
		var attemptNumber, requestForce int
		var onExisting string
		if err := q.QueryRowContext(ctx, `
			SELECT attempt_count, COALESCE(on_existing, 'verify'), COALESCE(request_force, 0)
			FROM rolling_archive_publications WHERE publication_id = ?`,
			req.PublicationID).Scan(&attemptNumber, &onExisting, &requestForce); err != nil {
			return err
		}
		attempt = &PublicationAttempt{
			AttemptID:     attemptID,
			PublicationID: req.PublicationID,
			AttemptNumber: attemptNumber,
			ClaimToken:    claimToken,
			State:         AttemptStateInProgress,
			OnExisting:    onExisting,
			Actor:         req.Actor,
			Reason:        req.Reason,
			Forced:        req.Force || requestForce != 0,
			CreatedAt:     at,
		}
		_, err = q.ExecContext(ctx, `
			INSERT INTO publication_attempts
				(attempt_id, publication_id, attempt_number, claim_token, state,
				 on_existing, actor, reason, forced, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			attempt.AttemptID, attempt.PublicationID, attempt.AttemptNumber,
			attempt.ClaimToken, attempt.State, attempt.OnExisting,
			nullStr(attempt.Actor), nullStr(attempt.Reason), boolInt(attempt.Forced), at)
		return err
	})
	if errors.Is(err, ErrPublicationNotClaimable) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return attempt, true, nil
}

// EnqueueRetry marks a publication pending again without executing it. All
// validation of the caller's selected set belongs in the caller's transaction.
func (r *PublicationRepo) EnqueueRetry(ctx context.Context, req EnqueueRetryRequest) (*PublicationRecord, error) {
	at := req.At
	if at.IsZero() {
		at = nowUTC()
	}
	at = at.UTC()
	var out *PublicationRecord
	err := r.transact(ctx, func(q querier) error {
		res, err := q.ExecContext(ctx, `
			UPDATE rolling_archive_publications
			SET publication_state = 'pending',
			    on_existing = COALESCE(NULLIF(?, ''), on_existing),
			    requested_at = ?, requested_by = ?, request_reason = ?, request_force = ?
			WHERE publication_id = ?
			  AND publication_state IN ('pending', 'failed', 'published')`,
			req.OnExisting, at, nullStr(req.Actor), nullStr(req.Reason), boolInt(req.Force), req.PublicationID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			var state string
			err := q.QueryRowContext(ctx,
				`SELECT publication_state FROM rolling_archive_publications WHERE publication_id = ?`,
				req.PublicationID).Scan(&state)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			return ErrPublicationNotClaimable
		}
		p, err := scanPublication(q.QueryRowContext(ctx,
			publicationSelect+` WHERE publication_id = ?`, req.PublicationID))
		if err != nil {
			return err
		}
		out = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RecordStagedIdentity persists the pre-rename identity for crash recovery.
// It is valid only for the current in-progress claim.
func (r *PublicationRepo) RecordStagedIdentity(ctx context.Context, attemptID, claimToken, stagingIdentity string) error {
	res, err := r.q.ExecContext(ctx, `
		UPDATE publication_attempts
		SET staging_identity = ?
		WHERE attempt_id = ? AND claim_token = ? AND state = 'in_progress'`,
		nullStr(stagingIdentity), attemptID, claimToken)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrPublicationClaimMismatch
	}
	return nil
}

// CompleteAttempt idempotently records the result of a claimed attempt and
// updates the parent publication. Repeating the same terminal result is a
// no-op; a result from a different claim token is rejected.
func (r *PublicationRepo) CompleteAttempt(ctx context.Context, req CompletionRequest) error {
	_, err := r.CompleteAttemptWithTransition(ctx, req)
	return err
}

// CompleteAttemptWithTransition is CompleteAttempt plus a report of whether
// this call actually transitioned the attempt from in_progress to terminal.
// A duplicate result returns false with a nil error; callers can use that to
// make terminal side effects such as audit logging exactly-once.
func (r *PublicationRepo) CompleteAttemptWithTransition(ctx context.Context, req CompletionRequest) (bool, error) {
	at := req.At
	if at.IsZero() {
		at = nowUTC()
	}
	at = at.UTC()
	transitioned := false
	err := r.transact(ctx, func(q querier) error {
		var publicationID, token, state string
		err := q.QueryRowContext(ctx, `
			SELECT publication_id, claim_token, state
			FROM publication_attempts WHERE attempt_id = ?`, req.AttemptID).Scan(&publicationID, &token, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if token != req.ClaimToken {
			return ErrPublicationClaimMismatch
		}
		if state != AttemptStateInProgress {
			// Duplicate delivery of a terminal result is harmless.
			return nil
		}
		attemptState := AttemptStateFailed
		pubState := PublicationStateFailed
		if req.Success {
			attemptState = AttemptStateSucceeded
			pubState = PublicationStatePublished
		}
		if _, err := q.ExecContext(ctx, `
			UPDATE publication_attempts
			SET state = ?, failure_stage = ?, failure_reason = ?,
			    verification_outcome = ?, source_identity = COALESCE(NULLIF(?, ''), source_identity),
			    target_identity = ?, previous_target_metadata = ?,
			    new_target_metadata = ?, downstream_refs = ?, completed_at = ?
			WHERE attempt_id = ? AND state = 'in_progress'`,
			attemptState, nullStr(req.FailureStage), nullStr(req.FailureReason),
			nullStr(req.VerificationOutcome), req.SourceIdentity,
			nullStr(req.TargetIdentity), nullStr(req.PreviousTargetMetadata),
			nullStr(req.NewTargetMetadata), nullStr(req.DownstreamRefs), at,
			req.AttemptID); err != nil {
			return err
		}
		if req.Success {
			_, err = q.ExecContext(ctx, `
				UPDATE rolling_archive_publications
				SET publication_state = ?, published_at = ?, failure_stage = NULL,
				    failure_reason = NULL, verification_outcome = ?,
				    previous_target_metadata = COALESCE(NULLIF(?, ''), previous_target_metadata)
				WHERE publication_id = ?`,
				pubState, at, nullStr(req.VerificationOutcome),
				req.PreviousTargetMetadata, publicationID)
		} else {
			_, err = q.ExecContext(ctx, `
				UPDATE rolling_archive_publications
				SET publication_state = ?, failure_stage = ?, failure_reason = ?,
				    verification_outcome = ?,
				    previous_target_metadata = COALESCE(NULLIF(?, ''), previous_target_metadata)
				WHERE publication_id = ?`,
				pubState, nullStr(req.FailureStage), nullStr(req.FailureReason),
				nullStr(req.VerificationOutcome), req.PreviousTargetMetadata, publicationID)
		}
		if err != nil {
			return err
		}
		transitioned = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return transitioned, nil
}

// FailAttempt is a convenience wrapper for a failed result.
func (r *PublicationRepo) FailAttempt(ctx context.Context, attemptID, claimToken, stage, reason string, at time.Time) error {
	return r.CompleteAttempt(ctx, CompletionRequest{
		AttemptID:     attemptID,
		ClaimToken:    claimToken,
		Success:       false,
		FailureStage:  stage,
		FailureReason: reason,
		At:            at,
	})
}

// RecoveredPublicationClaim identifies an in-progress attempt that startup
// recovery returned to pending. It supports audit logging in the control
// plane without exposing additional database state.
type RecoveredPublicationClaim struct {
	PublicationID string
	AttemptID     string
	AttemptNumber int
	OnExisting    string
}

// RecoverStaleClaims returns publications left in `publishing` by a stopped
// backend to `pending`, preserving their attempt history. The attempts are
// marked failed so late results cannot complete them.
func (r *PublicationRepo) RecoverStaleClaims(ctx context.Context, at time.Time) (int, error) {
	claims, err := r.RecoverStaleClaimDetails(ctx, at)
	if err != nil {
		return 0, err
	}
	seen := make(map[string]struct{}, len(claims))
	for _, claim := range claims {
		seen[claim.PublicationID] = struct{}{}
	}
	return len(seen), nil
}

// RecoverStaleClaimDetails performs stale-claim recovery and returns the
// terminalized attempts so the caller can write an audit record. The state
// transition remains atomic and occurs only once; a second call returns no
// details.
func (r *PublicationRepo) RecoverStaleClaimDetails(ctx context.Context, at time.Time) ([]RecoveredPublicationClaim, error) {
	if at.IsZero() {
		at = nowUTC()
	}
	at = at.UTC()
	var claims []RecoveredPublicationClaim
	err := r.transact(ctx, func(q querier) error {
		rows, err := q.QueryContext(ctx,
			`SELECT publication_id FROM rolling_archive_publications WHERE publication_state = 'publishing'`)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, id := range ids {
			attemptRows, err := q.QueryContext(ctx, `
				SELECT attempt_id, attempt_number, COALESCE(on_existing, 'verify')
				FROM publication_attempts
				WHERE publication_id = ? AND state = 'in_progress'
				ORDER BY attempt_number`, id)
			if err != nil {
				return err
			}
			for attemptRows.Next() {
				var claim RecoveredPublicationClaim
				claim.PublicationID = id
				if err := attemptRows.Scan(&claim.AttemptID, &claim.AttemptNumber, &claim.OnExisting); err != nil {
					attemptRows.Close()
					return err
				}
				claims = append(claims, claim)
			}
			if err := attemptRows.Err(); err != nil {
				attemptRows.Close()
				return err
			}
			attemptRows.Close()
			if _, err := q.ExecContext(ctx, `
				UPDATE publication_attempts
				SET state = 'failed', failure_stage = 'recovery',
				    failure_reason = 'publication worker stopped before reporting an outcome',
				    completed_at = ?
				WHERE publication_id = ? AND state = 'in_progress'`, at, id); err != nil {
				return err
			}
			if _, err := q.ExecContext(ctx, `
				UPDATE rolling_archive_publications
				SET publication_state = 'pending', failure_stage = 'recovery',
				    failure_reason = 'publication worker stopped before reporting an outcome',
				    verification_outcome = 'abandoned'
				WHERE publication_id = ? AND publication_state = 'publishing'`, id); err != nil {
				return err
			}
		}
		return nil
	})
	return claims, err
}

const attemptSelect = `SELECT attempt_id, publication_id, attempt_number, claim_token, state,
	COALESCE(on_existing, 'verify'), COALESCE(actor, ''), COALESCE(reason, ''),
	COALESCE(forced, 0), COALESCE(failure_stage, ''), COALESCE(failure_reason, ''),
	COALESCE(verification_outcome, ''), COALESCE(source_identity, ''),
	COALESCE(staging_identity, ''), COALESCE(target_identity, ''),
	COALESCE(previous_target_metadata, ''), COALESCE(new_target_metadata, ''),
	COALESCE(downstream_refs, ''), created_at, completed_at
	FROM publication_attempts`

func scanAttempt(s scanner) (*PublicationAttempt, error) {
	var a PublicationAttempt
	if err := s.Scan(&a.AttemptID, &a.PublicationID, &a.AttemptNumber, &a.ClaimToken,
		&a.State, &a.OnExisting, &a.Actor, &a.Reason, &a.Forced, &a.FailureStage, &a.FailureReason,
		&a.VerificationOutcome, &a.SourceIdentity, &a.StagingIdentity, &a.TargetIdentity,
		&a.PreviousTargetMetadata, &a.NewTargetMetadata, &a.DownstreamRefs,
		&a.CreatedAt, &a.CompletedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.CreatedAt = a.CreatedAt.UTC()
	if a.CompletedAt.Valid {
		a.CompletedAt.Time = a.CompletedAt.Time.UTC()
	}
	return &a, nil
}

// ListAttempts returns all attempts for a publication, newest first.
func (r *PublicationRepo) ListAttempts(ctx context.Context, publicationID string) ([]*PublicationAttempt, error) {
	rows, err := r.q.QueryContext(ctx, attemptSelect+`
		WHERE publication_id = ? ORDER BY attempt_number DESC`, publicationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*PublicationAttempt
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// LatestAttempt returns the highest-numbered attempt for a publication.
func (r *PublicationRepo) LatestAttempt(ctx context.Context, publicationID string) (*PublicationAttempt, error) {
	return scanAttempt(r.q.QueryRowContext(ctx, attemptSelect+`
		WHERE publication_id = ? ORDER BY attempt_number DESC LIMIT 1`, publicationID))
}
