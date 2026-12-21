package trainer

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"readyrec/internal/studio/data"
)

func uploadSnapshot(t *testing.T, m *http.ServeMux, parent, table, content string) data.Snapshot {
	t.Helper()
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	form.WriteField("parent_id", parent)
	form.WriteField("table", table)
	form.WriteField("mode", "replace")
	form.WriteField("independent", "true")
	file, err := form.CreateFormFile("file", table+".csv")
	if err != nil {
		t.Fatal(err)
	}
	file.Write([]byte(content))
	form.Close()
	req := httptest.NewRequest("POST", "/v3/projects/p/uploads", &b)
	req.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	m.ServeHTTP(w, req)
	var plan struct {
		ID     string `json:"plan_id"`
		Digest string `json:"digest"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &plan) != nil {
		t.Fatalf("upload %d %.300s", w.Code, w.Body.String())
	}
	var s data.Snapshot
	communicate(t, m, "POST", "snapshots", map[string]string{"plan_id": plan.ID, "digest": plan.Digest}, 201, &s)
	return s
}

func TestOutcomeWatermarkTruncatesSubmicrosecondClock(t *testing.T) {
	s, m := setup(t)
	data.Register(m, s, "")
	snap := uploadSnapshot(t, m, "", "outcomes", "user_id,event,y,ready\n"+
		"u1,1750000000,1,1750000100123456\n"+
		"u2,1750000000,1,1750000100123457\n")
	recipe := data.Recipe{User: "user_id", Time: "event", Label: "y", LabelReady: "ready", LabelKind: "binary", Threshold: .5}
	// A nanosecond-resolution clock is still just before the second label matures.
	asOf := time.Unix(1750000100, 123456999)
	rows, err := data.LoadOutcomes(t.Context(), s, "p", snap.ID, recipe, asOf)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].User != "u1" || rows[0].Known != asOf.UnixMicro() {
		t.Fatalf("unexpected mature labels: %+v", rows)
	}
}

func TestNewSnapshotPrediction(t *testing.T) {
	s, m := setup(t)
	data.Register(m, s, "")
	var csv strings.Builder
	csv.WriteString("user_id,item_id,event,x,y,ready,w\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&csv, "u%d,i%d,%d,%d,%d,%d,1\n", i, i, 1700000000+i, i%10, (i%10)/5, 1700000000+i)
	}
	train := uploadSnapshot(t, m, "", "train", csv.String())
	csv.Reset()
	csv.WriteString("user_id,item_id,event,x\n")
	for i := 0; i < 51; i++ {
		fmt.Fprintf(&csv, "%05d,i%d,%d,%d\n", i+1, i, 1750000050-i, 4+i%2)
	}
	next := uploadSnapshot(t, m, train.ID, "today", csv.String())
	bad := uploadSnapshot(t, m, next.ID, "bad", "user_id,item_id,event,z\n00001,i1,1750000000,4\n")

	// Labels arrive out of order. The later x values must not affect the original scores.
	backfill := uploadSnapshot(t, m, bad.ID, "outcomes", "user_id,item_id,event,x,y,ready,w\n00001,i0,1750000050,999,1,1750000100,1\n00051,i50,1750000000,-999,0,1750000100,1\n00002,i1,1750000049,999,1,,1\n")
	duplicate := uploadSnapshot(t, m, backfill.ID, "dups", "user_id,item_id,event,y,ready,w\n00001,i0,1750000050,1,1750000100,1\n00001,i0,1750000050,0,1750000100,1\n")
	for _, label := range []string{"binary", "regression"} {
		t.Run(label, func(t *testing.T) {
			recipe := data.Recipe{Name: "train_" + label, SnapshotID: train.ID, User: "user_id", Item: "item_id", Time: "event", Label: "y", LabelKind: label, Threshold: .5, LabelReady: "ready", Weight: "w", AsOf: "1700001000", Nodes: []data.Node{{Name: "feature", Column: "x", Op: "number"}}}
			var f data.FeatureVersion
			communicate(t, m, "POST", "feature-versions", recipe, 201, &f)
			c := Config{FeatureVersion: f.ID, Name: "demo_" + label, VersionName: "v1", Algorithm: "logistic", Params: classifier()}
			if label == "regression" {
				c.Algorithm = "linear"
				c.Params = Params{Epochs: 50, Loss: "mse", LearningRate: .1, Intercept: true, Timeout: 30}
			}
			var pl plan
			communicate(t, m, "POST", "plans", c, 201, &pl)
			var run Run
			communicate(t, m, "POST", "runs", map[string]string{"plan_id": pl.ID, "plan_digest": pl.Digest}, 202, &run)
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) && run.State != "succeeded" && run.State != "failed" {
				time.Sleep(10 * time.Millisecond)
				communicate(t, m, "GET", "runs/"+run.ID, nil, 200, &run)
			}
			if run.State != "succeeded" {
				t.Fatalf("%s %s", run.State, run.Error)
			}
			a, err := loadArtifact(s, "p", run)
			if err != nil {
				t.Fatal(err)
			}
			base := "model-versions/" + run.ID + "/"
			in := map[string]string{"snapshot_id": next.ID}
			communicate(t, m, "POST", base+"compatibility", in, 200, nil)
			communicate(t, m, "POST", base+"replay", map[string]string{"snapshot_id": bad.ID}, 422, nil)
			communicate(t, m, "POST", base+"replay", map[string]string{"snapshot_id": next.ID, "feature_version": f.ID}, 422, nil)
			var out replay
			communicate(t, m, "POST", base+"replay", in, 200, &out)
			if out.Rows != 51 || out.ModelDigest != run.Digest || out.InputSignature == "" || out.SnapshotID != next.ID || out.Metrics["replay/outputs"] != 51 || len(out.Metrics) != 3 {
				t.Fatalf("%+v", out)
			}
			details := base + "replays/" + out.ID + "/predictions"
			communicate(t, m, "GET", details, nil, 409, nil)
			approval := map[string]any{"revision": run.Revision, "decision": "approved", "reason": "fixture", "digest": run.Digest}
			communicate(t, m, "PUT", base+"approval", approval, 200, &run)
			var page struct {
				Items                []sampleScore `json:"items"`
				Offset, Rows, Hidden int
			}
			communicate(t, m, "GET", details+"?offset=0", nil, 200, &page)
			want := a.Model.score(a.Model.transform([]float64{4}))
			if len(page.Items) != 50 || page.Rows != 51 || page.Items[0] != (sampleScore{Row: "51", Subject: "00051", Item: "i50", Time: time.Unix(1750000000, 0).UTC().Format(time.RFC3339), Score: want}) {
				t.Fatalf("unexpected first page %+v", page)
			}
			communicate(t, m, "GET", details+"?offset=50", nil, 200, &page)
			if len(page.Items) != 1 || page.Offset != 50 || page.Items[0].Subject != "00001" {
				t.Fatalf("second page %+v", page)
			}
			communicate(t, m, "GET", details+"?offset=51", nil, 422, nil)
			evaluation := base + "replays/" + out.ID + "/evaluation?snapshot_id="
			var result struct {
				Matched, Rows int
				Metrics       metrics
			}
			communicate(t, m, "GET", evaluation+backfill.ID, nil, 200, &result)
			expected := evaluateNumeric(&a.Model, []data.Sample{
				{X: a.Model.transform([]float64{4}), Y: 0, Weight: 1},
				{X: a.Model.transform([]float64{4}), Y: 1, Weight: 1},
			})
			if result.Matched != 2 || result.Rows != 51 || result.Metrics["loss"] != expected["loss"] {
				t.Fatal(result, expected)
			}
			communicate(t, m, "GET", evaluation+duplicate.ID, nil, 422, nil)
			communicate(t, m, "GET", evaluation+train.ID, nil, 422, nil)
			// 对同一快照保存无标签版本。更换算子后即便输出列名相同也应拒绝。
			recipe.Name, recipe.SnapshotID, recipe.LabelKind = "today_"+label, next.ID, "none"
			recipe.Label, recipe.LabelReady, recipe.Weight, recipe.AsOf, recipe.Threshold = "", "", "", "", 0
			var fresh data.FeatureVersion
			communicate(t, m, "POST", "feature-versions", recipe, 201, &fresh)
			communicate(t, m, "POST", base+"replay", map[string]string{"feature_version": fresh.ID}, 200, nil)
			recipe.Name += "_log"
			recipe.Nodes[0].Op = "log"
			communicate(t, m, "POST", "feature-versions", recipe, 201, &fresh)
			communicate(t, m, "POST", base+"replay", map[string]string{"feature_version": fresh.ID}, 422, nil)
			block := map[string]string{"kind": "subject", "fingerprint": fmt.Sprintf("%x", sha256.Sum256([]byte("00001")))}
			if err := s.Put(t.Context(), "p", "block", "subject", block); err != nil {
				t.Fatal(err)
			}
			communicate(t, m, "GET", details+"?offset=50", nil, 200, &page)
			communicate(t, m, "GET", evaluation+backfill.ID, nil, 200, &result)
			if result.Matched != 1 {
				t.Fatal(result)
			}
			if len(page.Items) != 0 || page.Hidden != 1 {
				t.Fatalf("withdrawn row %+v", page)
			}
			approval["decision"], approval["revision"] = "revoked", run.Revision
			communicate(t, m, "PUT", base+"approval", approval, 200, nil)
			communicate(t, m, "GET", details, nil, 409, nil)
			communicate(t, m, "GET", evaluation+backfill.ID, nil, 409, nil)
			if err := s.Put(t.Context(), "p", "block", "subject", map[string]string{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEvaluationCohortIncludesTargets(t *testing.T) {
	s, m := setup(t)
	r := data.Recipe{SnapshotID: "train", LabelKind: "binary", Label: "conversion", Threshold: 1}
	d := sampleNumeric("binary")
	c := Config{Algorithm: "logistic", Params: classifier(), Name: "model", VersionName: "v1", FeatureVersion: "v"}
	prep := func() string {
		t.Helper()
		p, err := preflight(t.Context(), c, d)
		if err != nil {
			t.Fatal(err)
		}
		return p.Cohort
	}
	old := prep()
	d.TargetSignature = r.TargetSignature()
	target := prep()
	f := data.FeatureVersion{ID: "v", SnapshotID: "train", Signature: "schema", Recipe: r}
	if err := s.Create(t.Context(), "p", "feature_version", f.ID, f); err != nil {
		t.Fatal(err)
	}
	var run Run
	run.ID = "legacy"
	run.FeatureVersion, run.SnapshotID, run.Signature, run.Cohort = f.ID, f.SnapshotID, f.Signature, old
	if err := s.Create(t.Context(), "p", "run", run.ID, run); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"runs/", "model-versions/"} {
		var got Run
		communicate(t, m, "GET", endpoint+run.ID, nil, 200, &got)
		if got.Cohort != target {
			t.Fatalf("%s legacy cohort %s, expected %s", endpoint, got.Cohort, target)
		}
	}
	if err := s.Get(t.Context(), "p", "run", run.ID, &run); err != nil || run.Cohort != old {
		t.Fatalf("GET rewrote the frozen run %s %v", run.Cohort, err)
	}
	r.Threshold = 2
	d.TargetSignature = r.TargetSignature()
	if prep() == target {
		t.Fatal("same labels on sample hid different target definitions")
	}
}
