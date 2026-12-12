package store

import (
	"context"
	"testing"
	"time"
)

func TestManifestRepo_ListInputConsumers_DirectArchiveAndMultiple(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC)

	insertRun := func(runID, taskID string) {
		t.Helper()
		if _, err := f.store.DB().ExecContext(ctx, `
			INSERT INTO tasks (task_id, schema_version, destination_station_id, window_start, window_end, routing_content, routing_content_hash, submission_origin, state, created_at)
			VALUES (?, 'v1', 'station-a', ?, ?, '{}', 'hash', 'client', 'accepted', ?)`,
			taskID, now, now, now); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.DB().ExecContext(ctx, `
			INSERT INTO runs (run_id, task_id, station_revision_id, retry_index, working_root, state, canonicality, created_at)
			VALUES (?, ?, 'rev-1', 0, ?, 'complete', 'canonical', ?)`,
			runID, taskID, "/work/"+runID, now); err != nil {
			t.Fatal(err)
		}
	}
	insertManifest := func(manifestID, runID, entryID, path, archiveID string) {
		t.Helper()
		m := &ManifestRecord{
			ManifestID: manifestID,
			RunID:      runID,
			FrozenAt:   now,
			Entries: []ManifestEntry{{
				EntryID: entryID, FileType: "CSM", Path: path, Present: true,
				SourceArchiveID: archiveID,
			}},
		}
		if err := f.store.Manifests().Insert(ctx, m); err != nil {
			t.Fatalf("insert manifest: %v", err)
		}
	}

	insertManifest("manifest-1", f.runID, "entry-1", "/archive/hot/a.nc", "hot")
	insertRun("run-2", "task-2")
	insertManifest("manifest-2", "run-2", "entry-2", "/mnt/cold/b.nc", "cold")
	insertRun("run-3", "task-3")
	insertManifest("manifest-3", "run-3", "entry-3", "/archive/hot/a.nc", "hot")

	direct, err := f.store.Manifests().ListInputConsumers(ctx, "/archive/hot/a.nc", "hot", "a.nc")
	if err != nil {
		t.Fatal(err)
	}
	if len(direct) != 2 {
		t.Fatalf("direct consumers = %d, want 2: %+v", len(direct), direct)
	}
	archiveDerived, err := f.store.Manifests().ListInputConsumers(ctx, "/different/mount/cold/b.nc", "cold", "b.nc")
	if err != nil {
		t.Fatal(err)
	}
	if len(archiveDerived) != 1 || archiveDerived[0].RunID != "run-2" || archiveDerived[0].SourceArchiveID != "cold" {
		t.Fatalf("archive-derived consumers = %+v", archiveDerived)
	}
}
