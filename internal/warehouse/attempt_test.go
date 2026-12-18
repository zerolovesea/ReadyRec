package warehouse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
	"readyrec/internal/store"
)

type object = map[string]any

func asset(t *testing.T) object {
	t.Helper()
	raw, err := os.ReadFile("../../docs/reference/examples/warehouse/predict-job.json")
	if err != nil {
		t.Fatal(err)
	}
	var m object
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func encoded(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestContractFingerprint(t *testing.T) {
	cfg := asset(t)
	sample, err := ParseJob(encoded(t, cfg))
	const golden = "6c5fe010cacb8274d9a114beb46b322e7550a08fa22b949bfe241027206abd45"
	if err != nil || sample.Fingerprint != golden {
		t.Fatal(err, sample.Fingerprint)
	}
	maps.Copy(cfg, object{"attempt_id": "retry", "output_ref": "new", "buckets": []int{0, 7}, "as_of": "2026-11-30T16:00:00Z"})
	retry, err := ParseJob(encoded(t, cfg))
	if err != nil || retry.Fingerprint != golden || retry.EnvelopeDigest == sample.EnvelopeDigest {
		t.Fatal("retry", err)
	}
	for _, change := range []object{
		{"as_of": "2026-11-30T16:00:00.000001Z"}, {"bucket_count": 128}, {"scope_digest": strings.Repeat("2", 64)},
	} {
		edited := maps.Clone(cfg)
		maps.Copy(edited, change)
		v, err := ParseJob(encoded(t, edited))
		if err != nil || v.Fingerprint == golden {
			t.Fatal("weak fingerprint", change, err)
		}
	}
	for _, change := range []object{
		{"as_of": "2026-11-30T16:00:00.0000001Z"}, {"owner": "dataset"}, {"buckets": []int{1, 0}}, {"buckets": []int{256}}, {"buckets": []int{1, 1}}, {"buckets": []int{}},
		{"scope": "subset"}, {"scope": "subset", "scope_ref": "x", "mode": "production"}, {"sql": "SELECT 1"},
	} {
		edited := maps.Clone(cfg)
		maps.Copy(edited, change)
		if _, err := ParseJob(encoded(t, edited)); err == nil {
			t.Fatal("bad job accepted", change)
		}
	}
	if _, err := ParseJob(append([]byte(`{"phase":"predict",`), encoded(t, cfg)[1:]...)); err == nil {
		t.Fatal("duplicate key")
	}
}

type fakeGateway struct {
	launches, kills int
	lost            bool
	remote          Status
}

func (g *fakeGateway) Start(_ context.Context, j Job) (string, error) {
	g.launches++
	if g.lost {
		return "", context.DeadlineExceeded
	}
	return g.remote.RemoteID, nil
}
func (g *fakeGateway) Lookup(context.Context, string, string) (Status, error) { return g.remote, nil }
func (g *fakeGateway) Kill(_ context.Context, _ string, id string) error {
	if id != g.remote.RemoteID {
		return errors.New("wrong target")
	}
	g.kills++
	return nil
}

func write(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func harness(t *testing.T) (*Coordinator, *fakeGateway, object) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	cfg := Config{Root: dir, Jar: filepath.Join(dir, "worker.jar"), Grant: "grant", Feature: "features", FullScope: "scope",
		Queue: "trial", Submit: "/bin/spark-submit", Gateway: "/bin/gateway", Expires: now.Add(time.Hour)}
	g := &fakeGateway{remote: Status{"application_1234_56", "running"}}
	c := &Coordinator{Store: db, Config: cfg, Gateway: g, Now: func() time.Time { return now }}
	j := asset(t)
	j["buckets"] = []int{0, 7}
	for name, ref := range map[string]string{"plan": j["plan_ref"].(string), "input": j["input_ref"].(string), "model": j["model_ref"].(string),
		"budget": j["budget_ref"].(string), "feature": cfg.Feature, "grant": cfg.Grant, "scope": cfg.FullScope, "code": "worker.jar"} {
		refBody := object{"role": name}
		if name == "plan" {
			refBody = object{"grant_ref": cfg.Grant, "feature_ref": cfg.Feature, "scope_ref": cfg.FullScope}
		}
		if name == "budget" {
			refBody = object{"max_buckets": 512, "max_rows": 2000}
		}
		raw := encoded(t, refBody)
		j[name+"_digest"] = digest(raw)
		write(t, filepath.Join(dir, ref), raw)
	}
	return c, g, j
}

func produce(t *testing.T, c *Coordinator, j Job) object {
	t.Helper()
	out := filepath.Join(c.Config.Root, j.Output)
	var roles []Part
	for _, name := range c.Config.roles(j.Phase) {
		for _, i := range j.Buckets {
			p := Part{Role: name, Bucket: i, Path: fmt.Sprintf("%s/%d.json", name, i)}
			entries := []child{}
			if i == 0 {
				var buf bytes.Buffer
				type fact struct{ ID string }
				if err := parquet.Write(&buf, []fact{{ID: "test"}}); err != nil {
					t.Fatal(err)
				}
				p.Rows, p.Bytes = 1, int64(buf.Len())
				entries = append(entries, child{Name: "part.parquet", Digest: digest(buf.Bytes()), Rows: 1, Bytes: p.Bytes})
				write(t, filepath.Join(out, name, "part.parquet"), buf.Bytes())
			}
			raw := encoded(t, entries)
			write(t, filepath.Join(out, p.Path), raw)
			p.Digest = digest(raw)
			roles = append(roles, p)
		}
	}
	r := object{"format": 1, "attempt_id": j.AttemptID, "phase": j.Phase, "fingerprint": j.Fingerprint, "roles": roles, "metrics_ref": "stats", "counts": object{"processed": 1}}
	write(t, filepath.Join(out, "stats"), []byte("{}"))
	write(t, filepath.Join(out, "result.json"), encoded(t, r))
	return r
}

func TestReconcileLostSubmit(t *testing.T) {
	c, g, spec := harness(t)
	g.lost = true
	raw := encoded(t, spec)
	a, err := c.Submit(t.Context(), raw)
	if !errors.Is(err, ErrReconcile) || a.State != "reconciling" {
		t.Fatal(err, a)
	}
	if _, err = c.Submit(t.Context(), raw); err != nil || g.launches != 1 {
		t.Fatal("submitted twice", err)
	}
	edited := maps.Clone(spec)
	edited["buckets"] = "all"
	if _, err = c.Submit(t.Context(), encoded(t, edited)); err == nil || g.launches != 1 {
		t.Fatal("idempotency")
	}
	a, err = c.Poll(t.Context(), a.ID)
	if err != nil || a.State != "running" || a.RemoteID != g.remote.RemoteID {
		t.Fatal(err, a)
	}
	g.remote.State = "succeeded"
	if _, err = c.Poll(t.Context(), a.ID); !errors.Is(err, ErrReconcile) {
		t.Fatal("no result", err)
	}
	j, err := ParseJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	result := produce(t, c, j)
	a, err = c.Poll(t.Context(), a.ID)
	if err != nil || a.State != "succeeded" {
		t.Fatal(a, err)
	}
	verified, err := c.Result(t.Context(), a.ID)
	if err != nil || len(verified.Parts) != 6 {
		t.Fatal(verified, err)
	}
	parts := result["roles"].([]Part)
	for _, patch := range []func([]Part){
		func(v []Part) { v[0].Path = "../invalid" },
		func(v []Part) { v[0].Path = v[1].Path },
		func(v []Part) { v[0].Bucket = 7 },
		func(v []Part) { v[0].Bucket = 1 },
		func(v []Part) { v[0].Role = "extra" },
		func(v []Part) { v[0].Rows = -1 },
	} {
		broken := slices.Clone(parts)
		patch(broken)
		result["roles"] = broken
		if _, err = ParseResult(j, c.Config.roles(j.Phase), bytes.NewReader(encoded(t, result))); err == nil {
			t.Fatal("corrupt role")
		}
	}
	result["roles"] = parts[1:]
	if _, err = ParseResult(j, c.Config.roles(j.Phase), bytes.NewReader(encoded(t, result))); err == nil {
		t.Fatal("missing role")
	}
	write(t, filepath.Join(c.Config.Root, j.Output, "candidates", "part.parquet"), []byte("tampered"))
	if _, err = c.Result(t.Context(), a.ID); err == nil {
		t.Fatal("tampered result")
	}
}

func TestGatewayCancellationAndAuthorization(t *testing.T) {
	c, g, spec := harness(t)
	spec["mode"] = "production"
	if _, err := c.Submit(t.Context(), encoded(t, spec)); err == nil || g.launches != 0 {
		t.Fatal("production bypass")
	}
	c.Config.ApprovedModel = spec["model_digest"].(string)
	if _, err := c.Submit(t.Context(), encoded(t, spec)); err == nil || g.launches != 0 {
		t.Fatal("config is not model approval")
	}
	spec["mode"] = "experiment"
	raw := encoded(t, spec)
	attempt, err := c.Submit(t.Context(), raw)
	if err != nil || attempt.RemoteID != g.remote.RemoteID || attempt.State != "submitted" {
		t.Fatal(attempt, err)
	}
	attempt, err = c.Cancel(t.Context(), attempt.ID)
	if err != nil || g.kills != 1 || attempt.State != "reconciling" {
		t.Fatal(attempt, err)
	}
	g.remote.State = "cancelled"
	attempt, err = c.Poll(t.Context(), attempt.ID)
	if err != nil || attempt.State != "cancelled" {
		t.Fatal(attempt, err)
	}
	if _, err = c.Cancel(t.Context(), attempt.ID); err != nil || g.kills != 1 {
		t.Fatal("cancel replay")
	}
	j, err := ParseJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	args, err := (Commands{Config: c.Config}).args(j)
	if err != nil || !slices.Contains(args, "spark.yarn.tags="+attempt.ID) || !slices.Contains(args, j.EnvelopeDigest) || !slices.Contains(args, "org.readyrec.batch.Main") {
		t.Fatal(args, err)
	}
	c.Config.Queue = "trial --conf bad"
	if _, err := (Commands{Config: c.Config}).args(j); err == nil {
		t.Fatal("invalid queue")
	}
}
