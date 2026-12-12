// Package publication contains the transport-neutral publication execution
// boundary. It has no dependency on the store, runs, or HTTP packages: a
// worker receives an assignment and returns an observed result, optionally
// persisting a pre-rename checkpoint through a caller-supplied callback.
package publication

import (
	"context"
	"errors"
	"os"

	"github.com/gobobr/veriproc/internal/fileops"
)

// Assignment is one already-claimed publication execution.
type Assignment struct {
	PublicationID string
	AttemptID     string
	ClaimToken    string
	SourcePath    string
	ArchiveID     string
	TargetPath    string // relative to the archive root
	Target        string // absolute path, resolved by the worker
	Mode          string
	OnExisting    string
	// RecordedTarget is JSON for an identity previously recorded by this
	// publication, used for idempotent verification/recovery.
	RecordedTarget string
	DownstreamRefs string
}

// Result is the observed outcome of an assignment. Only a successful result
// permits the control plane to mark the publication published.
type Result struct {
	PublicationID          string
	AttemptID              string
	ClaimToken             string
	Success                bool
	FailureStage           string
	FailureReason          string
	VerificationOutcome    string
	SourceIdentity         string
	StagingIdentity        string
	TargetIdentity         string
	PreviousTargetMetadata string
	NewTargetMetadata      string
	DownstreamRefs         string
}

// WorkSource supplies claimed assignments. A nil assignment with a nil error
// means there is currently no work.
type WorkSource interface {
	Next(ctx context.Context) (*Assignment, error)
}

// Checkpointer persists pre-rename staging identity. The in-process adapter
// writes it to the attempt; a future API adapter can expose the same step.
type Checkpointer interface {
	Checkpoint(ctx context.Context, assignment Assignment, stagingIdentity string) error
}

// ResultSink durably records an execution result. The control plane, not the
// worker, owns publication and run state.
type ResultSink interface {
	Submit(ctx context.Context, result Result) error
}

// Execute performs one assignment using metadata-only verification and
// staged file operations. It never touches the store.
func Execute(ctx context.Context, assignment Assignment, checkpointer Checkpointer) Result {
	res := Result{
		PublicationID:       assignment.PublicationID,
		AttemptID:           assignment.AttemptID,
		ClaimToken:          assignment.ClaimToken,
		DownstreamRefs:      assignment.DownstreamRefs,
		FailureStage:        "execute",
		VerificationOutcome: "unverified",
	}
	if err := ctx.Err(); err != nil {
		res.FailureReason = err.Error()
		return res
	}
	if assignment.SourcePath == "" {
		res.FailureStage = "source"
		res.FailureReason = "source artifact has no path"
		return res
	}
	if assignment.Target == "" {
		res.FailureStage = "configuration"
		res.FailureReason = "publication target is not resolved"
		return res
	}
	recorded, err := fileops.UnmarshalIdentity(assignment.RecordedTarget)
	if err != nil {
		res.FailureStage = "verify"
		res.FailureReason = "invalid recorded target identity: " + err.Error()
		return res
	}
	var recordedPtr *fileops.ObjectIdentity
	if assignment.RecordedTarget != "" {
		recordedPtr = &recorded
	}
	var cp func(string) error
	if checkpointer != nil {
		cp = func(identity string) error {
			return checkpointer.Checkpoint(ctx, assignment, identity)
		}
	}
	applyRes, err := fileops.Apply(fileops.ApplyRequest{
		Source:         assignment.SourcePath,
		Target:         assignment.Target,
		Mode:           assignment.Mode,
		OnExisting:     assignment.OnExisting,
		RecordedTarget: recordedPtr,
		Checkpoint:     cp,
	})
	if applyRes != nil {
		res.VerificationOutcome = applyRes.VerificationOutcome
		res.SourceIdentity = fileops.MarshalIdentity(applyRes.Source)
		res.StagingIdentity = fileops.MarshalIdentity(applyRes.Staging)
		res.TargetIdentity = fileops.MarshalIdentity(applyRes.Target)
		res.NewTargetMetadata = fileops.MarshalIdentity(applyRes.Target)
		if applyRes.PreviousTarget != nil {
			res.PreviousTargetMetadata = fileops.MarshalIdentity(*applyRes.PreviousTarget)
		}
	}
	if err != nil {
		res.Success = false
		res.FailureReason = err.Error()
		switch {
		case errors.Is(err, fileops.ErrTargetConflict), errors.Is(err, fileops.ErrTargetUnverified):
			res.FailureStage = "verify"
		case errors.Is(err, fileops.ErrSourceNotFound), errors.Is(err, fileops.ErrSourceUnstable), errors.Is(err, os.ErrNotExist):
			res.FailureStage = "source"
		case errors.Is(err, fileops.ErrCheckpoint):
			res.FailureStage = "checkpoint"
		default:
			res.FailureStage = "execute"
		}
		return res
	}
	res.Success = true
	res.FailureStage = ""
	res.FailureReason = ""
	return res
}
