package batch

import (
	"context"

	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"readyrec/internal/dataset/history"
	"readyrec/internal/engine/course"
	"readyrec/internal/jobs"
	"readyrec/internal/store"
	"readyrec/internal/store/batchdb"
	"readyrec/internal/testutil/coursefixture"
)

const demo = "../../../docs/reference/examples/course_home"

type input struct {
	history.Prepare
	Plan json.RawMessage `json:"model_plan"`
}

func sample(t *testing.T) (*Service, input) {
	t.Helper()
	config := filepath.Join(demo, "task.json")
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	var task input
	if err = json.Unmarshal(raw, &task); err != nil {
		t.Fatal(err)
	}
	task.Source.Driver = "local"
	task.Execution.Features = "go"
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Store: db, Slot: &jobs.Slot{}, ConfigPath: config, Now: func() time.Time { return task.Source.At.Add(time.Hour) }, SubjectKey: func(id string) string { return "subject/" + id }}
	t.Cleanup(func() {
		s.Slot.Stop()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return s, task
}

func call(t *testing.T, s *Service, op, id, key string, body any) map[string]any {
	t.Helper()
	value, err := s.Do(t.Context(), op, id, "admin", key, json.RawMessage(encode(body)))
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	var result map[string]any
	if err = json.Unmarshal([]byte(encode(value)), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func run(t *testing.T, s *Service, name, key string, body any) map[string]any {
	t.Helper()
	accepted := call(t, s, "create"+name, "", key, body)
	id := accepted[strings.ToLower(name)+"_id"].(string)
	s.Slot.Wait()
	done := call(t, s, "read"+name, id, "", nil)
	if done["status"] != "ready" {
		t.Fatalf("%s not ready: %v", name, done)
	}
	return done
}

func fit(t *testing.T, d input, id, kind string) course.Fit {
	t.Helper()
	f := course.Fit{Kind: kind, K: 20}
	if err := json.Unmarshal(d.Plan, &f.Plan); err != nil {
		t.Fatal(err)
	}
	f.Plan.DatasetID = id
	f.Cutoff = f.Plan.Split.Train
	if kind == "production" {
		f.Cutoff = d.Source.At
	}
	return f
}

func TestFixture(t *testing.T) {
	s, d := sample(t)
	ctx := t.Context()
	dataset := run(t, s, "Dataset", "demo", d.Prepare)
	id := dataset["dataset_id"].(string)
	if got := run(t, s, "Dataset", "demo", d.Prepare)["dataset_id"]; got != id {
		t.Fatal("idempotency")
	}
	mutated := d.Prepare
	mutated.Source.Until = mutated.Source.Until.Add(time.Hour)
	if _, err := s.Do(ctx, "createDataset", "", "admin", "demo", json.RawMessage(encode(mutated))); err == nil || err.Error() != "IDEMPOTENCY_CONFLICT" {
		t.Fatal(err)
	}
	f := fit(t, d, id, "experiment")
	result := run(t, s, "Model", "experiment", f)
	report := map[string]course.Report{}
	if err := json.Unmarshal([]byte(encode(result["report"])), &report); err != nil {
		t.Fatal(err)
	}
	r := report["home"]
	if r.Eligible != 1 || r.Metrics["mrr_at_20"] != 0.5 || r.Metrics["ndcg_at_20"] < 0.6309 || r.Metrics["ndcg_at_20"] > 0.631 {
		t.Fatalf("evaluation: %+v", r)
	}
	got := replay(t, s, d, f, result["model_id"].(string))
	raw, err := os.ReadFile(filepath.Join(demo, "expected.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != got {
		t.Fatalf("expected %s, got %s", raw, got)
	}
	prod := run(t, s, "Model", "production", fit(t, d, id, "production"))
	req := map[string]any{"action": "approve", "expected_generation": 0, "digest": prod["digest"]}
	if _, err = s.Do(ctx, "reviewModel", prod["model_id"].(string), "admin", "", json.RawMessage(encode(req))); err == nil || err.Error() != "HISTORY_UNPROVEN" {
		t.Fatal("fixture approval", err)
	}
}

func replay(t *testing.T, s *Service, d input, f course.Fit, modelID string) string {
	t.Helper()
	ctx := t.Context()
	job := &task{Row: batchdb.Row{Data: f.Plan.DatasetID}, p: d.Prepare}
	data, err := s.snapshot(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	weights, err := s.weights(ctx, modelID, f)
	if err != nil {
		t.Fatal(err)
	}
	at := d.Source.At.UnixMicro()
	items, err := data.catalog.at(at)
	if err != nil {
		t.Fatal(err)
	}
	index := course.NewIndex(items, nil, weights["home"], d.Separators())
	rows := map[string]course.Result{}
	err = data.walk(ctx, job, at, func(i int, u history.Version, events []history.Event) error {
		rows[u.Key] = index.Resolve(d.Prepare, f, "home", u.Tags, d.Positive(events, at, at, f.Plan.History.Gap), 20)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("sample_id,rank_no,item_id,reason\n")
	for i := 1; i <= 7; i++ {
		id := fmt.Sprintf("U%03d", i)
		r := rows[id]
		for j, item := range r.Items {
			fmt.Fprintf(&b, "%s,%d,%s,%s\n", id, j+1, item, r.Reasons[j])
		}
	}
	return b.String()
}

func TestApprovedModel(t *testing.T) {
	s, d := sample(t)
	s.ConfigPath = coursefixture.Register(t, demo, &d.Prepare)
	ctx := context.Background()
	dataset := run(t, s, "Dataset", "prepare", d.Prepare)
	id := dataset["dataset_id"].(string)
	experiment := run(t, s, "Model", "experiment", fit(t, d, id, "experiment"))
	production := fit(t, d, id, "production")
	production.Baseline = experiment["model_id"].(string)
	m := run(t, s, "Model", "prod", production)
	mid := m["model_id"].(string)
	pred := predict{Model: mid, Dataset: id, At: d.Source.At, Scenes: []string{"home"}, K: 20}
	if _, err := s.Do(ctx, "createBuild", "", "admin", "score", json.RawMessage(encode(pred))); err == nil {
		t.Fatal("unapproved build")
	}
	review := map[string]any{"action": "approve", "expected_generation": 0, "digest": m["digest"]}
	if v := call(t, s, "reviewModel", mid, "", review); v["approval"] != "approved" {
		t.Fatal(v)
	}
	b := run(t, s, "Build", "score", pred)
	bid := b["build_id"].(string)
	if err := s.Verify(ctx, bid); err != nil {
		t.Fatal(err)
	}
	sample := call(t, s, "preview", "", "", map[string]any{"build_id": bid, "scene": "home", "subject_id": "U001", "top_k": 20})
	if strings.Contains(encode(sample), "C004") {
		t.Fatal("seen", sample)
	}
	users := 0
	err := s.Export(ctx, bid, "home", 20, func(id string, items, reasons []string) error {
		users++
		if len(items) != len(reasons) || len(items) > 20 {
			t.Error(id, items)
		}
		return nil
	})
	if err != nil || users != 7 {
		t.Fatal(err, users)
	}
	review["action"] = "revoke"
	if _, err = s.Do(ctx, "reviewModel", mid, "admin", "", json.RawMessage(encode(review))); err == nil || err.Error() != "STALE_GENERATION" {
		t.Fatal(err)
	}
	review["expected_generation"] = 1
	if v := call(t, s, "reviewModel", mid, "", review); v["approval"] != "revoked" {
		t.Fatal(v)
	}
	if err = s.Verify(ctx, bid); err == nil {
		t.Fatal("revoked build reusable")
	}
}

func TestExpiredAtSeal(t *testing.T) {
	s, d := sample(t)
	s.ConfigPath = coursefixture.Register(t, demo, &d.Prepare)
	// 前两次读时钟分别发生在受理和事务登记，完成计算时已越过授权截止。
	calls := 0
	s.Now = func() time.Time {
		calls++
		if calls <= 2 {
			return d.Source.At
		}
		return d.Source.Until
	}
	accepted := call(t, s, "createDataset", "", "expiring", d.Prepare)
	s.Slot.Wait()
	job := call(t, s, "readDataset", accepted["dataset_id"].(string), "", nil)
	if job["status"] != "failed" || job["error"].(map[string]any)["code"] != "EXPIRED" {
		t.Fatal(job)
	}
	var count int
	if err := s.Store.Read.QueryRow("SELECT COUNT(*) FROM manifests").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestAnswerWindow(t *testing.T) {
	_, d := sample(t)
	d.Source.Days = 1
	start := d.Source.At.UnixMicro()
	end := start + (3 * 24 * time.Hour).Microseconds()
	events := []history.Event{
		{At: start - 1, Item: "before"},
		{At: start, Item: "first"},
		{At: end - 1, Item: "late", Known: end + 1},
		{At: end, Item: "after"},
	}
	for i := range events {
		events[i].Action = d.Samples.Positive[0]
	}
	answers := d.PositiveBetween(events, start, end, end, 30)
	if len(answers) != 1 || answers[0].Item != "first" {
		t.Fatal(answers)
	}
}
