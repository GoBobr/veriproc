package store

import (
	"context"
	"testing"
	"time"
)

func TestPurgeRun_CascadeDeletesPublicationAttemptsWithPublications(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 10, 6, 0, 0, time.UTC)
	if _, won, err := f.store.Publications().Claim(ctx, ClaimRequest{
		PublicationID: f.pubID, AttemptID: "attempt-purge", ClaimToken: "token-purge", At: at,
	}); err != nil || !won {
		t.Fatalf("claim = %v %v", won, err)
	}
	res, err := f.store.PurgeRun(ctx, f.runID, true)
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if res.Counts.Publications != 1 || res.Counts.PublicationAttempts != 1 {
		t.Fatalf("counts = %+v, want one publication and one attempt", res.Counts)
	}
	var attempts int
	if err := f.store.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM publication_attempts WHERE publication_id = ?`, f.pubID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 {
		t.Fatalf("publication attempts remain after cascade: %d", attempts)
	}
}

func TestPurgeRun_NonCascadeRetainsPublicationHistory(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 10, 7, 0, 0, time.UTC)
	if _, won, err := f.store.Publications().Claim(ctx, ClaimRequest{
		PublicationID: f.pubID, AttemptID: "attempt-keep", ClaimToken: "token-keep", At: at,
	}); err != nil || !won {
		t.Fatalf("claim = %v %v", won, err)
	}
	if _, err := f.store.PurgeRun(ctx, f.runID, false); err != nil {
		t.Fatalf("purge: %v", err)
	}
	pub, err := f.store.Publications().Get(ctx, f.pubID)
	if err != nil {
		t.Fatalf("publication history was removed: %v", err)
	}
	if pub.ProducingRunID != "" {
		t.Fatalf("producing run reference = %q, want null", pub.ProducingRunID)
	}
	attempts, err := f.store.Publications().ListAttempts(ctx, f.pubID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("attempts = %d, err %v; non-cascade should retain publication history", len(attempts), err)
	}
}
