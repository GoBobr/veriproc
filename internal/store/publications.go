package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// PublicationState constants for rolling_archive_publications.publication_state.
const (
	PublicationStatePending   = "pending"
	PublicationStatePublished = "published"
	PublicationStateFailed    = "failed"
	// Publishing is a transient claimed state. It is not a terminal state.
	PublicationStatePublishing = "publishing"
)

// Publication attempt terminal/active states.
const (
	AttemptStateInProgress = "in_progress"
	AttemptStateSucceeded  = "succeeded"
	AttemptStateFailed     = "failed"
)

// Existing-target policies.
const (
	OnExistingVerify    = "verify"
	OnExistingOverwrite = "overwrite"
	OnExistingSkip      = "skip"
)

// ErrPublicationNotClaimable indicates that an atomic claim lost to another
// control-plane worker or that the publication is no longer pending.
var ErrPublicationNotClaimable = errors.New("store: publication not claimable")

// ErrPublicationClaimMismatch indicates that a result/heartbeat does not
// belong to the current attempt claim token.
var ErrPublicationClaimMismatch = errors.New("store: publication claim mismatch")

// PublicationRecord persists one rolling-archive publication request.
// Spec §4.3.12 / §4.6.6.
type PublicationRecord struct {
	PublicationID          string
	ArtifactID             string
	ProducingRunID         string
	ArchiveID              string
	TargetPath             string
	ObjectKind             string
	PublicationMode        string
	PublicationState       string
	Size                   int64
	Checksum               string
	ChecksumAlgo           string
	ChecksumSource         string
	FailureReason          string
	CreatedAt              time.Time
	PublishedAt            sql.NullTime
	OnExisting             string
	AttemptCount           int
	LastAttemptAt          sql.NullTime
	FailureStage           string
	VerificationOutcome    string
	PreviousTargetMetadata string
	RequestedAt            sql.NullTime
	RequestedBy            string
	RequestReason          string
	RequestForce           bool
}

// PublicationAttempt is one execution attempt of a publication.
type PublicationAttempt struct {
	AttemptID              string
	PublicationID          string
	AttemptNumber          int
	ClaimToken             string
	State                  string
	OnExisting             string
	Actor                  string
	Reason                 string
	Forced                 bool
	FailureStage           string
	FailureReason          string
	VerificationOutcome    string
	SourceIdentity         string
	StagingIdentity        string
	TargetIdentity         string
	PreviousTargetMetadata string
	NewTargetMetadata      string
	DownstreamRefs         string
	CreatedAt              time.Time
	CompletedAt            sql.NullTime
}

// ClaimRequest is an atomic control-plane claim of a pending publication.
type ClaimRequest struct {
	PublicationID string
	AttemptID     string // optional; generated when empty
	ClaimToken    string // optional; generated when empty
	Actor         string
	Reason        string
	Force         bool
	At            time.Time
}

// CompletionRequest is the idempotent result of an attempt.
type CompletionRequest struct {
	AttemptID              string
	ClaimToken             string
	Success                bool
	FailureStage           string
	FailureReason          string
	VerificationOutcome    string
	SourceIdentity         string
	TargetIdentity         string
	PreviousTargetMetadata string
	NewTargetMetadata      string
	DownstreamRefs         string
	At                     time.Time
}

// EnqueueRetryRequest describes a durable operator retry request.
type EnqueueRetryRequest struct {
	PublicationID string
	OnExisting    string
	Actor         string
	Reason        string
	Force         bool
	At            time.Time
}

// PublicationRepo persists publications.
type PublicationRepo struct {
	q       querier
	dialect dialect
}

// Insert creates a new publication row in pending state. Returns ErrConflict
// on duplicate (artifact, archive, target_path).
func (r *PublicationRepo) Insert(ctx context.Context, p *PublicationRecord) error {
	if p.CreatedAt.IsZero() {
		p.CreatedAt = nowUTC()
	}
	if p.PublicationState == "" {
		p.PublicationState = PublicationStatePending
	}
	if p.PublicationMode == "" {
		p.PublicationMode = "copy"
	}
	if p.ObjectKind == "" {
		p.ObjectKind = ObjectKindRegularFile
	}
	if p.OnExisting == "" {
		p.OnExisting = OnExistingVerify
	}
	_, err := r.q.ExecContext(ctx, `
		INSERT INTO rolling_archive_publications
			(publication_id, artifact_id, producing_run_id, archive_id, target_path,
			 object_kind, publication_mode, publication_state, size, checksum, checksum_algo, checksum_source,
			 failure_reason, created_at, published_at, on_existing, attempt_count,
			 last_attempt_at, failure_stage, verification_outcome, previous_target_metadata,
			 requested_at, requested_by, request_reason, request_force)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.PublicationID, p.ArtifactID, nullStr(p.ProducingRunID), p.ArchiveID, p.TargetPath,
		p.ObjectKind, p.PublicationMode, p.PublicationState, nullInt(p.Size), nullStr(p.Checksum),
		nullStr(p.ChecksumAlgo), nullStr(p.ChecksumSource), nullStr(p.FailureReason),
		p.CreatedAt.UTC(), nullTime(p.PublishedAt), p.OnExisting, p.AttemptCount,
		nullTime(p.LastAttemptAt), nullStr(p.FailureStage), nullStr(p.VerificationOutcome),
		nullStr(p.PreviousTargetMetadata), nullTime(p.RequestedAt), nullStr(p.RequestedBy),
		nullStr(p.RequestReason), boolInt(p.RequestForce))
	if err != nil {
		if r.dialect.IsUniqueViolation(err) {
			return ErrConflict
		}
		return err
	}
	return nil
}

// Ensure inserts a publication intent idempotently. Repeating the same
// deterministic intent is a no-op; a conflicting reuse of identity is an
// error.
func (r *PublicationRepo) Ensure(ctx context.Context, p *PublicationRecord) error {
	err := r.Insert(ctx, p)
	if !errors.Is(err, ErrConflict) {
		return err
	}
	existing, getErr := r.Get(ctx, p.PublicationID)
	if getErr != nil {
		return err
	}
	if existing.ArtifactID == p.ArtifactID &&
		existing.ProducingRunID == p.ProducingRunID &&
		existing.ArchiveID == p.ArchiveID &&
		existing.TargetPath == p.TargetPath &&
		existing.ObjectKind == p.ObjectKind &&
		existing.PublicationMode == p.PublicationMode {
		return nil
	}
	return ErrConflict
}

const publicationSelect = `SELECT publication_id, artifact_id, COALESCE(producing_run_id, ''), archive_id,
	       target_path, COALESCE(object_kind,'regular_file'), publication_mode, publication_state,
	       COALESCE(size, 0), COALESCE(checksum, ''), COALESCE(checksum_algo, ''), COALESCE(checksum_source, ''),
	       COALESCE(failure_reason, ''), created_at, published_at,
	       COALESCE(on_existing, 'verify'), COALESCE(attempt_count, 0), last_attempt_at,
	       COALESCE(failure_stage, ''), COALESCE(verification_outcome, ''),
	       COALESCE(previous_target_metadata, ''), requested_at,
	       COALESCE(requested_by, ''), COALESCE(request_reason, ''), COALESCE(request_force, 0)
	FROM rolling_archive_publications`

// MarkPublished records that a publication has succeeded. It accepts a
// claimed publication as well as a pending one for backwards compatibility.
func (r *PublicationRepo) MarkPublished(ctx context.Context, id string, at time.Time) error {
	res, err := r.q.ExecContext(ctx, `
		UPDATE rolling_archive_publications
		SET publication_state = 'published', published_at = ?, failure_reason = NULL, failure_stage = NULL
		WHERE publication_id = ? AND publication_state IN ('pending', 'publishing')`,
		at.UTC(), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkFailed records that a publication attempt has failed (terminal).
func (r *PublicationRepo) MarkFailed(ctx context.Context, id, reason string) error {
	_, err := r.q.ExecContext(ctx, `
		UPDATE rolling_archive_publications
		SET publication_state = 'failed', failure_reason = ?
		WHERE publication_id = ?`, reason, id)
	return err
}

// ListPending returns up to limit publications still pending. Used by the
// control-plane publisher dispatcher.
func (r *PublicationRepo) ListPending(ctx context.Context, limit int) ([]*PublicationRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.q.QueryContext(ctx, publicationSelect+`
		WHERE publication_state = 'pending'
		ORDER BY created_at ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPublications(rows)
}

// ListByRun returns all publications produced by a run.
func (r *PublicationRepo) ListByRun(ctx context.Context, runID string) ([]*PublicationRecord, error) {
	rows, err := r.q.QueryContext(ctx, publicationSelect+`
		WHERE producing_run_id = ?
		ORDER BY created_at ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPublications(rows)
}

// ListByArtifact returns all publications referencing artifactID.
func (r *PublicationRepo) ListByArtifact(ctx context.Context, artifactID string) ([]*PublicationRecord, error) {
	rows, err := r.q.QueryContext(ctx, publicationSelect+`
		WHERE artifact_id = ?
		ORDER BY created_at ASC`, artifactID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPublications(rows)
}

// Get returns a single publication by id.
func (r *PublicationRepo) Get(ctx context.Context, id string) (*PublicationRecord, error) {
	row := r.q.QueryRowContext(ctx, publicationSelect+` WHERE publication_id = ?`, id)
	return scanPublication(row)
}

func scanPublication(s scanner) (*PublicationRecord, error) {
	var p PublicationRecord
	if err := s.Scan(&p.PublicationID, &p.ArtifactID, &p.ProducingRunID, &p.ArchiveID,
		&p.TargetPath, &p.ObjectKind, &p.PublicationMode, &p.PublicationState,
		&p.Size, &p.Checksum, &p.ChecksumAlgo, &p.ChecksumSource,
		&p.FailureReason, &p.CreatedAt, &p.PublishedAt,
		&p.OnExisting, &p.AttemptCount, &p.LastAttemptAt,
		&p.FailureStage, &p.VerificationOutcome, &p.PreviousTargetMetadata,
		&p.RequestedAt, &p.RequestedBy, &p.RequestReason, &p.RequestForce); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.CreatedAt = p.CreatedAt.UTC()
	if p.LastAttemptAt.Valid {
		p.LastAttemptAt.Time = p.LastAttemptAt.Time.UTC()
	}
	if p.RequestedAt.Valid {
		p.RequestedAt.Time = p.RequestedAt.Time.UTC()
	}
	return &p, nil
}

func scanPublications(rows *sql.Rows) ([]*PublicationRecord, error) {
	var out []*PublicationRecord
	for rows.Next() {
		p, err := scanPublication(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// transact runs fn in the caller's transaction when possible, or opens a
// short one when the repository is bound to the connection pool.
func (r *PublicationRepo) transact(ctx context.Context, fn func(q querier) error) error {
	if tx, ok := r.q.(*sql.Tx); ok {
		return fn(tx)
	}
	db, ok := r.q.(*sql.DB)
	if !ok {
		return fn(r.q)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func randomToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
