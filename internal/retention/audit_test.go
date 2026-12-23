package retention_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gobobr/veriproc/internal/retention"
)

func TestAuditLoggerPreflight(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "nested", "logs")
	audit := retention.NewAuditLogger(logDir)
	if err := audit.Preflight(); err != nil {
		t.Fatalf("preflight writable log dir: %v", err)
	}
	info, err := os.Stat(filepath.Join(logDir, "retention.log"))
	if err != nil || info.IsDir() {
		t.Fatalf("preflight did not create retention.log: info=%v err=%v", info, err)
	}
	if err := retention.NewAuditLogger("").Preflight(); err != nil {
		t.Fatalf("empty log dir preflight: %v", err)
	}

	blockedDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockedDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := retention.NewAuditLogger(blockedDir).Preflight(); err == nil ||
		!strings.Contains(err.Error(), "audit log directory") ||
		!strings.Contains(err.Error(), "not writable") {
		t.Fatalf("blocked dir preflight error = %v", err)
	}

	dirAsLog := filepath.Join(t.TempDir(), "logs")
	if err := os.MkdirAll(filepath.Join(dirAsLog, "retention.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := retention.NewAuditLogger(dirAsLog).Preflight(); err == nil ||
		!strings.Contains(err.Error(), "audit log file") ||
		!strings.Contains(err.Error(), "not writable") {
		t.Fatalf("log-as-directory preflight error = %v", err)
	}

	if os.Geteuid() != 0 {
		readOnlyDir := filepath.Join(t.TempDir(), "readonly")
		if err := os.MkdirAll(readOnlyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(readOnlyDir, "retention.log")
		if err := os.WriteFile(logPath, nil, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := retention.NewAuditLogger(readOnlyDir).Preflight(); err == nil ||
			!strings.Contains(err.Error(), "audit log file") ||
			!strings.Contains(err.Error(), "not writable") {
			t.Fatalf("read-only log file preflight error = %v", err)
		}
	}
}
