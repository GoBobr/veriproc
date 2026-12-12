package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/gobobr/veriproc/internal/publisher"
	runspkg "github.com/gobobr/veriproc/internal/runs"
	"github.com/gobobr/veriproc/internal/store"
)

// TestAPI_RunArtifacts_PublicationStatus_5_5_6 — once a publication has
// been written for an artifact and the publisher marks it published, the
// artifact representation returned by GET /runs/{id}/artifacts must surface
// the publication summary (publication_summary.publications, published_count)
// alongside the existing availability/logical_type fields. Spec §5.5.6.
func TestAPI_RunArtifacts_PublicationStatus_5_5_6(t *testing.T) {
	a := newRunAPI(t)
	taskID := a.submitOne(t)
	a.tickN(t, 6)
	ctx := context.Background()
	tk, _ := a.st.Tasks().Get(ctx, taskID)
	arts, _ := a.st.Artifacts().ListByRun(ctx, tk.LatestRunID, "log")
	if len(arts) == 0 {
		t.Fatal("expected at least one log artifact")
	}
	art := arts[0]

	pubRec := &store.PublicationRecord{
		PublicationID:   "pub-it",
		ArtifactID:      art.ArtifactID,
		ProducingRunID:  art.ProducingRunID,
		ArchiveID:       "primary",
		TargetPath:      "logs/" + art.ArtifactID + "/" + filepath.Base(art.Path),
		PublicationMode: "copy",
	}
	if err := a.st.Publications().Insert(ctx, pubRec); err != nil {
		t.Fatalf("insert publication: %v", err)
	}

	// Drive the publisher once against a fresh archive directory.
	archive := filepath.Join(t.TempDir(), "archive")
	adapter := runspkg.NewPublicationWorkerAdapter(runspkg.NewService(runspkg.Config{
		Store:           a.st,
		RollingArchives: map[string]string{"primary": archive},
		Clock:           func() time.Time { return time.Now().UTC() },
		Logger:          zerolog.New(io.Discard),
	}))
	pub := publisher.New(publisher.Config{
		Archives:     map[string]string{"primary": archive},
		Clock:        func() time.Time { return time.Now().UTC() },
		Logger:       zerolog.New(io.Discard),
		Interval:     time.Hour,
		WorkSource:   adapter,
		ResultSink:   adapter,
		Checkpointer: adapter,
	})
	if _, err := pub.Tick(ctx); err != nil {
		t.Fatalf("publisher tick: %v", err)
	}

	resp, body := getJSONMap(t, a.srv, "/api/v1/runs/"+tk.LatestRunID+"/artifacts")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%v", resp.StatusCode, body)
	}
	items, _ := body["items"].([]any)
	if len(items) == 0 {
		t.Fatal("no artifacts in response")
	}
	var found map[string]any
	for _, it := range items {
		m := it.(map[string]any)
		if m["artifact_id"] == art.ArtifactID {
			found = m
			break
		}
	}
	if found == nil {
		t.Fatalf("artifact %s missing from response: %v", art.ArtifactID, items)
	}
	// Required §5.5.6 fields remain.
	for _, k := range []string{"availability", "logical_type", "created_at"} {
		if _, ok := found[k]; !ok {
			t.Errorf("missing core field %q", k)
		}
	}
	sum, ok := found["publication_summary"].(map[string]any)
	if !ok {
		t.Fatalf("publication_summary missing on artifact: %v", found)
	}
	if pc, _ := sum["published_count"].(float64); pc != 1 {
		t.Errorf("published_count = %v, want 1; summary=%v", sum["published_count"], sum)
	}
	if pubs, _ := sum["publications"].([]any); len(pubs) != 1 {
		t.Fatalf("publications list = %v, want one entry", pubs)
	} else {
		first := pubs[0].(map[string]any)
		if first["publication_state"] != "published" {
			t.Errorf("publication_state = %v, want published", first["publication_state"])
		}
		if first["target_path"] != pubRec.TargetPath {
			t.Errorf("target_path = %v, want %s", first["target_path"], pubRec.TargetPath)
		}
		if first["published_at"] == nil {
			t.Errorf("published_at missing on published publication")
		}
	}

	// The control-plane-owned publication.log is exposed through the existing
	// run log API and retrievable by artifact content.
	resp, body = getJSONMap(t, a.srv, "/api/v1/runs/"+tk.LatestRunID+"/logs")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logs status = %d body=%v", resp.StatusCode, body)
	}
	logItems, _ := body["items"].([]any)
	var pubLog map[string]any
	for _, raw := range logItems {
		m := raw.(map[string]any)
		if m["file_type"] == "PUBLICATION_LOG" {
			pubLog = m
			break
		}
	}
	if pubLog == nil {
		t.Fatalf("publication.log missing from log artifacts: %v", logItems)
	}
	if pubLog["logical_type"] != "log" || pubLog["path"] == "" {
		t.Errorf("publication.log metadata = %v", pubLog)
	}
	if size, _ := pubLog["size"].(float64); size <= 0 {
		t.Errorf("publication.log size = %v, want > 0", pubLog["size"])
	}
	logID, _ := pubLog["artifact_id"].(string)
	resp, err := a.srv.Client().Get(a.srv.URL + "/api/v1/artifacts/" + logID + "/content")
	if err != nil {
		t.Fatalf("get publication.log content: %v", err)
	}
	logBody := readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publication.log content status = %d body=%s", resp.StatusCode, logBody)
	}
	for _, want := range []string{`output="run_out.log"`, "mode=copy", "state=published"} {
		if !strings.Contains(string(logBody), want) {
			t.Errorf("publication.log missing %q:\n%s", want, logBody)
		}
	}
}
