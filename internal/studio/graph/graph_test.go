package graph

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"readyrec/internal/studio/core"
)

var testSite = site{Alias: "gateway", Env: "/private/config", Java: "/java", Database: "sandbox", Prefix: "public"}

func testPlan() Plan {
	p := Plan{ID: core.ID("p"), Site: digest(testSite), Worker: hash(worker), Expires: time.Now().UTC().Add(time.Minute)}
	p.Rows, p.Cores, p.Executors, p.Memory = 1000000, 1, 2, 2048
	p.Config.Name, p.Config.VersionName, p.Config.Algorithm = "private-name", "private-version", "rank_lr"
	p.Config.Params.TopK, p.Config.Params.Timeout = 20, 300
	p.Digest = p.sealed()
	return p
}

func step(t *testing.T, j *record, action string) {
	t.Helper()
	a := Action{Revision: j.Revision, Digest: j.Digest, Reason: "private-opinion", Destination: Destination{"user", "1998-04-23", "home", "yyyy-MM-dd"}}
	if err := j.apply(action, a); err != nil {
		t.Fatal(action, err)
	}
	if err := j.apply(action, a); err == nil {
		t.Fatal("stale revision accepted", action)
	}
}
func event(j record) result {
	return result{ID: j.ID, Phase: j.Phase, Attempt: j.Attempt, App: fmt.Sprintf("application_42_%d", len(j.Applications)+1), Metrics: metrics{"total_ms": 1, "tasks": 1}, Model: j.ModelDigest, Output: j.OutputDigest}
}
func trainEvent(j record) result {
	r := event(j)
	r.Model = hash([]byte("model"))
	r.Metrics["rows"], r.Metrics["train_rows"], r.Metrics["valid_rows"], r.Metrics["test_rows"] = 1000000, 800030, 99970, 100000
	return r
}
func TestApprovalPredictionAndHive(t *testing.T) {
	j := newJob(testPlan(), testSite, false)
	if j.apply("predict", Action{Revision: 1, Digest: j.Digest}) == nil {
		t.Fatal("unapproved prediction")
	}
	r := trainEvent(j)
	j.observe("APP " + r.App + "\nRUNNING")
	wrong := r
	wrong.App = "application_42_99"
	if j.accept(wrong) == nil || len(j.Applications) != 1 {
		t.Fatal("wrong app")
	}
	if err := j.accept(r); err != nil {
		t.Fatal(err)
	}
	step(t, &j, "approve")
	step(t, &j, "predict")
	r = event(j)
	r.Output = hash([]byte("output"))
	r.Rows = [][]string{{"U1", "M1", "1", "0.53", "RANK_LR"}}
	r.Metrics["subjects"], r.Metrics["result_rows"], r.Metrics["empty"], r.Metrics["short"] = 2, 1, 1, 2
	if err := j.accept(r); err != nil {
		t.Fatal(err)
	}
	if j.Metrics["total_ms"] != 2 || j.Metrics["tasks"] != 2 {
		t.Fatal(j.Metrics)
	}
	step(t, &j, "publish")
	for _, d := range []Destination{{"evil", "2026-02-01", "home", "yyyyMMdd"}, {"user", "2026-02-30", "home", "yyyyMMdd"}, {"user", "2026-02-01", "x' or 1=1", "yyyyMMdd"}} {
		if j.apply("deliver", Action{Revision: j.Revision, Digest: j.Digest, Destination: d}) == nil {
			t.Fatal("unexpected target", d)
		}
	}
	step(t, &j, "deliver")
	delivery := j.DeliveryID
	if j.apply("cancel", Action{Revision: j.Revision, Digest: j.Digest}) == nil {
		t.Fatal("cancel during write")
	}
	j.observe("STOP deliver")
	step(t, &j, "retry")
	if delivery != j.DeliveryID {
		t.Fatal("delivery identity changed")
	}
	for _, phase := range []string{"deliver", "check"} {
		if phase == "check" {
			step(t, &j, "check")
		}
		r = event(j)
		r.Metrics["subjects"], r.Metrics["result_rows"] = 1, 1
		r.Delivery = j.DeliveryID
		r.Rows = [][]string{append(append([]string{}, j.Preview[0]...), j.TrainID, j.PredictID, "1")}
		r.SQL = j.previewSQL()
		if !strings.Contains(r.SQL, "WHERE `biz_date`='1998-04-23' AND `scene`='home'") {
			t.Fatal(r.SQL)
		}
		invalid := r
		invalid.SQL = strings.Replace(r.SQL, "'home'", "'other'", 1)
		if j.accept(invalid) == nil {
			t.Fatal("wrong partition")
		}
		invalid = r
		invalid.Rows = [][]string{append([]string{}, r.Rows[0]...)}
		invalid.Rows[0][1] = "wrong item"
		if j.accept(invalid) == nil {
			t.Fatal("wrong preview")
		}
		if err := j.accept(r); err != nil {
			t.Fatal(err)
		}
		if j.State != "delivered" || j.Receipt.DeliveryID != delivery || j.Receipt.Count != 1 || j.Receipt.Subjects != 1 {
			t.Fatal(j.Receipt)
		}
	}
	if len(j.Applications) != 4 {
		t.Fatal(j.Applications)
	}
}
func TestUncertaintyCancelAndReplay(t *testing.T) {
	j := newJob(testPlan(), testSite, false)
	r := trainEvent(j)
	j.observe("UNKNOWN")
	step(t, &j, "retry")
	if j.Attempt != r.Attempt {
		t.Fatal("ambiguous outcome created a new attempt")
	}
	j.observe("APP " + r.App + "\nRUNNING")
	step(t, &j, "cancel")
	b, _ := json.Marshal(r)
	j.observe("RESULT " + string(b))
	if j.State != "cancelled" || j.ModelDigest != "" {
		t.Fatal("late result published")
	}
	step(t, &j, "retry")
	if j.Attempt == r.Attempt || j.accept(r) == nil {
		t.Fatal("stale result")
	}
	r = trainEvent(j)
	if err := j.accept(r); err != nil {
		t.Fatal(err)
	}
	step(t, &j, "reject")
	if j.apply("predict", Action{Revision: j.Revision, Digest: j.Digest}) == nil {
		t.Fatal("prediction after rejection")
	}
}

func TestBenchmarkNeedsAllUniqueComparableSamples(t *testing.T) {
	j := newJob(testPlan(), testSite, true)
	r := event(j)
	for _, n := range []float64{100000, 1000000, 1800000} {
		for round := 1; round <= 3; round++ {
			for a := 0; a < 3; a++ {
				r.Benchmarks = append(r.Benchmarks, metrics{"rows": n, "round": float64(round), "algorithm": float64(a), "subjects": 943 * n / 100000, "result_rows": 14541 * n / 100000, "short": 940 * n / 100000, "empty": 0, "features_ms": 10, "fit_ms": 20, "predict_ms": 30, "total_ms": 60, "tasks": 100})
			}
		}
	}
	b, _ := json.Marshal(r.Benchmarks[:4])
	j.observe("RUNNING\nPROGRESS " + string(b))
	if len(j.Benchmarks) != 4 {
		t.Fatal("lost progress")
	}
	r.Benchmarks[0]["total_ms"] = 2
	if j.accept(r) == nil {
		t.Fatal("mutated sample")
	}
	r.Benchmarks[0]["total_ms"] = 60
	r.Benchmarks[26]["round"] = 2
	if j.accept(r) == nil {
		t.Fatal("duplicate sample")
	}
	r.Benchmarks[26]["round"] = 3
	if err := j.accept(r); err != nil || j.State != "benchmarked" {
		t.Fatal(err)
	}
}

func TestRecoveryResumesOnlyOriginalAttempt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := core.Open(t.TempDir() + "/store")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	j := newJob(testPlan(), testSite, false)
	r := trainEvent(j)
	j.observe("APP " + r.App + "\nRUNNING")
	j.AttemptApp, j.RemoteSeen = "", false // earlier schema
	if err := st.Create(ctx, "project", kind, j.ID, j); err != nil {
		t.Fatal(err)
	}
	s := service{ctx: ctx, st: st}
	s.invoke = func(_ context.Context, job record, mode string, payload []byte) (string, error) {
		if mode != "status" || job.Attempt != j.Attempt || job.AttemptApp != r.App || len(payload) != 0 {
			t.Errorf("unexpected replay %s", mode)
		}
		b, _ := json.Marshal(r)
		return "APP " + r.App + "\nRESULT " + string(b), nil
	}
	if err = s.recover(); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	if err = st.Get(ctx, "project", kind, j.ID, &j); err != nil || j.State != "trained" || s.active != "" || len(j.Applications) != 1 {
		t.Fatal(err, j.State)
	}
}

func TestHTTPIsolationAndVersionLock(t *testing.T) {
	st, err := core.Open(t.TempDir() + "/store")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	j := newJob(testPlan(), testSite, false)
	if err = j.accept(trainEvent(j)); err != nil {
		t.Fatal(err)
	}
	s := service{ctx: ctx, st: st, g: gateway{site: testSite, code: j.Plan.Worker}}
	for _, o := range []struct {
		k, id string
		v     any
	}{{kind, j.ID, j}, {"spark_version", digest([]string{j.Plan.Config.Name, j.Plan.Config.VersionName}), j.ID}, {"spark_plan", j.Plan.ID, j.Plan}} {
		if err = st.Create(ctx, "p1", o.k, o.id, o.v); err != nil {
			t.Fatal(err)
		}
	}
	post := func(project, op string, v any, code int) {
		t.Helper()
		b, _ := json.Marshal(v)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", bytes.NewReader(b))
		r.SetPathValue("project_id", project)
		r.SetPathValue("id", j.ID)
		r.SetPathValue("action", op)
		if op == "submit" {
			s.submit(w, r)
		} else {
			s.action(w, r)
		}
		if w.Code != code {
			t.Fatalf("%s %d: %s", op, w.Code, w.Body)
		}
	}
	plan := map[string]string{"plan_id": j.Plan.ID, "digest": j.Plan.Digest}
	post("p1", "submit", plan, 200)
	post("p2", "submit", plan, 409)
	post("p1", "submit", map[string]string{"plan_id": j.Plan.ID, "digest": j.Digest}, 409)
	a := Action{Revision: j.Revision, Digest: j.Digest, Reason: "verified"}
	post("p2", "approve", a, 404)
	post("p1", "approve", a, 200)
	post("p1", "approve", a, 409)
	post("p1", "deliver", map[string]string{"sql": "SELECT 1"}, 422)
}

func TestNoFreeTextInPredictionPackage(t *testing.T) {
	j := newJob(testPlan(), testSite, false)
	if err := j.accept(trainEvent(j)); err != nil {
		t.Fatal(err)
	}
	step(t, &j, "approve")
	step(t, &j, "predict")
	payload, err := pack(gateway{site: testSite}, j, "")
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	h, err := tr.Next()
	if err != nil || h.Name != "request.json" || h.Mode != 0600 {
		t.Fatal(h, err)
	}
	raw, err := io.ReadAll(tr)
	if err != nil || strings.Contains(string(raw), "private-") {
		t.Fatal("package carries local metadata")
	}
	var req packet
	if json.Unmarshal(raw, &req) != nil || req.Train != j.TrainID || req.Model != j.ModelDigest || req.Attempt != j.Attempt {
		t.Fatal("wrong model")
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Fatal("prediction bundle includes training inputs")
	}
}
func TestResourceAndGraphLimits(t *testing.T) {
	p := testPlan()
	if err := validate(p.Request); err != nil {
		t.Fatal(err)
	}
	for _, f := range []func(*Request){
		func(r *Request) { r.Rows++ }, func(r *Request) { r.Executors = 20 }, func(r *Request) { r.Memory = 8192 },
		func(r *Request) { r.Cores = 0 }, func(r *Request) { r.Config.Params.Epochs = 201 }, func(r *Request) { r.Config.Algorithm = "unregistered" },
	} {
		r := p.Request
		f(&r)
		if validate(r) == nil || reflect.DeepEqual(r, p.Request) {
			t.Fatal("unsafe request")
		}
	}
}

func TestConfigurationRejectsWrongQueueAndSymlinks(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".rr-private", 0700); err != nil {
		t.Fatal(err)
	}
	creds := ".rr-private/cluster.env"
	hive := ".rr-private/hive.env"
	install := func(file, raw string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	config := "RR_SSH=test RR_ENV=/etc/test RR_JAVA_HOME=/jdk RR_QUEUE="
	install(creds, config+"other")
	install(hive, "RR_HIVE_DATABASE=test RR_HIVE_PREFIX=example")
	if _, err := configuration(t.Context()); err == nil {
		t.Fatal("wrong queue")
	}
	install(creds, config+"default")
	g, err := configuration(t.Context())
	if err != nil || g.Alias != "test" || !hashRE.MatchString(g.code) || len(g.sources["StudioGraph.scala"]) == 0 {
		t.Fatal(err)
	}
	if err = os.Rename(creds, "config"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("../config", creds); err != nil {
		t.Fatal(err)
	}
	if _, err := configuration(t.Context()); err == nil {
		t.Fatal("unsafe link")
	}
}
func TestFrozenTimeFolds(t *testing.T) {
	p := testPlan()
	p.Folds = map[string]int{"train": 800030, "valid": 99970, "test": 100000}
	p.Digest = p.sealed()
	j := newJob(p, testSite, false)
	r := trainEvent(j)
	r.Metrics["valid_rows"]--
	r.Metrics["train_rows"]++
	if j.accept(r) == nil {
		t.Fatal("valid row leaked into training")
	}
	if err := j.accept(trainEvent(j)); err != nil {
		t.Fatal(err)
	}
}

func TestProgressDoesNotExposeDriverMessages(t *testing.T) {
	j := newJob(testPlan(), testSite, false)
	j.observe("RUNNING\nSTEP features")
	lines := len(j.Logs)
	j.observe("RUNNING\nSTEP features\nSTEP deliver\nSTEP private_path")
	if len(j.Logs) != lines || j.Stage != "构建特征并核对时间切分" {
		t.Fatal(j.Logs)
	}
	j.observe("RUNNING\nSTEP fit")
	if len(j.Logs) != lines+1 || j.Stage != "拟合模型并评估" {
		t.Fatal(j.Logs)
	}
}
