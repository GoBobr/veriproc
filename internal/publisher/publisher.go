// Package publisher implements a bounded, store-independent publication
// worker. Control-plane state (claims, attempts, run lifecycle) is supplied
// through narrow interfaces and is owned by the caller.
package publisher

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/publication"
)

// Config configures a Service.
type Config struct {
	// Archives maps archive IDs from publication records to local roots.
	Archives map[string]string
	// ArchiveBase is a legacy single-root fallback when Archives has no entry.
	ArchiveBase  string
	Workers      int
	Clock        func() time.Time
	Logger       zerolog.Logger
	Interval     time.Duration
	BatchSize    int // retained for compatibility; worker sources control claims
	WorkSource   publication.WorkSource
	ResultSink   publication.ResultSink
	Checkpointer publication.Checkpointer
}

// Service executes publication assignments. It never accesses the store.
type Service struct {
	archives    map[string]string
	archiveBase string
	clock       func() time.Time
	log         zerolog.Logger
	interval    time.Duration
	workers     int
	source      publication.WorkSource
	sink        publication.ResultSink
	checkpoint  publication.Checkpointer
}

// New constructs a Service.
func New(cfg Config) *Service {
	if cfg.Clock == nil {
		cfg.Clock = func() time.Time { return time.Now().UTC() }
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 5 * time.Second
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 1
	}
	archives := make(map[string]string, len(cfg.Archives))
	for id, root := range cfg.Archives {
		archives[id] = root
	}
	return &Service{
		archives:    archives,
		archiveBase: cfg.ArchiveBase,
		clock:       cfg.Clock,
		log:         cfg.Logger,
		interval:    cfg.Interval,
		workers:     cfg.Workers,
		source:      cfg.WorkSource,
		sink:        cfg.ResultSink,
		checkpoint:  cfg.Checkpointer,
	}
}

// Run blocks until ctx is cancelled, processing assignments through a bounded
// worker pool. No byte-copy operation runs on the control-plane dispatcher.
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
			s.log.Warn().Err(err).Msg("publication work source failed")
			s.wait(ctx)
			continue
		}
		if assignment == nil {
			s.wait(ctx)
			continue
		}
		s.executeAssignment(ctx, *assignment)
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
// number processed. It is useful for embedders/tests that do not run Run.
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
		s.executeAssignment(ctx, *assignment)
		processed++
	}
}

func (s *Service) next(ctx context.Context) (*publication.Assignment, error) {
	if s.source == nil {
		return nil, nil
	}
	return s.source.Next(ctx)
}

func (s *Service) executeAssignment(ctx context.Context, assignment publication.Assignment) {
	target, err := s.resolveTarget(assignment.ArchiveID, assignment.TargetPath)
	if err != nil {
		s.submit(ctx, publication.Result{
			PublicationID:       assignment.PublicationID,
			AttemptID:           assignment.AttemptID,
			ClaimToken:          assignment.ClaimToken,
			Success:             false,
			FailureStage:        "configuration",
			FailureReason:       err.Error(),
			VerificationOutcome: "unverified",
			DownstreamRefs:      assignment.DownstreamRefs,
		})
		return
	}
	assignment.Target = target
	result := publication.Execute(ctx, assignment, s.checkpoint)
	s.submit(ctx, result)
}

func (s *Service) submit(ctx context.Context, result publication.Result) {
	if s.sink == nil {
		return
	}
	if err := s.sink.Submit(ctx, result); err != nil {
		s.log.Warn().Err(err).
			Str("publication_id", result.PublicationID).
			Str("attempt_id", result.AttemptID).
			Msg("publication result submission failed")
	}
}

func (s *Service) resolveTarget(archiveID, targetPath string) (string, error) {
	root := s.archives[archiveID]
	if root == "" {
		root = s.archiveBase
	}
	if root == "" {
		return "", fmt.Errorf("no archive root configured for archive %q", archiveID)
	}
	if targetPath == "" {
		return "", errors.New("publication target path is empty")
	}
	rel := filepath.Clean(filepath.FromSlash(targetPath))
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("publication target path %q escapes archive root", targetPath)
	}
	target := filepath.Join(root, rel)
	check, err := filepath.Rel(root, target)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("publication target path %q escapes archive root", targetPath)
	}
	return target, nil
}
