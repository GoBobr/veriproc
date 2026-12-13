package runs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/gobobr/veriproc/internal/store"
)

// Republication errors. HTTP maps these to stable conflict/not-found responses.
var (
	ErrNoValidatedOutputs      = errors.New("runs: run has no validated outputs to republish")
	ErrRepublishIneligible     = errors.New("runs: run is not eligible for republication")
	ErrPublicationSelection    = errors.New("runs: publication is not part of this run")
	ErrPublicationAttemptLive  = errors.New("runs: publication is already being attempted")
	ErrInvalidRepublishRequest = errors.New("runs: invalid republication request")
)

// RepublishRequest describes an enqueue-only publication retry.
type RepublishRequest struct {
	PublicationIDs []string
	OnExisting     string
	Actor          string
	Reason         string
	Force          bool
}

// RepublishedPublication is the accepted/current state returned to the caller.
type RepublishedPublication struct {
	PublicationID string
	State         string
	OnExisting    string
	AttemptCount  int
}

// RepublishResult is the durable enqueue outcome. It does not imply that any
// file movement has completed.
type RepublishResult struct {
	Run          *store.RunRecord
	Publications []RepublishedPublication
}

// Republish re-enqueues existing validated publication intents, or rebuilds
// missing intents from already-validated output artifacts for legacy runs. It
// never executes a run, validates outputs, or touches the filesystem.
func (s *Service) Republish(ctx context.Context, runID string, req RepublishRequest) (*RepublishResult, error) {
	run, err := s.store.Runs().Get(ctx, runID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	switch run.State {
	case "complete", "failed":
		// Eligible provided validated output artifacts/publications exist below.
	case "finalizing":
		if run.FinalizationStage != "publication" {
			return nil, ErrRepublishIneligible
		}
	default:
		return nil, ErrRepublishIneligible
	}
	onExisting := strings.ToLower(strings.TrimSpace(req.OnExisting))
	switch onExisting {
	case "", store.OnExistingVerify, store.OnExistingOverwrite, store.OnExistingSkip:
	default:
		return nil, fmt.Errorf("%w: on_existing %q is not supported", ErrInvalidRepublishRequest, req.OnExisting)
	}
	if req.Force {
		if strings.TrimSpace(req.Reason) == "" {
			return nil, fmt.Errorf("%w: force requires a reason", ErrInvalidRepublishRequest)
		}
		if onExisting != "" && onExisting != store.OnExistingOverwrite {
			return nil, fmt.Errorf("%w: force requires on_existing=overwrite", ErrInvalidRepublishRequest)
		}
	}
	existing, err := s.store.Publications().ListByRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*store.PublicationRecord, len(existing))
	for _, p := range existing {
		byID[p.PublicationID] = p
	}

	selected := make([]string, 0, len(existing))
	if len(req.PublicationIDs) > 0 {
		seen := map[string]bool{}
		for _, id := range req.PublicationIDs {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				return nil, fmt.Errorf("%w: duplicate or empty publication id", ErrInvalidRepublishRequest)
			}
			seen[id] = true
			p, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("%w: %s", ErrPublicationSelection, id)
			}
			selected = append(selected, p.PublicationID)
		}
	} else {
		for _, p := range existing {
			selected = append(selected, p.PublicationID)
		}
	}

	var rebuilt []*store.PublicationRecord
	if len(req.PublicationIDs) == 0 {
		artifacts, err := s.store.Artifacts().ListByRun(ctx, runID, "output")
		if err != nil {
			return nil, err
		}
		if len(artifacts) > 0 {
			rebuilt, err = s.buildPublicationIntents(ctx, run, artifacts)
			if err != nil {
				return nil, err
			}
		}
		for _, p := range rebuilt {
			if _, ok := byID[p.PublicationID]; !ok {
				selected = append(selected, p.PublicationID)
			}
		}
	}
	if len(selected) == 0 {
		return nil, ErrNoValidatedOutputs
	}

	// Validate all selected rows and sources before the enqueue transaction.
	toEnqueue := make([]*store.PublicationRecord, 0, len(selected))
	for _, id := range selected {
		p := byID[id]
		if p == nil {
			for _, candidate := range rebuilt {
				if candidate.PublicationID == id {
					p = candidate
					break
				}
			}
		}
		if p == nil {
			return nil, fmt.Errorf("%w: %s", ErrPublicationSelection, id)
		}
		if p.PublicationState == store.PublicationStatePublishing {
			return nil, fmt.Errorf("%w: %s", ErrPublicationAttemptLive, id)
		}
		if s.rollingArchives[p.ArchiveID] == "" {
			return nil, fmt.Errorf("publication archive %q is not configured", p.ArchiveID)
		}
		art, err := s.store.Artifacts().Get(ctx, p.ArtifactID)
		if err != nil {
			return nil, ErrNoValidatedOutputs
		}
		if strings.TrimSpace(art.Path) == "" {
			return nil, ErrNoValidatedOutputs
		}
		if _, err := os.Lstat(art.Path); err != nil {
			return nil, fmt.Errorf("%w: %s", ErrNoValidatedOutputs, p.PublicationID)
		}
		toEnqueue = append(toEnqueue, p)
	}
	// Force is only meaningful for the effective overwrite policy. When the
	// caller did not override policy, all selected rows must already be
	// overwrite rows.
	if req.Force && onExisting == "" {
		for _, p := range toEnqueue {
			if p.OnExisting != store.OnExistingOverwrite {
				return nil, fmt.Errorf("%w: force requires on_existing=overwrite", ErrInvalidRepublishRequest)
			}
		}
	}

	reopenCandidate := run.State == "failed" &&
		run.FailureStage == "publication" &&
		run.FinalizationStage == "publication"
	reopened := false

	at := s.clock().UTC()
	out := &RepublishResult{Run: run, Publications: make([]RepublishedPublication, 0, len(toEnqueue))}
	err = s.store.InTx(ctx, func(tx *store.Tx) error {
		for _, p := range toEnqueue {
			current, err := tx.Publications().Get(ctx, p.PublicationID)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					if err := tx.Publications().Ensure(ctx, p); err != nil {
						return err
					}
					current = p
				} else {
					return err
				}
			}
			if current.PublicationState == store.PublicationStatePublishing {
				return fmt.Errorf("%w: %s", ErrPublicationAttemptLive, current.PublicationID)
			}
			effectivePolicy := onExisting
			if effectivePolicy == "" {
				effectivePolicy = current.OnExisting
				if effectivePolicy == "" {
					effectivePolicy = store.OnExistingVerify
				}
			}
			if req.Force && effectivePolicy != store.OnExistingOverwrite {
				return fmt.Errorf("%w: force requires on_existing=overwrite", ErrInvalidRepublishRequest)
			}
			enqueued, err := tx.Publications().EnqueueRetry(ctx, store.EnqueueRetryRequest{
				PublicationID: current.PublicationID,
				OnExisting:    effectivePolicy,
				Actor:         req.Actor,
				Reason:        req.Reason,
				Force:         req.Force,
				At:            at,
			})
			if err != nil {
				if errors.Is(err, store.ErrPublicationNotClaimable) {
					return fmt.Errorf("%w: %s", ErrPublicationAttemptLive, current.PublicationID)
				}
				return err
			}
			out.Publications = append(out.Publications, RepublishedPublication{
				PublicationID: enqueued.PublicationID,
				State:         enqueued.PublicationState,
				OnExisting:    enqueued.OnExisting,
				AttemptCount:  enqueued.AttemptCount,
			})
		}
		if reopenCandidate {
			pubs, err := tx.Publications().ListByRun(ctx, runID)
			if err != nil {
				return err
			}
			stillFailed := false
			for _, p := range pubs {
				if p.PublicationState == store.PublicationStateFailed {
					stillFailed = true
					break
				}
			}
			if !stillFailed {
				task, err := tx.Tasks().Get(ctx, run.TaskID)
				if err != nil {
					return err
				}
				// Do not revive an old run over a newer execution retry, or overwrite
				// a task that independently reached a terminal completed/cancelled
				// state. Accepted/waiting/running/failed nonterminal projections can
				// all legitimately represent a run that reached publication.
				if task.State != "completed" && task.State != "cancelled" &&
					(!task.LatestRetryIndex.Valid || int(task.LatestRetryIndex.Int64) == run.RetryIndex) {
					if err := tx.Runs().ReopenPublicationFailure(ctx, runID); err != nil {
						return err
					}
					if err := tx.Tasks().SetState(ctx, run.TaskID, "running", ""); err != nil {
						return err
					}
					reopened = true
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if reopened {
		updated, err := s.store.Runs().Get(ctx, runID)
		if err != nil {
			return nil, err
		}
		out.Run = updated
	}
	return out, nil
}
