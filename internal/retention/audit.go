package retention

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// AuditLogger appends retention audit lines to <log_dir>/retention.log.
// An empty log directory means stdout/daemon logging only.
type AuditLogger struct {
	dir string
	mu  sync.Mutex
}

// NewAuditLogger creates an audit logger for logDir. An empty logDir disables
// file logging.
func NewAuditLogger(logDir string) *AuditLogger {
	return &AuditLogger{dir: logDir}
}

// Dir returns the configured log directory.
func (a *AuditLogger) Dir() string {
	if a == nil {
		return ""
	}
	return a.dir
}

// Preflight verifies that the configured audit log directory and retention.log
// file are writable. It creates the directory and an empty log file when absent.
func (a *AuditLogger) Preflight() error {
	if a == nil || a.dir == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.MkdirAll(a.dir, 0o755); err != nil {
		return fmt.Errorf("audit log directory %q is not writable: %w", a.dir, err)
	}
	path := filepath.Join(a.dir, "retention.log")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("audit log file %q is not writable: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("audit log file %q is not writable: %w", path, err)
	}
	return nil
}

// Write appends one line to retention.log. It is best-effort from the caller's
// perspective: errors are returned for reporting but never trigger rollback.
func (a *AuditLogger) Write(line string) error {
	if a == nil || a.dir == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.MkdirAll(a.dir, 0o755); err != nil {
		return fmt.Errorf("retention.log: create log dir %q: %w", a.dir, err)
	}
	path := filepath.Join(a.dir, "retention.log")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("retention.log: open %q: %w", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		return fmt.Errorf("retention.log: append %q: %w", path, err)
	}
	return nil
}
