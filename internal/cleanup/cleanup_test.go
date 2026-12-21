package cleanup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestExecuteRemovesAndHandlesMissing(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "run-1")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{filepath.Clean(root): true}
	res := Execute(context.Background(), Assignment{IntentID: "i1", AttemptID: "a1", Root: root, Path: "run-1"}, allowed)
	if !res.Success || res.Outcome != "removed" {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target still exists: %v", err)
	}
	res = Execute(context.Background(), Assignment{IntentID: "i1", AttemptID: "a2", Root: root, Path: "run-1"}, allowed)
	if !res.Success || res.Outcome != "already_absent" {
		t.Fatalf("missing retry result = %+v", res)
	}
}

func TestExecuteRejectsEscapingPathsAndSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	allowed := map[string]bool{filepath.Clean(root): true}
	res := Execute(context.Background(), Assignment{Root: root, Path: "../outside"}, allowed)
	if res.Success || res.FailureStage != "containment" {
		t.Fatalf("escape result = %+v", res)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	res = Execute(context.Background(), Assignment{Root: root, Path: "link/victim"}, allowed)
	if res.Success || res.FailureStage != "containment" {
		t.Fatalf("symlink escape result = %+v", res)
	}
	res = Execute(context.Background(), Assignment{Root: root, Path: "link"}, allowed)
	if res.Success {
		t.Fatalf("expected symlink itself to be rejected when target escapes root: %+v", res)
	}
}
