// Package cleanup defines the transport-neutral filesystem cleanup worker
// boundary. Policy code creates durable cleanup intents; a WorkSource claims
// them as Assignments and a ResultSink persists worker Results.
package cleanup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

// Assignment is one claimed cleanup intent ready for execution.
type Assignment struct {
	IntentID   string
	AttemptID  string
	ClaimToken string
	Kind       string
	StationID  string
	ArchiveID  string
	TaskID     string
	RunID      string
	Root       string // configured absolute root containing the target
	Path       string // target path relative to Root (never absolute/escaping)
}

// Result is the observed outcome of an assignment.
type Result struct {
	IntentID      string
	AttemptID     string
	ClaimToken    string
	Success       bool
	FailureStage  string
	FailureReason string
	Outcome       string
}

// WorkSource supplies claimed assignments. A nil assignment with a nil error
// means there is currently no work.
type WorkSource interface {
	Next(ctx context.Context) (*Assignment, error)
}

// ResultSink durably records an execution result.
type ResultSink interface {
	Submit(ctx context.Context, result Result) error
}

// Config configures the local cleanup worker service.
type Config struct {
	WorkSource WorkSource
	ResultSink ResultSink
	// AllowedRoots bounds every assignment root. Relative entries are resolved
	// against the process working directory at construction time.
	AllowedRoots []string
	Workers      int
	Interval     time.Duration
	Logger       zerolog.Logger
}

// Service executes cleanup assignments through a bounded worker pool.
type Service struct {
	source       WorkSource
	sink         ResultSink
	allowedRoots map[string]bool
	workers      int
	interval     time.Duration
	log          zerolog.Logger
}

// New constructs a cleanup worker Service.
func New(cfg Config) *Service {
	workers := cfg.Workers
	if workers <= 0 {
		workers = 1
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = time.Second
	}
	allowed := map[string]bool{}
	for _, r := range cfg.AllowedRoots {
		if strings.TrimSpace(r) == "" {
			continue
		}
		if abs, err := filepath.Abs(r); err == nil {
			allowed[filepath.Clean(abs)] = true
		}
		allowed[filepath.Clean(r)] = true
	}
	return &Service{
		source:       cfg.WorkSource,
		sink:         cfg.ResultSink,
		allowedRoots: allowed,
		workers:      workers,
		interval:     interval,
		log:          cfg.Logger,
	}
}

// Run blocks until ctx is cancelled, processing assignments through the
// bounded worker pool.
func (s *Service) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for i := 0; i < s.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.workerLoop(ctx)
		}()
	}
	<-ctx.Done()
	wg.Wait()
	return ctx.Err()
}

func (s *Service) workerLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		assignment, err := s.next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.log.Warn().Err(err).Msg("cleanup work source failed")
			s.wait(ctx)
			continue
		}
		if assignment == nil {
			s.wait(ctx)
			continue
		}
		if !s.executeAssignment(ctx, *assignment) {
			s.wait(ctx)
		}
	}
}

func (s *Service) wait(ctx context.Context) {
	t := time.NewTimer(s.interval)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// Tick drains currently available assignments sequentially and returns the
// number processed.
func (s *Service) Tick(ctx context.Context) (int, error) {
	processed := 0
	for {
		if err := ctx.Err(); err != nil {
			return processed, err
		}
		assignment, err := s.next(ctx)
		if err != nil {
			return processed, err
		}
		if assignment == nil {
			return processed, nil
		}
		if !s.executeAssignment(ctx, *assignment) {
			processed++
			return processed, nil
		}
		processed++
	}
}

func (s *Service) next(ctx context.Context) (*Assignment, error) {
	if s.source == nil {
		return nil, nil
	}
	return s.source.Next(ctx)
}

func (s *Service) executeAssignment(ctx context.Context, assignment Assignment) bool {
	result := Execute(ctx, assignment, s.allowedRoots)
	if s.sink != nil {
		if err := s.sink.Submit(ctx, result); err != nil {
			s.log.Warn().Err(err).
				Str("intent_id", result.IntentID).
				Str("attempt_id", result.AttemptID).
				Msg("cleanup result submission failed")
		}
	}
	return result.Success
}

// Execute validates and performs one local cleanup assignment without
// touching any store. Missing targets succeed idempotently.
func Execute(ctx context.Context, a Assignment, allowedRoots map[string]bool) Result {
	res := Result{
		IntentID:     a.IntentID,
		AttemptID:    a.AttemptID,
		ClaimToken:   a.ClaimToken,
		FailureStage: "execute",
	}
	if err := ctx.Err(); err != nil {
		res.FailureReason = err.Error()
		return res
	}
	if a.Root == "" {
		res.FailureStage = "configuration"
		res.FailureReason = "cleanup root is not resolved"
		return res
	}
	root, err := filepath.Abs(a.Root)
	if err != nil {
		res.FailureStage = "configuration"
		res.FailureReason = err.Error()
		return res
	}
	root = filepath.Clean(root)
	if len(allowedRoots) > 0 && !allowedRoots[root] && !allowedRoots[filepath.Clean(a.Root)] {
		res.FailureStage = "containment"
		res.FailureReason = fmt.Sprintf("cleanup root %q is not an allowed root", a.Root)
		return res
	}
	if strings.TrimSpace(a.Path) == "" {
		res.FailureStage = "configuration"
		res.FailureReason = "cleanup target path is empty"
		return res
	}
	rel := filepath.Clean(filepath.FromSlash(a.Path))
	if filepath.IsAbs(rel) || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		res.FailureStage = "containment"
		res.FailureReason = fmt.Sprintf("cleanup path %q escapes allowed root", a.Path)
		return res
	}
	target := filepath.Join(root, rel)
	check, err := filepath.Rel(root, target)
	if err != nil || check == "." || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		res.FailureStage = "containment"
		res.FailureReason = fmt.Sprintf("cleanup path %q escapes allowed root", a.Path)
		return res
	}

	// Reject symlink traversal that leaves the allowed root before removing
	// anything. A non-existent component means the target is already absent.
	current := root
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, lerr := os.Lstat(current)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				res.Success = true
				res.FailureStage = ""
				res.Outcome = "already_absent"
				return res
			}
			res.FailureReason = lerr.Error()
			return res
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, rerr := filepath.EvalSymlinks(current)
			if rerr != nil {
				res.FailureStage = "containment"
				res.FailureReason = rerr.Error()
				return res
			}
			inside, ierr := pathWithinRoot(root, resolved)
			if ierr != nil || !inside {
				res.FailureStage = "containment"
				res.FailureReason = fmt.Sprintf("symlink %q escapes allowed root", current)
				return res
			}
			// If this is the final component and it resolves inside the root,
			// removing the link itself is safe; keep walking no further.
			if i == len(parts)-1 {
				break
			}
		}
	}

	if err := os.RemoveAll(target); err != nil {
		res.FailureReason = err.Error()
		return res
	}
	res.Success = true
	res.FailureStage = ""
	res.Outcome = "removed"
	return res
}

func pathWithinRoot(root, candidate string) (bool, error) {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false, err
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))), nil
}
