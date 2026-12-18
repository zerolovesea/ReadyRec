package graph

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/trainer"
)

func chainPlan() Plan {
	p := testPlan()
	p.Config.FeatureVersion = "fv"
	p.Config.Params.Pool = 40
	n := func(id, stage, model string, inputs ...string) CascadeNode {
		c := p.Config
		c.Name, c.Algorithm = id, model
		if inputs == nil {
			inputs = []string{}
		}
		return CascadeNode{ID: id, Stage: stage, Config: c, Inputs: inputs, Weight: 1, Limit: 20, Executors: 2, Cores: 1, Memory: 2048}
	}
	p.Cascade = &Cascade{Nodes: []CascadeNode{n("a", "recall", "popular"), n("b", "recall", "content"), n("c", "coarse", "rank_fm", "a", "b"), n("d", "rank", "rank_lr", "c"), n("e", "rerank", "rank_lr", "d", "b")}}
	p.Cascade.Nodes[0].Executors = 1
	p.Cascade.Nodes[0].Config.Params.Pool = 30
	p.Cascade.Nodes[0].Limit = 30
	p.Cascade.Nodes[0].Weight = .5
	p.Input = hash([]byte("input"))
	p.Digest = p.sealed()
	return p
}
func TestCascadeDAG(t *testing.T) {
	p := chainPlan()
	a := p.Cascade.Nodes
	a[0], a[4] = a[4], a[0]
	if err := p.orderCascade(); err != nil || a[4].ID != "e" {
		t.Fatal(err)
	}
	for i, bad := range []func([]CascadeNode){
		func(n []CascadeNode) { n[0].ID = n[1].ID },
		func(n []CascadeNode) { n[0].Inputs = []string{"e"} },
		func(n []CascadeNode) { n[2].Inputs = []string{"b", "b", "a"} },
		func(n []CascadeNode) { n[2].Inputs = []string{"d", "b", "a"} },
		func(n []CascadeNode) { n[2].Inputs = []string{"other", "b", "a"} },
		func(n []CascadeNode) { n[2].Inputs = []string{"b"} },
		func(n []CascadeNode) { n[0].Config.Algorithm = "linear" },
		func(n []CascadeNode) { n[3].Config.FeatureVersion = "another" },
		func(n []CascadeNode) { n[2].Memory = 16 },
		func(n []CascadeNode) { n[1].Weight = 0 },
		func(n []CascadeNode) { n[4].Limit = 7 },
		func(n []CascadeNode) { n[3].Diversity = .5 },
		func(n []CascadeNode) { n[3].Config.Algorithm = "torch_multiscene" },
		func(n []CascadeNode) { n[3].Config.Algorithm = "torch_hinet" },
		func(n []CascadeNode) { n[4].Config.Params.Pool = 3 },
	} {
		p = chainPlan()
		bad(p.Cascade.Nodes)
		if err := p.orderCascade(); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
}

func TestCascadeAdvancedGPUModels(t *testing.T) {
	for _, retrieval := range []string{"torch_hstu", "torch_generative", "torch_llm4rec"} {
		p := chainPlan()
		nodes := p.Cascade.Nodes
		nodes[0].Config.Algorithm = retrieval
		nodes[2].Config.Algorithm = "torch_wukong"
		nodes[3].Config.Algorithm = "torch_stem"
		nodes[4].Config.Algorithm, p.Config.Algorithm = "torch_hinet", "torch_hinet"
		if err := p.orderCascade(); err != nil {
			t.Fatal(retrieval, err)
		}
	}
}

func receive(t *testing.T, j *record, r result) {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	j.observe("RESULT " + string(b))
	if j.Error != "" {
		t.Fatal(j.Error)
	}
	// Rehydrate after every step, as happens when resuming after a restart.
	b, err = json.Marshal(j)
	*j = record{}
	if err != nil || json.Unmarshal(b, j) != nil {
		t.Fatal(err)
	}
}
func TestCascadePreviewUsesNodeLimit(t *testing.T) {
	j := record{candidates: &candidateStep{Limit: 20}}
	j.Plan.Config.Params.TopK = 5
	for _, c := range []struct {
		rank        int
		final, want bool
	}{{6, false, true}, {20, false, true}, {21, false, false}, {6, true, false}, {5, true, true}} {
		j.candidates.Final = c.final
		if j.validPrediction([]string{"s", "i", strconv.Itoa(c.rank), "0.3", "POPULAR@hot"}) != c.want {
			t.Fatalf("unexpected preview validation for %+v", c)
		}
	}
}
func TestCascadeLifecycle(t *testing.T) {
	plan := chainPlan()
	if err := plan.orderCascade(); err != nil {
		t.Fatal(err)
	}
	j := newJob(plan, testSite, false)
	for i, n := range plan.Cascade.Nodes {
		sub, err := j.workerRecord()
		if err != nil || sub.Plan.Config.Name != n.ID || sub.Plan.Executors != n.Executors || sub.Plan.sealed() != sub.Plan.Digest || sub.Plan.Cascade != nil {
			t.Fatal(i, err)
		}
		if i == 2 {
			prev := j.Artifacts[1]
			j.observe("STOP fit")
			if j.State != "failed" || j.NodeRuns[i].State != "failed" {
				t.Fatal("failed node lost")
			}
			step(t, &j, "retry")
			if j.Artifacts[1] != prev || j.Attempt == sub.Attempt || j.Cursor != i {
				t.Fatal("retry replayed predecessors")
			}
			sub, err = j.workerRecord()
			if err != nil {
				t.Fatal(err)
			}
		}
		out := trainEvent(sub)
		out.Metrics["test/auc"] = .8
		receive(t, &j, out)
		if j.NodeRuns[i].State != "trained" || j.NodeRuns[i].TrainApp != out.App {
			t.Fatal(i)
		}
		if i < 4 && j.State != "training" {
			t.Fatal("premature approval")
		}
	}
	if j.State != "trained" || j.ModelDigest == j.Artifacts[4].Model || j.Metrics["test/auc"] != 0 {
		t.Fatal("not a graph receipt")
	}
	saved := j.Artifacts[0]
	j.Artifacts[0].Model = hash([]byte("drift"))
	if j.boundNodes() {
		t.Fatal("changed model accepted")
	}
	j.Artifacts[0] = saved
	step(t, &j, "approve")
	step(t, &j, "predict")
	for i, n := range plan.Cascade.Nodes {
		sub, err := j.workerRecord()
		if err != nil || sub.TrainID != j.Artifacts[i].Train || len(sub.candidates.Inputs) != len(n.Inputs) {
			t.Fatal(i, err)
		}
		if i == 2 {
			edge := sub.candidates.Inputs[0]
			if edge.Weight != .5 || edge.Attempt != j.Artifacts[0].Predict || edge.Output != j.Artifacts[0].Output {
				t.Fatal(edge)
			}
		}
		out := event(sub)
		out.Output = hash([]byte("out" + strconv.Itoa(i)))
		out.Metrics["subjects"], out.Metrics["short"], out.Metrics["empty"], out.Metrics["result_rows"] = 2, 2, 1, 1
		out.Rows = [][]string{{"subject", "item", "1", ".1", "RANK_LR@a,c,d,e"}}
		if i == 0 {
			out.Metrics["empty"], out.Metrics["result_rows"] = 2, 0
			out.Rows = nil
		}
		receive(t, &j, out)
		if i < 4 && (j.State != "predicting" || j.Preview != nil) {
			t.Fatal("premature publication")
		}
	}
	if len(j.Applications) != 10 || j.State != "predicted" || j.Metrics["total_ms"] != 10 || j.Metrics["result_rows"] != 1 {
		t.Fatal(j.Metrics)
	}
	saved = j.Artifacts[4]
	j.Artifacts[4].Output = hash([]byte("unrelated"))
	if err := j.apply("publish", Action{Revision: j.Revision, Digest: j.Digest}); err == nil {
		t.Fatal("changed sink accepted")
	}
	j.Artifacts[4] = saved
	first := j.Artifacts[0]
	j.Artifacts[0].Predict = saved.Predict
	if j.boundNodes() {
		t.Fatal("reused upstream inference attempt accepted")
	}
	j.Artifacts[0] = first
	step(t, &j, "publish")
	step(t, &j, "deliver")
	for _, phase := range []string{"deliver", "check"} {
		if phase == "check" {
			step(t, &j, "check")
		}
		r := event(j)
		r.Delivery, r.SQL = j.DeliveryID, j.previewSQL()
		r.Rows = [][]string{append(j.Preview[0], j.TrainID, j.PredictID, "1")}
		r.Metrics["result_rows"], r.Metrics["subjects"] = 1, 1
		receive(t, &j, r)
	}
	if j.State != "delivered" || j.Receipt == nil || len(j.Applications) != 12 {
		t.Fatal(j.State)
	}
}
func TestCascadeGPUContract(t *testing.T) {
	p := chainPlan()
	p.Cascade.Nodes[1].Config.Algorithm = "torch_two_tower"
	p.Cascade.Nodes[3].Config.Algorithm = "torch_deepfm"
	p.NodeGPUs = map[string]*GPUInfo{"b": {Device: "GPU"}, "d": {Device: "GPU"}}
	p.Digest = p.sealed()
	j := newJob(p, testSite, false)
	for i := range j.Artifacts {
		j.Artifacts[i] = nodeArtifact{Train: "a_" + strings.Repeat(strconv.Itoa(i), 32), Model: hash([]byte("m")), Predict: "a_" + strings.Repeat(strconv.Itoa(i+5), 32), Output: hash([]byte("o"))}
	}
	j.TrainID, j.ModelDigest = j.Artifacts[4].Train, j.modelSet()
	j.start("predict")
	for _, idx := range []int{1, 3} {
		j.Cursor = idx
		sub, err := j.workerRecord()
		if err != nil || sub.Plan.GPU == nil || !trainer.IsTorch(sub.Plan.Config.Algorithm) {
			t.Fatal(err)
		}
		if idx == 3 {
			if _, err := gpuFiles(sub); err == nil {
				t.Fatal("missing candidate digest accepted")
			}
			sub.candidateDigest = hash([]byte("candidates"))
		}
		files, err := gpuFiles(sub)
		if err != nil {
			t.Fatal(err)
		}
		raw := string(files["request.json"])
		if strings.Contains(raw, "private-") || !strings.Contains(raw, `"external":`+strconv.FormatBool(idx == 3)) || strings.Contains(raw, "candidate_digest") != (idx == 3) {
			t.Fatal(raw)
		}
	}
}

// A restart during scoring must poll the recorded attempt, then submit only
// successors. In particular the model and both incoming edges belong to the
// current node, not to the output model shown on the parent job.
func TestCascadeRecoveryMidPrediction(t *testing.T) {
	st, err := core.Open(t.TempDir() + "/store")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	j := newJob(chainPlan(), testSite, false)
	for range j.Plan.Cascade.Nodes {
		w, err := j.workerRecord()
		if err != nil {
			t.Fatal(err)
		}
		receive(t, &j, trainEvent(w))
	}
	step(t, &j, "approve")
	step(t, &j, "predict")
	finish := func(w record) result {
		r := event(w)
		r.Output = hash([]byte(w.Attempt))
		r.Metrics["subjects"], r.Metrics["short"], r.Metrics["result_rows"] = 1, 1, 1
		r.Rows = [][]string{{"s", "i", "1", "0.6", "RANK_LR@a,b,c,d,e"}}
		return r
	}
	for range 2 {
		w, err := j.workerRecord()
		if err != nil {
			t.Fatal(err)
		}
		receive(t, &j, finish(w))
	}
	if err := st.Create(ctx, "project", kind, j.ID, j); err != nil {
		t.Fatal(err)
	}
	s := service{ctx: ctx, st: st, g: gateway{site: testSite, code: j.Plan.Worker}}
	next := 2
	s.invoke = func(_ context.Context, w record, mode string, payload []byte) (string, error) {
		if next > 4 || w.TrainID != j.Artifacts[next].Train || w.candidates == nil || w.candidates.ID != j.NodeRuns[next].ID {
			t.Error("wrong node after recovery")
			return "STOP predict", nil
		}
		if next == 2 {
			if mode != "status" || w.Attempt != j.Attempt || len(payload) != 0 || len(w.candidates.Inputs) != 2 || w.candidates.Inputs[1].Output != j.Artifacts[1].Output {
				t.Error("started a new attempt or lost an input on recovery")
			}
		} else if mode != "submit" || len(payload) == 0 || w.Attempt == j.Attempt {
			t.Error("did not submit new successor")
		}
		next++
		b, _ := json.Marshal(finish(w))
		return "RESULT " + string(b), nil
	}
	if err := s.recover(); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	var saved record
	if err := st.Get(ctx, "project", kind, j.ID, &saved); err != nil || saved.State != "predicted" || next != 5 || s.active != "" || !saved.boundNodes() || len(saved.Applications) != 10 {
		t.Fatal(err, saved.State, saved.Error, next)
	}
}

// A failed read-only connection check must not leave an unconfirmed attempt
// that prevents the user from submitting after the gateway is reachable.
func TestCascadeOfflineSubmission(t *testing.T) {
	st, err := core.Open(t.TempDir() + "/store")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	p := chainPlan()
	if err := st.Create(ctx, "project", "spark_plan", p.ID, p); err != nil {
		t.Fatal(err)
	}
	probes := 0
	s := service{ctx: ctx, st: st, g: gateway{site: testSite, code: p.Worker}, reachable: func(context.Context) bool { probes++; return false }}
	submit := func() int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"plan_id":"`+p.ID+`","digest":"`+p.Digest+`"}`))
		r.SetPathValue("project_id", "project")
		s.submit(w, r)
		return w.Code
	}
	if code := submit(); code != 503 || s.active != "" || probes != 1 {
		t.Fatal(code, s.active, probes)
	}
	var reserved int
	if err := st.DB.QueryRow("select count(*) from resources where kind in ('spark_graph','spark_version')").Scan(&reserved); err != nil || reserved != 0 {
		t.Fatal(err, reserved)
	}
	j := newJob(p, testSite, false)
	if err := st.Create(ctx, "project", kind, j.ID, j); err != nil {
		t.Fatal(err)
	}
	key := digest([]string{p.Config.Name, p.Config.VersionName})
	if err := st.Create(ctx, "project", "spark_version", key, j.ID); err != nil {
		t.Fatal(err)
	}
	if code := submit(); code != 200 || probes != 1 {
		t.Fatal("must return existing job even offline", code, probes)
	}
}
