package publication_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gobobr/veriproc/internal/fileops"
	"github.com/gobobr/veriproc/internal/publication"
)

type checkpointFunc func(ctx context.Context, assignment publication.Assignment, stagingIdentity string) error

func (f checkpointFunc) Checkpoint(ctx context.Context, assignment publication.Assignment, stagingIdentity string) error {
	return f(ctx, assignment, stagingIdentity)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExecute_AssignmentAndCheckpoint(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	target := filepath.Join(dir, "archive", "target.bin")
	writeFile(t, src, "payload")
	var checkpointed string
	targetExisted := true
	res := publication.Execute(context.Background(), publication.Assignment{
		PublicationID: "pub-1", AttemptID: "attempt-1", ClaimToken: "token-1",
		SourcePath: src, Target: target, TargetPath: "target.bin",
		Mode: "copy", OnExisting: "verify",
	}, checkpointFunc(func(_ context.Context, a publication.Assignment, identity string) error {
		checkpointed = identity
		_, err := os.Stat(target)
		targetExisted = err == nil
		return nil
	}))
	if !res.Success {
		t.Fatalf("result = %+v", res)
	}
	if res.VerificationOutcome != fileops.VerificationVerified || res.TargetIdentity == "" {
		t.Fatalf("result = %+v", res)
	}
	if checkpointed == "" || targetExisted {
		t.Fatalf("checkpoint = %q, targetExisted=%v", checkpointed, targetExisted)
	}
	if b, _ := os.ReadFile(target); string(b) != "payload" {
		t.Fatalf("target contents = %q", b)
	}
}

func TestExecute_Outcomes(t *testing.T) {
	ctx := context.Background()
	t.Run("checkpoint failure", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src")
		dst := filepath.Join(dir, "dst")
		writeFile(t, src, "new")
		res := publication.Execute(ctx, publication.Assignment{
			SourcePath: src, Target: dst, Mode: "copy", OnExisting: "overwrite",
		}, checkpointFunc(func(context.Context, publication.Assignment, string) error {
			return errors.New("stop")
		}))
		if res.Success || res.FailureStage != "checkpoint" {
			t.Fatalf("result = %+v", res)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatal("checkpoint failure created target")
		}
	})

	t.Run("verify conflict", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src")
		dst := filepath.Join(dir, "dst")
		writeFile(t, src, "new")
		writeFile(t, dst, "old-and-longer")
		res := publication.Execute(ctx, publication.Assignment{
			SourcePath: src, Target: dst, Mode: "copy", OnExisting: "verify",
		}, nil)
		if res.Success || res.FailureStage != "verify" || res.VerificationOutcome != fileops.VerificationMismatch {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("skip without source", func(t *testing.T) {
		dir := t.TempDir()
		dst := filepath.Join(dir, "dst")
		writeFile(t, dst, "keep")
		res := publication.Execute(ctx, publication.Assignment{
			SourcePath: filepath.Join(dir, "missing"), Target: dst, Mode: "copy", OnExisting: "skip",
		}, nil)
		if !res.Success || res.VerificationOutcome != fileops.VerificationSkippedExisting {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("missing source", func(t *testing.T) {
		dir := t.TempDir()
		res := publication.Execute(ctx, publication.Assignment{
			SourcePath: filepath.Join(dir, "missing"), Target: filepath.Join(dir, "dst"),
			Mode: "copy", OnExisting: "verify",
		}, nil)
		if res.Success || res.FailureStage != "source" {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("move retry after source consumed", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src")
		dst := filepath.Join(dir, "dst")
		writeFile(t, src, "payload")
		first := publication.Execute(ctx, publication.Assignment{
			SourcePath: src, Target: dst, Mode: "move", OnExisting: "verify",
		}, nil)
		if !first.Success {
			t.Fatalf("first move = %+v", first)
		}
		retry := publication.Execute(ctx, publication.Assignment{
			SourcePath: src, Target: dst, Mode: "move", OnExisting: "verify",
			RecordedTarget: first.StagingIdentity,
		}, nil)
		if !retry.Success || retry.VerificationOutcome != fileops.VerificationVerifiedRecorded {
			t.Fatalf("retry = %+v", retry)
		}
	})
}

func TestPackageHasNoControlPlaneDependencies(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", "{{join .Imports \"\\n\"}}", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	imports := string(out)
	for _, forbidden := range []string{"/internal/store", "/internal/runs", "/internal/httpapi"} {
		if strings.Contains(imports, forbidden) {
			t.Fatalf("publication imports forbidden control-plane package %s:\n%s", forbidden, imports)
		}
	}
}
