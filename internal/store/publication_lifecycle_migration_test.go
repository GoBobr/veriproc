package store

import (
	"context"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// applyMigrationsThrough applies embedded migrations up to and including the
// named version to an empty store, without applying later migrations.
func applyMigrationsThrough(t *testing.T, s *Store, through string) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.DB().ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TIMESTAMP NOT NULL
		)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("list migrations: %v", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		body, err := fs.ReadFile(migrationsFS, "migrations/"+name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := applyOne(ctx, s.DB(), name, string(body)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		if name == through {
			return
		}
	}
	t.Fatalf("migration %s not found", through)
}

func TestMigrate_PublicationLifecycle_BackfillsExistingRows(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "veriproc.db")
	s, err := Open("sqlite://" + dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	applyMigrationsThrough(t, s, "0005_station_retirement.sql")

	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.DB().ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	exec(`INSERT INTO station_revisions (revision_id, station_id, station_name, content_hash, schema_version, effective_at, created_at)
	      VALUES ('rev-1', 'station-a', 'Station A', 'hash-1', 'v1', ?, ?)`, now, now)
	exec(`INSERT INTO tasks (task_id, schema_version, destination_station_id, window_start, window_end, routing_content, routing_content_hash, submission_origin, state, created_at)
	      VALUES ('task-1', 'v1', 'station-a', ?, ?, '{}', 'hash', 'client', 'accepted', ?)`, now, now, now)
	exec(`INSERT INTO runs (run_id, task_id, station_revision_id, retry_index, working_root, state, canonicality, created_at)
	      VALUES ('run-1', 'task-1', 'rev-1', 0, '/work/run-1', 'finalizing', 'pending', ?)`, now)
	exec(`INSERT INTO artifacts (artifact_id, producing_run_id, logical_type, object_kind, file_type, path, size, created_at)
	      VALUES ('art-1', 'run-1', 'output', 'regular_file', 'CSM', '/work/run-1/output/a.nc', 42, ?)`, now)
	exec(`INSERT INTO rolling_archive_publications
		(publication_id, artifact_id, producing_run_id, archive_id, target_path, object_kind, publication_mode, publication_state, size, created_at)
		VALUES ('pub-1', 'art-1', 'run-1', 'hot', 'a.nc', 'regular_file', 'copy', 'published', 42, ?)`, now)

	// Apply 0006 on top of the populated legacy schema.
	body, err := fs.ReadFile(migrationsFS, "migrations/0006_publication_lifecycle.sql")
	if err != nil {
		t.Fatalf("read 0006: %v", err)
	}
	if err := applyOne(ctx, s.DB(), "0006_publication_lifecycle.sql", string(body)); err != nil {
		t.Fatalf("apply 0006: %v", err)
	}

	var onExisting string
	var attempts int
	var stage, failureStage, lastAttempt, verification, previous any
	if err := s.DB().QueryRowContext(ctx, `
		SELECT p.on_existing, p.attempt_count, r.finalization_stage, r.failure_stage,
		       p.last_attempt_at, p.verification_outcome, p.previous_target_metadata
		FROM rolling_archive_publications p
		JOIN runs r ON r.run_id = p.producing_run_id
		WHERE p.publication_id = 'pub-1'`).Scan(&onExisting, &attempts, &stage, &failureStage, &lastAttempt, &verification, &previous); err != nil {
		t.Fatalf("read backfilled row: %v", err)
	}
	if onExisting != "verify" || attempts != 0 {
		t.Fatalf("backfill = policy %q attempts %d, want verify/0", onExisting, attempts)
	}
	if stage != nil || failureStage != nil || lastAttempt != nil || verification != nil || previous != nil {
		t.Fatalf("new lifecycle fields should be NULL after backfill, got stage=%v failure=%v last=%v verification=%v previous=%v",
			stage, failureStage, lastAttempt, verification, previous)
	}

	for _, table := range []string{"publication_attempts"} {
		var name string
		if err := s.DB().QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err != nil {
			t.Fatalf("missing table %s: %v", table, err)
		}
	}
	if err := Migrate(ctx, s); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}
}
