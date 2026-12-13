package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/gobobr/veriproc/internal/publication"
	"github.com/gobobr/veriproc/internal/store"
)

// PublicationWorkerAdapter exposes the runs-owned publication control plane
// through transport-neutral worker interfaces. It is the in-process adapter;
// a future API-backed adapter can replace it without changing the publisher.
type PublicationWorkerAdapter struct {
	svc *Service
}

func NewPublicationWorkerAdapter(svc *Service) *PublicationWorkerAdapter {
	return &PublicationWorkerAdapter{svc: svc}
}

// Next claims at most one pending publication and returns an assignment.
// Claiming and policy decisions stay in the control plane.
func (a *PublicationWorkerAdapter) Next(ctx context.Context) (*publication.Assignment, error) {
	return a.svc.nextPublicationAssignment(ctx)
}

func (a *PublicationWorkerAdapter) Checkpoint(ctx context.Context, assignment publication.Assignment, stagingIdentity string) error {
	return a.svc.store.Publications().RecordStagedIdentity(ctx, assignment.AttemptID, assignment.ClaimToken, stagingIdentity)
}

func (a *PublicationWorkerAdapter) Submit(ctx context.Context, result publication.Result) error {
	return a.svc.submitPublicationResult(ctx, result)
}

func (s *Service) nextPublicationAssignment(ctx context.Context) (*publication.Assignment, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pending, err := s.store.Publications().ListPending(ctx, 25)
		if err != nil {
			return nil, err
		}
		if len(pending) == 0 {
			return nil, nil
		}
		progressed := false
		for _, candidate := range pending {
			attempt, won, err := s.store.Publications().Claim(ctx, store.ClaimRequest{
				PublicationID: candidate.PublicationID,
				Actor:         candidate.RequestedBy,
				Reason:        candidate.RequestReason,
				Force:         candidate.RequestForce,
				At:            s.clock().UTC(),
			})
			if err != nil {
				return nil, err
			}
			if !won {
				continue
			}
			progressed = true
			assignment, ok, err := s.prepareAssignment(ctx, candidate, attempt)
			if err != nil {
				return nil, err
			}
			if ok {
				return assignment, nil
			}
		}
		if !progressed {
			return nil, nil
		}
	}
}

// prepareAssignment validates post-claim control-plane concerns. If it
// returns ok=false, the attempt has already been failed and finalized.
func (s *Service) prepareAssignment(ctx context.Context, p *store.PublicationRecord, attempt *store.PublicationAttempt) (*publication.Assignment, bool, error) {
	fail := func(stage, outcome, reason, refs string) (*publication.Assignment, bool, error) {
		at := s.clock().UTC()
		_, _ = s.completeAndLogPublicationAttempt(ctx, p, attempt, store.CompletionRequest{
			AttemptID:           attempt.AttemptID,
			ClaimToken:          attempt.ClaimToken,
			Success:             false,
			FailureStage:        stage,
			FailureReason:       reason,
			VerificationOutcome: outcome,
			DownstreamRefs:      refs,
			At:                  at,
		})
		_ = s.finalizeAfterPublication(ctx, p.ProducingRunID)
		return nil, false, nil
	}
	root := s.rollingArchives[p.ArchiveID]
	if root == "" {
		return fail("configuration", "unverified", fmt.Sprintf("publication archive %q is not configured", p.ArchiveID), "")
	}
	art, err := s.store.Artifacts().Get(ctx, p.ArtifactID)
	if err != nil {
		return fail("source", "unverified", "load source artifact: "+err.Error(), "")
	}
	if strings.TrimSpace(art.Path) == "" {
		return fail("source", "unverified", "source artifact has no path", "")
	}
	var downstreamRefs string
	if attempt.OnExisting == store.OnExistingOverwrite {
		targetPath := filepath.Join(root, p.TargetPath)
		consumers, err := s.store.Manifests().ListInputConsumers(ctx, targetPath, p.ArchiveID, p.TargetPath)
		if err != nil {
			return fail("guard", "unverified", "resolve downstream input consumers: "+err.Error(), "")
		}
		if len(consumers) > 0 {
			refs, _ := json.Marshal(consumers)
			downstreamRefs = string(refs)
			if !attempt.Forced {
				return fail("guard", "blocked", "overwrite refused: target is an input of an existing downstream run", downstreamRefs)
			}
			if strings.TrimSpace(attempt.Reason) == "" {
				return fail("guard", "blocked", "forced overwrite requires a reason", downstreamRefs)
			}
		}
	}
	recorded := s.recordedTargetFor(ctx, p.PublicationID)
	return &publication.Assignment{
		PublicationID:  p.PublicationID,
		AttemptID:      attempt.AttemptID,
		ClaimToken:     attempt.ClaimToken,
		SourcePath:     art.Path,
		ArchiveID:      p.ArchiveID,
		TargetPath:     p.TargetPath,
		Mode:           p.PublicationMode,
		OnExisting:     attempt.OnExisting,
		RecordedTarget: recorded,
		DownstreamRefs: downstreamRefs,
	}, true, nil
}

// recordedTargetFor returns the latest authoritative postcondition identity
// for this logical publication, enabling crash recovery and idempotent retries.
//
// A failed verify/conflict result also records the observed target identity,
// but that identity is evidence of a FOREIGN object, not of our publication.
// It must never become a future verification baseline. Only successful
// attempts authorize target/staging identity directly. A failed recovery
// attempt may contribute its pre-rename staging identity so a crash after the
// rename can be recognized on the next attempt.
func (s *Service) recordedTargetFor(ctx context.Context, publicationID string) string {
	attempts, err := s.store.Publications().ListAttempts(ctx, publicationID)
	if err != nil {
		return ""
	}
	for _, a := range attempts {
		if a.State == store.AttemptStateInProgress {
			continue
		}
		if a.State == store.AttemptStateSucceeded {
			if a.TargetIdentity != "" {
				return a.TargetIdentity
			}
			if a.StagingIdentity != "" {
				return a.StagingIdentity
			}
			continue
		}
		if a.State == store.AttemptStateFailed &&
			a.FailureStage == "recovery" && a.StagingIdentity != "" {
			return a.StagingIdentity
		}
	}
	return ""
}

func (s *Service) submitPublicationResult(ctx context.Context, result publication.Result) error {
	p, err := s.store.Publications().Get(ctx, result.PublicationID)
	if err != nil {
		return err
	}
	verification := result.VerificationOutcome
	if verification == "" {
		verification = "unverified"
	}
	if _, err := s.completeAndLogPublicationAttempt(ctx, p, nil, store.CompletionRequest{
		AttemptID:              result.AttemptID,
		ClaimToken:             result.ClaimToken,
		Success:                result.Success,
		FailureStage:           result.FailureStage,
		FailureReason:          result.FailureReason,
		VerificationOutcome:    verification,
		SourceIdentity:         result.SourceIdentity,
		TargetIdentity:         result.TargetIdentity,
		PreviousTargetMetadata: result.PreviousTargetMetadata,
		NewTargetMetadata:      result.NewTargetMetadata,
		DownstreamRefs:         result.DownstreamRefs,
		At:                     s.clock().UTC(),
	}); err != nil {
		return err
	}
	return s.finalizeAfterPublication(ctx, p.ProducingRunID)
}

func (s *Service) finalizeAfterPublication(ctx context.Context, runID string) error {
	if strings.TrimSpace(runID) == "" {
		return nil
	}
	_, err := s.Finalize(ctx, runID)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrPublicationPending),
		errors.Is(err, ErrPublicationBlocked),
		errors.Is(err, ErrFinalizationInProgress),
		errors.Is(err, ErrInvalidStateTransition):
		return nil
	default:
		return err
	}
}

// LatestPublicationAttempt returns the most recent attempt for API
// diagnostics. A publication without attempts yields store.ErrNotFound.
func (s *Service) LatestPublicationAttempt(ctx context.Context, publicationID string) (*store.PublicationAttempt, error) {
	return s.store.Publications().LatestAttempt(ctx, publicationID)
}
