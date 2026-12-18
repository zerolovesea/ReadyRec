package httpapi

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"readyrec/internal/app"
	"readyrec/internal/dataset/history"
	"readyrec/internal/store"
	"readyrec/internal/testutil/coursefixture"
)

func TestBatchPublishAndDeliver(t *testing.T) {
	const demo = "../../docs/reference/examples/course_home"
	raw, err := os.ReadFile(filepath.Join(demo, "task.json"))
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		history.Prepare
		Plan object `json:"model_plan"`
	}
	if err = json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	d.Source.Driver = "local"
	d.Execution.Features = "go"
	config := coursefixture.Register(t, demo, &d.Prepare)
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := d.Source.At.Add(time.Hour)
	svc, err := app.New(t.Context(), s, app.Config{Protocol: 2, Now: func() time.Time { return now }, BatchConfig: config, SubjectExport: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	handler, err := New(svc, Tokens{Admin: "manager", Service: "reader"})
	if err != nil {
		t.Fatal(err)
	}
	ops, err := contract("batch")
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, key string, body any, want int) object {
		t.Helper()
		var payload bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&payload).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, "/v2/"+path, &payload)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer manager")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s HTTP %d expected %d %s", method, path, res.Code, want, res.Body)
		}
		var output object
		if err := json.Unmarshal(res.Body.Bytes(), &output); err != nil {
			t.Fatal(err)
		}
		if want < 300 {
			for _, op := range ops {
				if op.pattern == req.Pattern {
					if err := op.response.Validate(output); err != nil {
						t.Fatalf("%s schema: %v", path, err)
					}
					return output
				}
			}
			t.Fatalf("missing contract: %s", req.Pattern)
		}
		return output
	}
	wait := func(resource, id string) object {
		t.Helper()
		for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
			result := call("GET", resource+"/"+id, "", nil, 200)
			switch result["status"] {
			case "ready", "committed":
				return result
			case "running", "pending", "staging", "committing":
			default:
				t.Fatalf("unexpected %s: %v", resource, result)
			}
		}
		t.Fatalf("%s did not finish", resource)
		return nil
	}
	call("POST", "datasets", "", d.Prepare, 422)
	ds := call("POST", "datasets", "prepare", d.Prepare, 202)["dataset_id"].(string)
	wait("datasets", ds)
	d.Plan["dataset_id"] = ds
	fit := object{"plan": d.Plan, "training_cutoff": child(d.Plan, "split")["train_end"], "kind": "experiment"}
	experiment := call("POST", "models", "exp", fit, 202)["model_id"].(string)
	report := wait("models", experiment)
	if child(report, "report", "home", "metrics")["mrr_at_20"] != 0.5 {
		t.Fatal(report)
	}
	fit["kind"], fit["training_cutoff"], fit["baseline_id"] = "production", d.Source.At, experiment
	mid := call("POST", "models", "train", fit, 202)["model_id"].(string)
	model := wait("models", mid)
	score := object{"dataset_id": ds, "model_id": mid, "scenes": []string{"home"}, "as_of": d.Source.At.UTC(), "top_k": 20}
	call("POST", "predictions", "pre", score, 409)
	review := object{"action": "approve", "expected_generation": 0, "digest": model["digest"]}
	call("PUT", "models/"+mid+"/approval", "", review, 200)
	bid := call("POST", "predictions", "predict", score, 202)["build_id"].(string)
	result := wait("builds", bid)
	preview := object{"build_id": bid, "subject_id": "U001", "scene": "home", "top_k": 20}
	before := call("POST", "previews", "", preview, 200)
	if len(before["items"].([]any)) == 0 {
		t.Fatal("missing U001")
	}
	if w := call("GET", "workspace", "", nil, 200); w["publishable_id"] != bid {
		t.Fatal(w)
	}
	publish := object{"action": "publish", "expected_generation": 1, "build_id": bid, "confirmed_catalog_digest": strings.Repeat("0", 64)}
	call("PUT", "live", "", publish, 409)
	publish["confirmed_catalog_digest"] = result["catalog_digest"]
	if live := call("PUT", "live", "", publish, 200); live["generation"] != float64(2) || live["enabled"] != true {
		t.Fatal(live)
	}
	call("PUT", "live", "", publish, 409)
	spec := object{"build_id": bid, "scene": "home", "sink_id": "local", "by": "subject", "mode": "append", "expected_generation": 2, "business_date": "2026-11-30", "top_k": 20}
	if r := call("POST", "deliveries", "bad", spec, 422); r["code"] != "INVALID_DATE" {
		t.Fatal(r)
	}
	spec["business_date"] = "2026-12-01"
	delivery := call("POST", "deliveries", "out", spec, 202)["delivery_id"].(string)
	receipt := wait("deliveries", delivery)
	if receipt["receipt"] == nil {
		t.Fatal(receipt)
	}
	if r := call("POST", "deliveries", "out", spec, 202); r["delivery_id"] != delivery {
		t.Fatal(r)
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, "outbox", delivery, "result.csv"))
	if err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil || len(records)-1 != int(receipt["row_count"].(float64)) {
		t.Fatal(err, len(records), receipt)
	}
	users := map[string]bool{}
	for _, record := range records[1:] {
		if record[4] == "C007" || record[3] == "U001" && record[4] == "C004" {
			t.Fatal("inactive or previously studied item")
		}
		users[record[3]] = true
	}
	if len(users) != 7 {
		t.Fatal("missing targets")
	}
	call("PUT", "blocks", "", object{"item_id": "C001", "blocked": true, "expected_generation": 2}, 200)
	call("POST", "previews", "", preview, 409)
	if got := call("GET", "deliveries/"+delivery, "", nil, 200); got["status"] != "invalidated" || got["receipt"] != receipt["receipt"] {
		t.Fatal(got)
	}
	// 同目录、同权重，按照新资格重算。暂停期间发布仍须人工恢复。
	now = now.Add(time.Minute)
	fresh := call("POST", "predictions", "again", score, 202)["build_id"].(string)
	newer := wait("builds", fresh)
	publish["expected_generation"], publish["build_id"], publish["confirmed_catalog_digest"] = 3, fresh, newer["catalog_digest"]
	if live := call("PUT", "live", "", publish, 200); live["enabled"] != false {
		t.Fatal(live)
	}
	call("PUT", "live", "", object{"action": "resume", "expected_generation": 4}, 200)
	review["action"], review["expected_generation"] = "revoke", 5
	call("PUT", "models/"+mid+"/approval", "", review, 200)
	if w := call("GET", "workspace", "", nil, 200); child(w, "live")["enabled"] != false {
		t.Fatal(w)
	}

	// 撤销后即使重启也不能复用被撤回的清单或从本地交付目录读回主体。
	call("PUT", "blocks", "", object{"scope": "subject", "subject_id": "U001", "blocked": true, "expected_generation": 6}, 200)
	for range 2 {
		if err := s.Prune(t.Context(), now); err != nil {
			t.Fatal(err)
		}
	}
	var left int
	if err := s.Read.QueryRow("SELECT COUNT(*) FROM manifests").Scan(&left); err != nil || left != 0 {
		t.Fatal(left, err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "outbox", delivery)); !os.IsNotExist(err) {
		t.Fatal("invalid local copy still present", err)
	}
	if got := call("GET", "deliveries/"+delivery, "", nil, 200); got["receipt"] != receipt["receipt"] {
		t.Fatal("lost receipt", got)
	}
}
