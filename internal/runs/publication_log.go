package runs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gobobr/veriproc/internal/store"
)

const (
	publicationLogFileName = "publication.log"
	publicationLogFileType = "PUBLICATION_LOG"
)

// publicationLogEntry carries the terminal-attempt fields needed for the
// control-plane-owned publication.log. The store remains authoritative.
type publicationLogEntry struct {
	Publication   *store.PublicationRecord
	AttemptNumber int
	OnExisting    string
	Success       bool
	Verification  string
	FailureStage  string
	FailureReason string
	At            time.Time
}

// completeAndLogPublicationAttempt records the attempt exactly once. When the
// store actually transitions in_progress -> terminal, it appends a durable
// audit line to publication.log. Log failures are deliberately best-effort:
// the authoritative publication outcome is already committed and must not be
// reversed by a file logging problem.
func (s *Service) completeAndLogPublicationAttempt(
	ctx context.Context,
	p *store.PublicationRecord,
	attempt *store.PublicationAttempt,
	req store.CompletionRequest,
) (bool, error) {
	transitioned, err := s.store.Publications().CompleteAttemptWithTransition(ctx, req)
	if err != nil {
		return false, err
	}
	if !transitioned {
		return false, nil
	}
	attemptNumber := p.AttemptCount
	onExisting := p.OnExisting
	if attempt != nil {
		attemptNumber = attempt.AttemptNumber
		onExisting = attempt.OnExisting
	}
	entry := publicationLogEntry{
		Publication:   p,
		AttemptNumber: attemptNumber,
		OnExisting:    onExisting,
		Success:       req.Success,
		Verification:  req.VerificationOutcome,
		FailureStage:  req.FailureStage,
		FailureReason: req.FailureReason,
		At:            req.At,
	}
	if entry.At.IsZero() {
		entry.At = s.clock().UTC()
	}
	if err := s.appendPublicationLog(context.WithoutCancel(ctx), entry); err != nil {
		s.logger.Warn().Err(err).
			Str("run_id", p.ProducingRunID).
			Str("publication_id", p.PublicationID).
			Msg("write publication.log")
	}
	return true, nil
}

// RecoverPublicationClaims performs startup recovery and appends one
// publication.log failure line for every attempt that was interrupted while
// in flight. It does not execute any publication work.
func (s *Service) RecoverPublicationClaims(ctx context.Context, at time.Time) (int, error) {
	claims, err := s.store.Publications().RecoverStaleClaimDetails(ctx, at)
	if err != nil {
		return 0, err
	}
	seen := make(map[string]struct{}, len(claims))
	for _, claim := range claims {
		seen[claim.PublicationID] = struct{}{}
		p, err := s.store.Publications().Get(ctx, claim.PublicationID)
		if err != nil {
			s.logger.Warn().Err(err).
				Str("publication_id", claim.PublicationID).
				Msg("load recovered publication for publication.log")
			continue
		}
		entry := publicationLogEntry{
			Publication:   p,
			AttemptNumber: claim.AttemptNumber,
			OnExisting:    claim.OnExisting,
			Success:       false,
			Verification:  "abandoned",
			FailureStage:  "recovery",
			FailureReason: "publication worker stopped before reporting an outcome",
			At:            at,
		}
		if err := s.appendPublicationLog(ctx, entry); err != nil {
			s.logger.Warn().Err(err).
				Str("publication_id", claim.PublicationID).
				Str("attempt_id", claim.AttemptID).
				Msg("write recovered publication.log entry")
		}
	}
	return len(seen), nil
}

func (s *Service) appendPublicationLog(ctx context.Context, entry publicationLogEntry) error {
	p := entry.Publication
	if p == nil {
		return errors.New("missing publication")
	}
	run, err := s.store.Runs().Get(ctx, p.ProducingRunID)
	if err != nil {
		return fmt.Errorf("load producing run: %w", err)
	}

	target := filepath.FromSlash(p.TargetPath)
	targetDir := ""
	if root := s.rollingArchives[p.ArchiveID]; root != "" {
		target = filepath.Join(root, target)
		targetDir = filepath.Dir(target)
	}
	verification := entry.Verification
	if verification == "" {
		verification = "unverified"
	}
	state := store.PublicationStateFailed
	if entry.Success {
		state = store.PublicationStatePublished
	}

	fields := []string{
		entry.At.UTC().Format(time.RFC3339Nano),
		"run=" + run.RunID,
		"task=" + run.TaskID,
		fmt.Sprintf("retry=%d", run.RetryIndex),
		"publication=" + p.PublicationID,
		fmt.Sprintf("attempt=%d", entry.AttemptNumber),
		"output=" + strconv.Quote(filepath.Base(p.TargetPath)),
		"archive=" + p.ArchiveID,
		"target_dir=" + strconv.Quote(targetDir),
		"target=" + strconv.Quote(target),
		"mode=" + p.PublicationMode,
		"on_existing=" + entry.OnExisting,
		"state=" + state,
		"verification=" + verification,
	}
	if entry.FailureStage != "" {
		fields = append(fields, "failure_stage="+strconv.Quote(entry.FailureStage))
	}
	if entry.FailureReason != "" {
		fields = append(fields, "failure_reason="+strconv.Quote(entry.FailureReason))
	}
	line := strings.Join(fields, " ") + "\n"

	s.publicationLogMu.Lock()
	defer s.publicationLogMu.Unlock()

	dir := filepath.Join(run.WorkingRoot, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, publicationLogFileName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(line); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return s.upsertPublicationLogArtifact(ctx, run, path, info.Size(), entry.At)
}

func (s *Service) upsertPublicationLogArtifact(ctx context.Context, run *store.RunRecord, path string, size int64, at time.Time) error {
	artifactID := "art-" + sha12(run.RunID+":"+publicationLogFileType)
	rec := &store.ArtifactRecord{
		ArtifactID:       artifactID,
		ProducingRunID:   run.RunID,
		LogicalType:      "log",
		ObjectKind:       store.ObjectKindRegularFile,
		FileType:         publicationLogFileType,
		Path:             path,
		Size:             size,
		ValidationStatus: "validated",
		Availability:     "available",
		CreatedAt:        at.UTC(),
	}
	_, err := s.store.Artifacts().Get(ctx, artifactID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return s.store.Artifacts().Insert(ctx, rec)
	case err != nil:
		return err
	default:
		return s.store.Artifacts().UpdateSize(ctx, artifactID, size)
	}
}
