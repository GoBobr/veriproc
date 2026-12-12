package fileops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestVerifyTarget_MetadataOnlyOutcomes(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")
	writeTestFile(t, src, "abcdef")
	writeTestFile(t, dst, "abcdeg")

	res, err := VerifyTarget(src, dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != VerificationUnverified {
		t.Fatalf("same-size independent files outcome = %q, want %q", res.Outcome, VerificationUnverified)
	}
	if readTestFile(t, dst) != "abcdeg" {
		t.Fatal("verify mutated target")
	}

	writeTestFile(t, dst, "abcdef-longer")
	res, err = VerifyTarget(src, dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != VerificationMismatch {
		t.Fatalf("different-size outcome = %q, want mismatch", res.Outcome)
	}

	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(src, dst); err != nil {
		t.Fatal(err)
	}
	res, err = VerifyTarget(src, dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != VerificationVerified {
		t.Fatalf("same-inode outcome = %q, want verified", res.Outcome)
	}
}

func TestApply_CheckpointBeforeRenameAndCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "archive", "dst.bin")
	writeTestFile(t, src, "payload")

	var stagedJSON string
	targetExistedAtCheckpoint := true
	res, err := Apply(ApplyRequest{
		Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingVerify,
		Checkpoint: func(identity string) error {
			stagedJSON = identity
			_, err := os.Stat(dst)
			targetExistedAtCheckpoint = err == nil
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if stagedJSON == "" {
		t.Fatal("checkpoint did not receive staging identity")
	}
	if targetExistedAtCheckpoint {
		t.Fatal("target existed before rename; checkpoint must precede target mutation")
	}
	if res.VerificationOutcome != VerificationVerified {
		t.Fatalf("outcome = %q", res.VerificationOutcome)
	}
	if got := readTestFile(t, dst); got != "payload" {
		t.Fatalf("target = %q", got)
	}
	// The recorded target identity verifies an independent source without
	// comparing content.
	recorded, err := UnmarshalIdentity(stagedJSON)
	if err != nil {
		t.Fatal(err)
	}
	vr, err := VerifyTarget(src, dst, &recorded)
	if err != nil {
		t.Fatal(err)
	}
	if vr.Outcome != VerificationVerifiedRecorded {
		t.Fatalf("recorded verification outcome = %q", vr.Outcome)
	}
}

func TestApply_VerifyConflictAndUnverifiedLeaveTarget(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")
	writeTestFile(t, src, "new")
	writeTestFile(t, dst, "old-and-longer")

	res, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingVerify})
	if !errors.Is(err, ErrTargetConflict) {
		t.Fatalf("error = %v, want ErrTargetConflict", err)
	}
	if res.VerificationOutcome != VerificationMismatch || readTestFile(t, dst) != "old-and-longer" {
		t.Fatalf("conflict mutated target: result=%+v", res)
	}

	writeTestFile(t, src, "new")
	writeTestFile(t, dst, "old")
	_, err = Apply(ApplyRequest{Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingVerify})
	if !errors.Is(err, ErrTargetUnverified) {
		t.Fatalf("error = %v, want ErrTargetUnverified", err)
	}
	if readTestFile(t, dst) != "old" {
		t.Fatal("unverified target was changed")
	}
}

func TestApply_OverwriteReplacesAndRecordsPrevious(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")
	writeTestFile(t, src, "new-content")
	writeTestFile(t, dst, "old-content")

	res, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingOverwrite})
	if err != nil {
		t.Fatal(err)
	}
	if readTestFile(t, dst) != "new-content" {
		t.Fatalf("target = %q", readTestFile(t, dst))
	}
	if res.PreviousTarget == nil || res.PreviousTarget.Size == 0 {
		t.Fatalf("previous target metadata missing: %+v", res.PreviousTarget)
	}
	if res.VerificationOutcome != VerificationVerified {
		t.Fatalf("outcome = %q", res.VerificationOutcome)
	}
}

func TestApply_SkipExistingDoesNotRequireSource(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "dst.bin")
	writeTestFile(t, dst, "keep-me")
	res, err := Apply(ApplyRequest{
		Source: filepath.Join(dir, "missing-source"), Target: dst,
		Mode: "copy", OnExisting: OnExistingSkip,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.VerificationOutcome != VerificationSkippedExisting {
		t.Fatalf("outcome = %q", res.VerificationOutcome)
	}
	if readTestFile(t, dst) != "keep-me" {
		t.Fatal("skip changed existing target")
	}
}

func TestApply_CheckpointFailureLeavesTargetUntouched(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")
	writeTestFile(t, src, "new")
	writeTestFile(t, dst, "old")

	injected := errors.New("checkpoint failed")
	_, err := Apply(ApplyRequest{
		Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingOverwrite,
		Checkpoint: func(string) error { return injected },
	})
	if !errors.Is(err, ErrCheckpoint) {
		t.Fatalf("error = %v, want ErrCheckpoint", err)
	}
	if readTestFile(t, dst) != "old" {
		t.Fatal("checkpoint failure changed target")
	}
	if _, err := os.Lstat(dst + ".part"); !os.IsNotExist(err) {
		t.Fatal("staging file was not cleaned up")
	}
}

func TestApply_SourceMutationDuringStagingFails(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")
	writeTestFile(t, src, "original")

	original := afterStageCopy
	afterStageCopy = func() {
		_ = os.WriteFile(src, []byte("mutated-while-copying"), 0o644)
	}
	t.Cleanup(func() { afterStageCopy = original })

	_, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingVerify})
	if !errors.Is(err, ErrSourceUnstable) {
		t.Fatalf("error = %v, want ErrSourceUnstable", err)
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatal("unstable source produced a target")
	}
	if _, err := os.Lstat(dst + ".part"); !os.IsNotExist(err) {
		t.Fatal("unstable source left staging data")
	}
}

func TestApply_MoveAndLinkModes(t *testing.T) {
	t.Run("move", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src.bin")
		dst := filepath.Join(dir, "dst.bin")
		writeTestFile(t, src, "payload")
		if _, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "move", OnExisting: OnExistingVerify}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(src); !os.IsNotExist(err) {
			t.Fatal("move did not consume source")
		}
		if readTestFile(t, dst) != "payload" {
			t.Fatal("move target content mismatch")
		}
	})
	t.Run("hardlink", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src.bin")
		dst := filepath.Join(dir, "dst.bin")
		writeTestFile(t, src, "payload")
		if _, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "hardlink", OnExisting: OnExistingVerify}); err != nil {
			t.Fatal(err)
		}
		si, _ := os.Stat(src)
		di, _ := os.Stat(dst)
		if !os.SameFile(si, di) {
			t.Fatal("hardlink target is not the source inode")
		}
	})
	t.Run("symlink", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src.bin")
		dst := filepath.Join(dir, "dst.bin")
		writeTestFile(t, src, "payload")
		if _, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "symlink", OnExisting: OnExistingVerify}); err != nil {
			t.Fatal(err)
		}
		link, err := os.Readlink(dst)
		if err != nil || link != src {
			t.Fatalf("symlink = %q, err %v", link, err)
		}
		vr, err := VerifyTarget(src, dst, nil)
		if err != nil || vr.Outcome != VerificationVerified {
			t.Fatalf("verify symlink = %+v, %v", vr, err)
		}
	})
}

func TestApply_MoveRetryUsesRecordedTargetAfterSourceConsumed(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")
	writeTestFile(t, src, "payload")
	res, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "move", OnExisting: OnExistingVerify})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("source still exists after move")
	}
	retry, err := Apply(ApplyRequest{
		Source: src, Target: dst, Mode: "move", OnExisting: OnExistingVerify,
		RecordedTarget: &res.Staging,
	})
	if err != nil {
		t.Fatalf("move retry: %v", err)
	}
	if retry.VerificationOutcome != VerificationVerifiedRecorded {
		t.Fatalf("retry outcome = %q", retry.VerificationOutcome)
	}
	if _, err := Apply(ApplyRequest{
		Source: src, Target: filepath.Join(dir, "missing-target"), Mode: "move",
		OnExisting: OnExistingVerify, RecordedTarget: &res.Staging,
	}); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("missing target/source error = %v, want ErrSourceNotFound", err)
	}
}

func TestApply_DirectoryCopyAndOverwrite(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	writeTestFile(t, filepath.Join(src, "data.nc"), "v2")
	writeTestFile(t, filepath.Join(src, "nested", "x.txt"), "x")
	if err := os.Symlink("data.nc", filepath.Join(src, "latest")); err != nil {
		t.Fatal(err)
	}
	var recordedJSON string
	if _, err := Apply(ApplyRequest{
		Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingVerify,
		Checkpoint: func(identity string) error { recordedJSON = identity; return nil },
	}); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, filepath.Join(dst, "data.nc")); got != "v2" {
		t.Fatalf("copied data = %q", got)
	}
	if link, _ := os.Readlink(filepath.Join(dst, "latest")); link != "data.nc" {
		t.Fatalf("copied symlink = %q", link)
	}
	recorded, err := UnmarshalIdentity(recordedJSON)
	if err != nil {
		t.Fatal(err)
	}
	vr, err := VerifyTarget(src, dst, &recorded)
	if err != nil || vr.Outcome != VerificationVerifiedRecorded {
		t.Fatalf("recorded directory verification = %+v, %v", vr, err)
	}
	foreign := filepath.Join(dir, "foreign")
	writeTestFile(t, filepath.Join(foreign, "other.txt"), "foreign")
	if _, err := Apply(ApplyRequest{Source: src, Target: foreign, Mode: "copy", OnExisting: OnExistingVerify}); !errors.Is(err, ErrTargetConflict) {
		t.Fatalf("foreign directory verify error = %v, want ErrTargetConflict", err)
	}

	writeTestFile(t, filepath.Join(dst, "stale.txt"), "stale")
	writeTestFile(t, filepath.Join(src, "data.nc"), "v3")
	res, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingOverwrite})
	if err != nil {
		t.Fatal(err)
	}
	if res.PreviousTarget == nil || res.PreviousTarget.Kind != ObjectKindDirectory {
		t.Fatalf("previous target = %+v", res.PreviousTarget)
	}
	if _, err := os.Stat(filepath.Join(dst, "stale.txt")); !os.IsNotExist(err) {
		t.Fatal("directory overwrite preserved stale child")
	}
	if got := readTestFile(t, filepath.Join(dst, "data.nc")); got != "v3" {
		t.Fatalf("overwritten data = %q", got)
	}
}

func TestApply_DirectoryOverwriteRollsBackOnRenameFailure(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	writeTestFile(t, filepath.Join(src, "data.txt"), "new")
	writeTestFile(t, filepath.Join(dst, "data.txt"), "old")

	original := renamePath
	renamePath = func(oldPath, newPath string) error {
		if strings.HasSuffix(oldPath, ".part") && filepath.Clean(newPath) == filepath.Clean(dst) {
			return errors.New("injected rename failure")
		}
		return original(oldPath, newPath)
	}
	t.Cleanup(func() { renamePath = original })

	_, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingOverwrite})
	if err == nil || !strings.Contains(err.Error(), "injected rename failure") {
		t.Fatalf("error = %v", err)
	}
	if got := readTestFile(t, filepath.Join(dst, "data.txt")); got != "old" {
		t.Fatalf("rollback did not restore target: %q", got)
	}
}

func TestApply_SkipAbsentPublishesNormally(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dst := filepath.Join(dir, "archive", "dst.txt")
	if err := os.WriteFile(src, []byte("new payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Apply(ApplyRequest{Source: src, Target: dst, Mode: "copy", OnExisting: OnExistingSkip})
	if err != nil {
		t.Fatalf("skip with absent target: %v", err)
	}
	if !res.TargetExisted && res.VerificationOutcome != VerificationVerified {
		t.Fatalf("result = %#v", res)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "new payload" {
		t.Fatalf("published = %q err=%v", b, err)
	}
}
