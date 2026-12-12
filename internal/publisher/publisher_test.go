package publisher_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/publication"
	"github.com/gobobr/veriproc/internal/publisher"
	"github.com/gobobr/veriproc/internal/store"
)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "pub.db")
	st, err := store.Open("sqlite://" + dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := store.Migrate(context.Background(), st); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return st
}

func writeArtifact(t *testing.T, st *store.Store, runID, payload string) *store.ArtifactRecord {
	t.Helper()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "log.txt")
	if err := os.WriteFile(srcPath, []byte(payload), 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}
	a := &store.ArtifactRecord{
		ArtifactID:     "art-1",
		ProducingRunID: "",
		LogicalType:    "log",
		Path:           srcPath,
		Size:           int64(len(payload)),
		Availability:   "available",
	}
	if err := st.Artifacts().Insert(context.Background(), a); err != nil {
		t.Fatalf("insert artifact: %v", err)
	}
	return a
}

// TestPublisher_Happy — Tick copies the source file to archiveBase and
// transitions the publication to "published".
func TestPublisher_Happy(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	a := writeArtifact(t, st, "run-x", "hello world")
	archive := t.TempDir()
	pub := &store.PublicationRecord{
		PublicationID:   "pub-1",
		ArtifactID:      a.ArtifactID,
		ProducingRunID:  a.ProducingRunID,
		ArchiveID:       "archive-1",
		TargetPath:      "2025/07/run-x/log.txt",
		PublicationMode: "copy",
	}
	if err := st.Publications().Insert(ctx, pub); err != nil {
		t.Fatalf("insert pub: %v", err)
	}
	svc := publisher.New(publisher.Config{
		Archives:     map[string]string{"archive-1": archive},
		Clock:        func() time.Time { return time.Unix(1700000000, 0).UTC() },
		Logger:       zerolog.New(io.Discard),
		Interval:     time.Hour, // not used for Tick-only tests
		WorkSource:   &storeWorkSource{st: st},
		ResultSink:   &storeResultSink{st: st},
		Checkpointer: &storeCheckpointer{st: st},
	})
	if _, err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	got, err := st.Publications().Get(ctx, "pub-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.PublicationState != store.PublicationStatePublished {
		t.Errorf("state = %q, want published", got.PublicationState)
	}
	if !got.PublishedAt.Valid {
		t.Errorf("published_at not stamped")
	}
	bytes, err := os.ReadFile(filepath.Join(archive, pub.TargetPath))
	if err != nil {
		t.Fatalf("read archived: %v", err)
	}
	if string(bytes) != "hello world" {
		t.Errorf("archived contents = %q, want %q", bytes, "hello world")
	}
}

func TestPublisher_DirectoryArtifact(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	srcDir := filepath.Join(t.TempDir(), "dir-artifact")
	if err := os.MkdirAll(filepath.Join(srcDir, "nested"), 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "nested", "data.nc"), []byte("directory payload"), 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}
	a := &store.ArtifactRecord{ArtifactID: "art-dir", LogicalType: "output", ObjectKind: store.ObjectKindDirectory, Path: srcDir, Availability: "available"}
	if err := st.Artifacts().Insert(ctx, a); err != nil {
		t.Fatalf("insert artifact: %v", err)
	}
	pub := &store.PublicationRecord{PublicationID: "pub-dir", ArtifactID: a.ArtifactID, ArchiveID: "archive-1", TargetPath: "published/dir-artifact", ObjectKind: store.ObjectKindDirectory, PublicationMode: "copy"}
	if err := st.Publications().Insert(ctx, pub); err != nil {
		t.Fatalf("insert pub: %v", err)
	}
	archive := t.TempDir()
	svc := publisher.New(publisher.Config{
		Archives:     map[string]string{"archive-1": archive},
		Logger:       zerolog.New(io.Discard),
		WorkSource:   &storeWorkSource{st: st},
		ResultSink:   &storeResultSink{st: st},
		Checkpointer: &storeCheckpointer{st: st},
	})
	if _, err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	got, err := st.Publications().Get(ctx, "pub-dir")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.PublicationState != store.PublicationStatePublished || got.ObjectKind != store.ObjectKindDirectory {
		t.Fatalf("publication = %#v", got)
	}
	body, err := os.ReadFile(filepath.Join(archive, pub.TargetPath, "nested", "data.nc"))
	if err != nil {
		t.Fatalf("read archived dir payload: %v", err)
	}
	if string(body) != "directory payload" {
		t.Fatalf("archived payload = %q", body)
	}
}

// TestPublisher_FailureMissingSource — when the artifact's source file is
// missing, the publication is marked failed with a recorded reason.
func TestPublisher_FailureMissingSource(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	a := &store.ArtifactRecord{
		ArtifactID:     "art-2",
		ProducingRunID: "",
		LogicalType:    "log",
		Path:           filepath.Join(t.TempDir(), "missing.txt"),
		Availability:   "available",
	}
	if err := st.Artifacts().Insert(ctx, a); err != nil {
		t.Fatalf("insert artifact: %v", err)
	}
	pub := &store.PublicationRecord{
		PublicationID:  "pub-2",
		ArtifactID:     a.ArtifactID,
		ProducingRunID: a.ProducingRunID,
		ArchiveID:      "archive-1",
		TargetPath:     "fail/log.txt",
	}
	if err := st.Publications().Insert(ctx, pub); err != nil {
		t.Fatalf("insert pub: %v", err)
	}
	svc := publisher.New(publisher.Config{
		Archives:     map[string]string{"archive-1": t.TempDir()},
		Logger:       zerolog.New(io.Discard),
		WorkSource:   &storeWorkSource{st: st},
		ResultSink:   &storeResultSink{st: st},
		Checkpointer: &storeCheckpointer{st: st},
	})
	if _, err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	got, err := st.Publications().Get(ctx, "pub-2")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.PublicationState != store.PublicationStateFailed {
		t.Errorf("state = %q, want failed", got.PublicationState)
	}
	if got.FailureReason == "" {
		t.Errorf("failure_reason empty")
	}
}

// Test-only control-plane adapters. The production adapter lives in the runs
// package; the publisher itself has no store dependency.
type storeWorkSource struct{ st *store.Store }

func (s *storeWorkSource) Next(ctx context.Context) (*publication.Assignment, error) {
	pending, err := s.st.Publications().ListPending(ctx, 1)
	if err != nil || len(pending) == 0 {
		return nil, err
	}
	p := pending[0]
	attempt, won, err := s.st.Publications().Claim(ctx, store.ClaimRequest{PublicationID: p.PublicationID, At: time.Now().UTC()})
	if err != nil || !won {
		return nil, err
	}
	art, err := s.st.Artifacts().Get(ctx, p.ArtifactID)
	if err != nil {
		return nil, err
	}
	return &publication.Assignment{
		PublicationID: p.PublicationID,
		AttemptID:     attempt.AttemptID,
		ClaimToken:    attempt.ClaimToken,
		SourcePath:    art.Path,
		ArchiveID:     p.ArchiveID,
		TargetPath:    p.TargetPath,
		Mode:          p.PublicationMode,
		OnExisting:    attempt.OnExisting,
	}, nil
}

type storeCheckpointer struct{ st *store.Store }

func (c *storeCheckpointer) Checkpoint(ctx context.Context, assignment publication.Assignment, stagingIdentity string) error {
	return c.st.Publications().RecordStagedIdentity(ctx, assignment.AttemptID, assignment.ClaimToken, stagingIdentity)
}

type storeResultSink struct{ st *store.Store }

func (s *storeResultSink) Submit(ctx context.Context, result publication.Result) error {
	return s.st.Publications().CompleteAttempt(ctx, store.CompletionRequest{
		AttemptID:              result.AttemptID,
		ClaimToken:             result.ClaimToken,
		Success:                result.Success,
		FailureStage:           result.FailureStage,
		FailureReason:          result.FailureReason,
		VerificationOutcome:    result.VerificationOutcome,
		SourceIdentity:         result.SourceIdentity,
		TargetIdentity:         result.TargetIdentity,
		PreviousTargetMetadata: result.PreviousTargetMetadata,
		NewTargetMetadata:      result.NewTargetMetadata,
		DownstreamRefs:         result.DownstreamRefs,
		At:                     time.Now().UTC(),
	})
}

type staticAssignments struct {
	assignments []publication.Assignment
}

func (s *staticAssignments) Next(context.Context) (*publication.Assignment, error) {
	if len(s.assignments) == 0 {
		return nil, nil
	}
	a := s.assignments[0]
	s.assignments = s.assignments[1:]
	return &a, nil
}

type captureResults struct{ results []publication.Result }

func (c *captureResults) Submit(_ context.Context, r publication.Result) error {
	c.results = append(c.results, r)
	return nil
}

func TestPublisher_ResolvesEachArchiveID(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	if err := os.WriteFile(src, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootA := filepath.Join(dir, "archive-a")
	rootB := filepath.Join(dir, "archive-b")
	source := &staticAssignments{assignments: []publication.Assignment{
		{PublicationID: "pub-a", SourcePath: src, ArchiveID: "a", TargetPath: "nested/a.txt", Mode: "copy", OnExisting: "verify"},
		{PublicationID: "pub-b", SourcePath: src, ArchiveID: "b", TargetPath: "nested/b.txt", Mode: "copy", OnExisting: "verify"},
	}}
	sink := &captureResults{}
	svc := publisher.New(publisher.Config{
		Archives:   map[string]string{"a": rootA, "b": rootB},
		Logger:     zerolog.New(io.Discard),
		WorkSource: source,
		ResultSink: sink,
	})
	n, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 || len(sink.results) != 2 {
		t.Fatalf("processed=%d results=%d", n, len(sink.results))
	}
	for _, p := range []string{filepath.Join(rootA, "nested/a.txt"), filepath.Join(rootB, "nested/b.txt")} {
		if b, err := os.ReadFile(p); err != nil || string(b) != "payload" {
			t.Fatalf("%s = %q err=%v", p, b, err)
		}
	}
	for _, r := range sink.results {
		if !r.Success {
			t.Errorf("result = %+v", r)
		}
	}
}

func TestPublisher_PackageHasNoStoreDependency(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", "{{join .Imports \"\\n\"}}", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	if strings.Contains(string(out), "/internal/store") {
		t.Fatalf("publisher imports control-plane store:\n%s", out)
	}
}
