package trainer

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"readyrec/internal/studio/data"
	"sync"
	"testing"
	"time"
)

func TestScheduledRecoveryAndExpiry(t *testing.T) {
	store, m := setup(t)
	ctx := t.Context()
	v := &service{store: store, cancels: map[string]context.CancelFunc{}, draining: true}
	a := &scheduler{service: v}
	now := time.Now().UTC()
	source := Run{Config: Config{Name: "films", VersionName: "v1"}, ID: "source", Approved: true, Approval: "approved", State: "succeeded", Digest: "ok"}
	if err := store.Create(ctx, "p", "run", source.ID, source); err != nil {
		t.Fatal(err)
	}
	spec := scheduleRequest{Source: "source", Digest: "wrong", Next: now.Add(time.Hour), Remaining: 2, Period: "daily"}
	communicate(t, m, "POST", "schedules", spec, 409, nil)
	spec.Digest = source.Digest
	var schedule1 schedule
	communicate(t, m, "POST", "schedules", spec, 201, &schedule1)
	update := "schedules/" + schedule1.ID
	communicate(t, m, "PUT", update, map[string]any{"revision": 1, "action": "pause"}, 200, &schedule1)
	communicate(t, m, "PUT", update, map[string]any{"revision": 1, "action": "resume"}, 409, nil)
	late := now.Add(2 * time.Hour)
	if err := a.due(ctx, late); err != nil {
		t.Fatal(err)
	}
	communicate(t, m, "PUT", update, map[string]any{"revision": 2, "action": "resume"}, 200, &schedule1)
	if schedule1.Remaining != 2 {
		t.Fatal("paused plan ran")
	}
	if err := a.due(ctx, late); err != nil {
		t.Fatal(err)
	}
	if store.Get(ctx, "p", "schedule", schedule1.ID, &schedule1) != nil || len(schedule1.History) != 1 || schedule1.History[0].State != "skipped" || schedule1.Remaining != 1 {
		t.Fatalf("expiry %+v", schedule1)
	}
	source.Approved = false
	if err := store.Put(ctx, "p", "run", source.ID, source); err != nil {
		t.Fatal(err)
	}
	if err := a.due(ctx, schedule1.Next.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if store.Get(ctx, "p", "schedule", schedule1.ID, &schedule1) != nil || len(schedule1.History) != 2 || schedule1.History[1].State != "failed" || schedule1.State != "done" {
		t.Fatalf("revocation %+v", schedule1)
	}
	communicate(t, m, "PUT", update, map[string]any{"revision": schedule1.Revision, "action": "resume"}, 409, nil)
}

func TestScheduledMovieLensReservation(t *testing.T) {
	path := filepath.Join("..", "..", "..", ".rr-private", "ml-100k.zip")
	if _, err := os.Stat(path); err != nil {
		t.Skip("MovieLens archive unavailable")
	}
	s, _ := setup(t)
	m := http.NewServeMux()
	a := register(m, s)
	data.Register(m, s, path)
	ctx := t.Context()
	var snap data.Snapshot
	communicate(t, m, "POST", "connections", map[string]string{"driver": "movielens"}, 201, &snap)
	var f data.FeatureVersion
	recipe := data.Recipe{Name: "weekly", SnapshotID: snap.ID, User: "user_id", Time: "timestamp", Item: "movie_id", Group: "genre", Label: "rating", LabelKind: "binary", Threshold: 4, Nodes: []data.Node{{Name: "recent", Days: 7, Op: "count"}}}
	communicate(t, m, "POST", "feature-versions", recipe, 201, &f)
	source := Run{ID: "approved", Approval: "approved", Approved: true, Digest: "digest", State: "succeeded", Signature: f.Signature, FeatureName: f.Name, Config: Config{Algorithm: "popular", FeatureVersion: f.ID, VersionName: "v1", Name: "movie", Params: Params{TopK: 20, GroupLimit: 5, Pool: 30, Timeout: 60}}}
	if err := s.Create(ctx, "p", "run", source.ID, source); err != nil {
		t.Fatal(err)
	}
	next := time.Now().UTC().Add(time.Minute)
	var job schedule
	communicate(t, m, "POST", "schedules", scheduleRequest{Source: source.ID, Digest: source.Digest, Period: "once", Remaining: 1, Next: next, Latest: true}, 201, &job)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if err := a.due(ctx, next.Add(time.Second)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var done schedule
	if s.Get(ctx, "p", "schedule", job.ID, &done) != nil || len(done.History) != 1 || done.History[0].State != "submitted" {
		t.Fatalf("%+v", done)
	}
	if err := s.Put(ctx, "p", "schedule", job.ID, job); err != nil {
		t.Fatal(err)
	} // interrupted after durable reservation
	if err := a.due(ctx, next.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Minute)
	for {
		rows, err := Runs(ctx, s, "p")
		if err != nil || len(rows) != 2 || rows[0].ID != done.History[0].Run || rows[0].Approval != "pending" || rows[0].Approved {
			t.Fatalf("scheduled idempotency failure: %v", err)
		}
		if rows[0].State == "succeeded" {
			break
		}
		if rows[0].State == "failed" || time.Now().After(deadline) {
			t.Fatal(rows[0].State, rows[0].Error)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
