package fileops

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Existing-target policies (mirrors station/persistence values without
// importing control-plane packages).
const (
	OnExistingVerify    = "verify"
	OnExistingOverwrite = "overwrite"
	OnExistingSkip      = "skip"
)

// Test hooks (nil in production) make failure windows deterministic.
var (
	renamePath     = os.Rename
	afterStageCopy func()
)

var (
	// ErrTargetConflict indicates verify found a different existing target.
	ErrTargetConflict = errors.New("fileops: existing target differs")
	// ErrTargetUnverified indicates independent same-size objects cannot be
	// proven equal with metadata alone.
	ErrTargetUnverified = errors.New("fileops: existing target cannot be verified from metadata")
	// ErrSourceUnstable indicates the source changed during staging.
	ErrSourceUnstable = errors.New("fileops: source changed while being published")
	// ErrCheckpoint indicates the durable pre-rename checkpoint failed.
	ErrCheckpoint = errors.New("fileops: publication checkpoint failed")
)

// ApplyRequest describes one publication operation.
type ApplyRequest struct {
	Source         string
	Target         string
	Mode           string
	OnExisting     string
	RecordedTarget *ObjectIdentity // identity recorded by the same publication
	// Checkpoint is called with the identity that the target must have after
	// rename. A failure aborts before any target mutation.
	Checkpoint func(identityJSON string) error
}

// ApplyResult describes the observed outcome. VerificationOutcome is one of
// verified, verified_recorded, mismatch, unverified, skipped_existing.
type ApplyResult struct {
	VerificationOutcome string          `json:"verification_outcome"`
	Source              ObjectIdentity  `json:"source"`
	Staging             ObjectIdentity  `json:"staging"`
	Target              ObjectIdentity  `json:"target"`
	PreviousTarget      *ObjectIdentity `json:"previous_target,omitempty"`
	TargetExisted       bool            `json:"target_existed"`
}

// Apply executes one publication with an explicit existing-target policy.
func Apply(req ApplyRequest) (*ApplyResult, error) {
	if req.Mode == "" {
		req.Mode = "copy"
	}
	if req.OnExisting == "" {
		req.OnExisting = OnExistingVerify
	}
	switch req.OnExisting {
	case OnExistingVerify, OnExistingOverwrite, OnExistingSkip:
	default:
		return nil, fmt.Errorf("unsupported on_existing policy %q", req.OnExisting)
	}
	switch req.Mode {
	case "copy", "move", "symlink", "hardlink":
	default:
		return nil, fmt.Errorf("unsupported publication mode %q", req.Mode)
	}
	if req.Source == "" || req.Target == "" {
		return nil, errors.New("fileops: source and target are required")
	}
	if samePath(req.Source, req.Target) {
		if req.OnExisting == OnExistingOverwrite {
			return nil, errors.New("fileops: source and target are the same path")
		}
		// Verify/skip on the same path is naturally idempotent.
	}
	if err := os.MkdirAll(filepath.Dir(req.Target), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir target: %w", err)
	}

	targetID, err := Inspect(req.Target)
	targetExists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("inspect target: %w", err)
	}
	res := &ApplyResult{TargetExisted: targetExists}
	if targetExists {
		res.PreviousTarget = &targetID
	}

	// Skip is deliberately before source inspection: an existing target can be
	// preserved even if the producing working root has since disappeared.
	if targetExists && req.OnExisting == OnExistingSkip {
		res.VerificationOutcome = VerificationSkippedExisting
		res.Target = targetID
		return res, nil
	}
	// A successful move consumes the source. On a later retry the source is
	// legitimately absent; accept the already-recorded target identity rather
	// than re-validating the missing working-root file.
	if req.Mode == "move" && req.RecordedTarget != nil {
		if _, statErr := os.Stat(req.Source); os.IsNotExist(statErr) {
			if targetExists && SameIdentity(targetID, *req.RecordedTarget) {
				res.Target = targetID
				res.VerificationOutcome = VerificationVerifiedRecorded
				return res, nil
			}
			return res, ErrSourceNotFound
		}
	}
	if targetExists && req.OnExisting == OnExistingVerify {
		vr, verr := VerifyTarget(req.Source, req.Target, req.RecordedTarget)
		res.Source = vr.Source
		res.Target = vr.Target
		res.VerificationOutcome = vr.Outcome
		if verr != nil && !errors.Is(verr, ErrTargetNotFound) {
			return res, verr
		}
		switch vr.Outcome {
		case VerificationVerified, VerificationVerifiedRecorded:
			return res, nil
		case VerificationMismatch:
			return res, ErrTargetConflict
		case VerificationUnverified:
			return res, ErrTargetUnverified
		}
	}

	src, err := Inspect(req.Source)
	if err != nil {
		if os.IsNotExist(err) {
			return res, ErrSourceNotFound
		}
		return res, fmt.Errorf("inspect source: %w", err)
	}
	res.Source = src

	var staged ObjectIdentity
	switch req.Mode {
	case "copy":
		staged, err = stageCopy(req.Source, req.Target, src, req.Checkpoint)
	case "move":
		staged, err = stageMove(req.Source, req.Target, src, req.Checkpoint)
	case "symlink":
		staged, err = stageSymlink(req.Source, req.Target, req.Checkpoint)
	case "hardlink":
		staged, err = stageHardlink(req.Source, req.Target, req.Checkpoint)
	}
	if err != nil {
		return res, err
	}
	res.Staging = staged

	// A same-filesystem move may already have renamed the source directly.
	// Other modes (and directory/cross-filesystem moves) leave a staged path
	// that must be moved into place.
	pendingReplace := true
	if req.Mode == "move" {
		if _, statErr := os.Lstat(req.Source); os.IsNotExist(statErr) {
			pendingReplace = false
		}
	}
	if pendingReplace {
		if err := replacePath(stagedPathFor(req.Target), req.Target, targetExists); err != nil {
			return res, err
		}
	}
	actual, ok, err := VerifyIdentity(req.Target, staged)
	res.Target = actual
	if err != nil {
		return res, fmt.Errorf("verify target postcondition: %w", err)
	}
	if !ok {
		return res, fmt.Errorf("target postcondition mismatch after publication")
	}
	// A cross-filesystem/directory move leaves the source in place until the
	// staged target is durable at its final path.
	if req.Mode == "move" && pendingReplace {
		if _, statErr := os.Lstat(req.Source); statErr == nil {
			if err := os.RemoveAll(req.Source); err != nil {
				return res, fmt.Errorf("remove moved source: %w", err)
			}
		}
	}
	res.VerificationOutcome = VerificationVerified
	return res, nil
}

func samePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil && errB == nil {
		return filepath.Clean(absA) == filepath.Clean(absB)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func stagedPathFor(target string) string { return target + ".part" }
func backupPathFor(target string) string { return target + ".old" }

func stageCopy(src, dst string, srcID ObjectIdentity, checkpoint func(string) error) (ObjectIdentity, error) {
	tmp := stagedPathFor(dst)
	if srcID.Kind == ObjectKindDirectory {
		if err := os.RemoveAll(tmp); err != nil {
			return ObjectIdentity{}, err
		}
		if err := copyDir(src, tmp); err != nil {
			_ = os.RemoveAll(tmp)
			return ObjectIdentity{}, err
		}
	} else {
		in, err := os.Open(src)
		if err != nil {
			return ObjectIdentity{}, fmt.Errorf("open source: %w", err)
		}
		defer in.Close()
		_ = os.Remove(tmp)
		out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(srcID.Mode).Perm())
		if err != nil {
			return ObjectIdentity{}, fmt.Errorf("create staging: %w", err)
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			_ = os.Remove(tmp)
			return ObjectIdentity{}, fmt.Errorf("copy: %w", err)
		}
		if err := out.Close(); err != nil {
			_ = os.Remove(tmp)
			return ObjectIdentity{}, err
		}
	}
	if afterStageCopy != nil {
		afterStageCopy()
	}
	after, err := Inspect(src)
	if err != nil {
		_ = os.RemoveAll(tmp)
		return ObjectIdentity{}, err
	}
	if !sameStableIdentity(srcID, after) {
		_ = os.RemoveAll(tmp)
		return ObjectIdentity{}, ErrSourceUnstable
	}
	staged, err := Inspect(tmp)
	if err != nil {
		_ = os.RemoveAll(tmp)
		return ObjectIdentity{}, err
	}
	if err := callCheckpoint(checkpoint, staged); err != nil {
		_ = os.RemoveAll(tmp)
		return ObjectIdentity{}, err
	}
	return staged, nil
}

func stageMove(src, dst string, srcID ObjectIdentity, checkpoint func(string) error) (ObjectIdentity, error) {
	targetID, targetErr := os.Lstat(dst)
	targetExists := targetErr == nil
	// Direct same-filesystem rename for non-directory replacement. A directory
	// target/source uses the staging/swap path so rollback remains possible.
	if srcID.Kind != ObjectKindDirectory && !(targetExists && targetID.IsDir()) {
		if err := callCheckpoint(checkpoint, srcID); err != nil {
			return ObjectIdentity{}, err
		}
		if err := os.Rename(src, dst); err == nil {
			return srcID, nil
		}
	}
	staged, err := stageCopy(src, dst, srcID, checkpoint)
	if err != nil {
		return ObjectIdentity{}, err
	}
	return staged, nil
}

func stageSymlink(src, dst string, checkpoint func(string) error) (ObjectIdentity, error) {
	tmp := stagedPathFor(dst)
	_ = os.Remove(tmp)
	if err := os.Symlink(src, tmp); err != nil {
		return ObjectIdentity{}, fmt.Errorf("symlink target: %w", err)
	}
	staged, err := Inspect(tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return ObjectIdentity{}, err
	}
	if err := callCheckpoint(checkpoint, staged); err != nil {
		_ = os.Remove(tmp)
		return ObjectIdentity{}, err
	}
	return staged, nil
}

func stageHardlink(src, dst string, checkpoint func(string) error) (ObjectIdentity, error) {
	info, err := os.Stat(src)
	if err != nil {
		return ObjectIdentity{}, err
	}
	if info.IsDir() {
		return ObjectIdentity{}, errors.New("hardlink publication is not supported for directories")
	}
	tmp := stagedPathFor(dst)
	_ = os.Remove(tmp)
	if err := os.Link(src, tmp); err != nil {
		return ObjectIdentity{}, fmt.Errorf("hardlink target: %w", err)
	}
	staged, err := Inspect(tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return ObjectIdentity{}, err
	}
	if err := callCheckpoint(checkpoint, staged); err != nil {
		_ = os.Remove(tmp)
		return ObjectIdentity{}, err
	}
	return staged, nil
}

func callCheckpoint(checkpoint func(string) error, id ObjectIdentity) error {
	if checkpoint == nil {
		return nil
	}
	if err := checkpoint(MarshalIdentity(id)); err != nil {
		return fmt.Errorf("%w: %v", ErrCheckpoint, err)
	}
	return nil
}

func sameStableIdentity(a, b ObjectIdentity) bool {
	return a.Kind == b.Kind && a.Size == b.Size && a.Device == b.Device &&
		a.Inode == b.Inode && a.ModTime == b.ModTime
}

// replacePath moves the staged path into place. Directory replacements use a
// backup/rename swap with rollback; file replacements use a single rename.
func replacePath(staged, target string, targetExists bool) error {
	if !targetExists {
		return os.Rename(staged, target)
	}
	stagedInfo, err := os.Lstat(staged)
	if err != nil {
		return err
	}
	targetInfo, err := os.Lstat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return os.Rename(staged, target)
		}
		return err
	}
	if stagedInfo.IsDir() || targetInfo.IsDir() {
		backup := backupPathFor(target)
		_ = os.RemoveAll(backup)
		if err := os.Rename(target, backup); err != nil {
			return fmt.Errorf("backup target: %w", err)
		}
		if err := renamePath(staged, target); err != nil {
			_ = os.Rename(backup, target)
			return fmt.Errorf("replace target: %w", err)
		}
		_ = os.RemoveAll(backup)
		return nil
	}
	return os.Rename(staged, target)
}

// Ensure the io/fs import remains available for future directory helpers.
var _ fs.FileMode
var _ = time.Time{}
