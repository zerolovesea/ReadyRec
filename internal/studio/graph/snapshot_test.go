package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"readyrec/internal/studio/core"
)

const grantPath = snapshotDir + "/seed.AbC3def9.json"

func snapshotFixture(t *testing.T) (*service, snapshotGrant, snapshotRequest) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("PATH", t.TempDir())
	if err := os.MkdirAll(snapshotDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := gpuSite{Alias: "test-gpu"}
	writeSnapshotFile(t, ".rr-private/torch.json", cfg)
	v := Snapshot{ID: "seed.AbC3def9", Name: "站点二分类", FeatureDate: "2026-10-01", LabelDate: "2026-10-02",
		Columns: []string{"sum_1", "active_days"}, Folds: map[string]int{"train": 80, "valid": 10, "test": 10},
		Positive: 30, Negative: 70, App: "application_123_456", Digest: hash([]byte("projection"))}
	grant := snapshotGrant{"project", digest(testSite), digest(cfg), v}
	writeSnapshotFile(t, grantPath, grant)
	st, err := core.Open("store")
	if err != nil {
		t.Fatal(err)
	}
	// Reserve the real control records without starting a remote watcher.
	ctx, stop := context.WithCancel(t.Context())
	stop()
	s := &service{st: st, ctx: ctx, g: gateway{site: testSite, code: hash(worker)}}
	s.torch.statusAt = time.Now()
	s.torch.last = gpuStatus{Enabled: true, GPUInfo: GPUInfo{Device: "Fixture", Version: "2", Memory: 4096, Code: torchCode, Site: digest(cfg)}}
	t.Cleanup(func() { s.wg.Wait(); st.Close() })
	return s, grant, snapshotRequest{v.Digest, "试验-01", 5, 64, .001}
}

func writeSnapshotFile(t *testing.T, path string, value any) {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func submitSnapshot(s *service, project, id string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/", bytes.NewReader(b))
	r.SetPathValue("project_id", project)
	r.SetPathValue("id", id)
	s.snapshotTrain(w, r)
	return w
}

func TestSnapshotGrants(t *testing.T) {
	s, g, _ := snapshotFixture(t)
	if !reflect.DeepEqual(s.snapshots(g.Project), []Snapshot{g.Snapshot}) || len(s.snapshots("another")) != 0 {
		t.Fatal("snapshot missing or leaked")
	}
	for _, change := range []func(*snapshotGrant){
		func(g *snapshotGrant) { g.Site = hash([]byte("different")) },
		func(g *snapshotGrant) { g.GPU = hash([]byte("different")) },
		func(g *snapshotGrant) { g.Snapshot.ID = "seed.AbC3def1" },
		func(g *snapshotGrant) { g.Snapshot.ID = "../wrong" },
		func(g *snapshotGrant) { g.Snapshot.Name = "\n" },
		func(g *snapshotGrant) { g.Snapshot.FeatureDate = "2026-02-30" },
		func(g *snapshotGrant) { g.Snapshot.LabelDate = g.Snapshot.FeatureDate },
		func(g *snapshotGrant) { g.Snapshot.Columns = []string{"c", "C"} },
		func(g *snapshotGrant) { g.Snapshot.Columns = []string{"../c"} },
		func(g *snapshotGrant) { g.Snapshot.Columns = []string{"ID"} },
		func(g *snapshotGrant) { g.Snapshot.Columns = []string{"person_Id"} },
		func(g *snapshotGrant) { g.Snapshot.Columns = nil },
		func(g *snapshotGrant) { g.Snapshot.Folds = map[string]int{"train": 80, "valid": 20, "test": 0} },
		func(g *snapshotGrant) { g.Snapshot.Folds = map[string]int{"train": 80, "eval": 10, "test": 10} },
		func(g *snapshotGrant) { g.Snapshot.Positive = 0; g.Snapshot.Negative = 100 },
		func(g *snapshotGrant) { g.Snapshot.Negative = 0; g.Snapshot.Positive = 100 },
		func(g *snapshotGrant) { g.Snapshot.Positive++ },
		func(g *snapshotGrant) {
			g.Snapshot.Positive = 100000
			g.Snapshot.Folds = map[string]int{"train": 100000, "valid": 20, "test": 50}
		},
		func(g *snapshotGrant) { g.Snapshot.Digest = "bad" },
		func(g *snapshotGrant) { g.Snapshot.App = "application_1_2;" },
	} {
		bad := g
		change(&bad)
		writeSnapshotFile(t, grantPath, bad)
		if len(s.snapshots(g.Project)) != 0 {
			t.Fatalf("accepted invalid grant %+v", bad)
		}
	}
	writeSnapshotFile(t, grantPath, g)
	for path, mode := range map[string]os.FileMode{".rr-private": 0700, snapshotDir: 0700, grantPath: 0600} {
		if err := os.Chmod(path, mode|0040); err != nil {
			t.Fatal(err)
		}
		if len(s.snapshots(g.Project)) != 0 {
			t.Fatal("permission", path)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(grantPath, grantPath+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("seed.AbC3def9.json.bak", grantPath); err != nil {
		t.Fatal(err)
	}
	if len(s.snapshots(g.Project)) != 0 {
		t.Fatal("symlink or backup accepted")
	}
}

func TestSnapshotSubmitAndRetry(t *testing.T) {
	s, g, r := snapshotFixture(t)
	for _, bad := range []any{
		map[string]any{"epochs": 1, "path": "/tmp"},
		snapshotRequest{r.Digest, "../demo", 1, 16, .001},
		snapshotRequest{r.Digest, strings.Repeat("x", 33), 1, 16, .001},
		snapshotRequest{r.Digest, "v", 101, 16, .001},
		snapshotRequest{r.Digest, "v", 1, 15, .001},
		snapshotRequest{r.Digest, "v", 1, 1025, .001},
		snapshotRequest{r.Digest, "v", 1, 16, 0},
		snapshotRequest{r.Digest, "v", 1, 16, 1.1},
	} {
		if w := submitSnapshot(s, g.Project, g.Snapshot.ID, bad); w.Code != 422 {
			t.Fatalf("%+v %s", bad, w.Body)
		}
	}
	body, _ := json.Marshal(r)
	duplicate := append([]byte(`{"epochs":3,`), body[1:]...)
	if w := submitSnapshot(s, g.Project, g.Snapshot.ID, json.RawMessage(duplicate)); w.Code != 422 {
		t.Fatal("duplicate epochs accepted")
	}
	if w := submitSnapshot(s, "other", g.Snapshot.ID, r); w.Code != 409 {
		t.Fatal("wrong project")
	}
	if w := submitSnapshot(s, g.Project, "../seed.AbC3def9", r); w.Code != 422 {
		t.Fatal("path")
	}
	stale := r
	stale.Digest = hash([]byte("stale"))
	if w := submitSnapshot(s, g.Project, g.Snapshot.ID, stale); w.Code != 409 {
		t.Fatal("stale snapshot")
	}
	responses := make(chan *httptest.ResponseRecorder, 4)
	for range 4 {
		go func() { responses <- submitSnapshot(s, g.Project, g.Snapshot.ID, r) }()
	}
	var job Job
	n := 0
	for range 4 {
		w := <-responses
		if w.Code == 202 {
			n++
		} else if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		var next Job
		if err := json.Unmarshal(w.Body.Bytes(), &next); err != nil || (job.ID != "" && job.ID != next.ID) {
			t.Fatal("inconsistent job", err)
		}
		job = next
	}
	if n != 1 || job.State != "training" || job.ID == "" {
		t.Fatalf("reserved %d", n)
	}
	var plans []Plan
	if err := s.st.List(t.Context(), g.Project, "spark_plan", &plans); err != nil || len(plans) != 1 || !reflect.DeepEqual(job.Plan, plans[0]) {
		t.Fatal("plan not frozen", err)
	}
	p := job.Plan
	a := p.Config.Params
	if !s.verifySnapshot(g.Project, p) || !p.Hive || p.Rows != 100 || p.Config.FeatureVersion != g.Snapshot.ID || p.Input != g.Snapshot.Digest ||
		p.Config.Algorithm != "torch_mlp" || !reflect.DeepEqual(a.Hidden, []int{64, 32}) || a.Torch.Optimizer != "adamw" || a.Torch.BatchSize != 64 || a.Torch.Patience != 3 ||
		a.Timeout != 1800 || a.Epochs != 5 || a.LearningRate != .001 || a.L2 != .001 || a.Seed != 42 || a.Loss != "bce" || a.PositiveWeight != 1 || a.NegativeRatio != 0 {
		t.Fatal("wrong plan", p)
	}
	r.Epochs++
	if w := submitSnapshot(s, g.Project, g.Snapshot.ID, r); w.Code != 409 || !strings.Contains(w.Body.String(), "VERSION") {
		t.Fatal(w.Body)
	}
	r.Version = "v2"
	if w := submitSnapshot(s, g.Project, g.Snapshot.ID, r); w.Code != 409 || !strings.Contains(w.Body.String(), "BUSY") {
		t.Fatal(w.Body)
	}
	j := record{Job: job}
	step(t, &j, "cancel")
	j.State = "cancelled"
	step(t, &j, "retry")
	if j.Phase != "train" || j.State != "training" {
		t.Fatal("invalid retry")
	}
	j.State = "trained"
	for _, action := range []string{"approve", "reject", "predict", "publish", "deliver", "check", "benchmark"} {
		if j.apply(action, Action{Revision: j.Revision, Digest: j.Digest, Reason: "ok"}) == nil {
			t.Fatal(action)
		}
	}
}

func TestSnapshotRevalidatesMetadataAndSite(t *testing.T) {
	s, g, r := snapshotFixture(t)
	p := s.snapshotPlan(g.Snapshot, r, s.torch.last.GPUInfo, core.ID("p"), time.Now().UTC())
	if !s.verifySnapshot(g.Project, p) || s.verifySnapshot("other", p) {
		t.Fatal("project binding")
	}
	for _, change := range []func(*Plan){
		func(p *Plan) { p.Config.Algorithm = "torch_joint" },
		func(p *Plan) { p.Config.Params.Hidden = []int{128} },
		func(p *Plan) { p.Config.Params.Torch.Optimizer = "sgd" },
		func(p *Plan) { p.Rows++ },
		func(p *Plan) { p.Input = hash([]byte("other")) },
		func(p *Plan) { p.Worker = hash([]byte("changed worker")) },
		func(p *Plan) { p.GPU.Code = hash([]byte("changed runner")) },
		func(p *Plan) { p.GPU.Site = hash([]byte("changed site")) },
		func(p *Plan) { p.Snapshot.Columns[0] = "new" },
		func(p *Plan) { p.Snapshot.Positive++ },
	} {
		var bad Plan
		raw, _ := json.Marshal(p)
		if err := json.Unmarshal(raw, &bad); err != nil {
			t.Fatal(err)
		}
		change(&bad)
		bad.Digest = bad.sealed()
		if s.verifySnapshot(g.Project, bad) {
			t.Fatal("altered plan accepted")
		}
	}
	g.Snapshot.Name = "changed"
	writeSnapshotFile(t, grantPath, g)
	if s.verifySnapshot(g.Project, p) {
		t.Fatal("metadata change ignored")
	}
	if err := os.Remove(grantPath); err != nil {
		t.Fatal(err)
	}
	if s.verifySnapshot(g.Project, p) {
		t.Fatal("deleted grant accepted")
	}
}
