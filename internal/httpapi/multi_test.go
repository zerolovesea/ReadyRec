package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"readyrec/internal/app"
	"readyrec/internal/model"
	"readyrec/internal/store"
)

type multiObject = map[string]any

func multiHandler(t *testing.T, trainer *model.Python) http.Handler {
	t.Helper()
	h, _ := multiFixture(t, trainer)
	return h
}

func multiFixture(t *testing.T, trainer *model.Python) (http.Handler, *store.Store) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	service, err := app.New(t.Context(), db, app.Config{Now: func() time.Time { return time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC) }, Trainer: trainer})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	handler, err := New(service, Tokens{Admin: "admin", Service: "service", Ingest: "ingest"})
	if err != nil {
		t.Fatal(err)
	}
	ops, err := contract("readyrec")
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code >= 200 && rec.Code < 300 {
			checked := false
			for _, op := range ops {
				if op.pattern == r.Pattern && op.response != nil {
					var response any
					if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
						t.Fatal(err)
					}
					if err := op.response.Validate(response); err != nil {
						t.Fatalf("%s 响应不符合契约: %v", r.Pattern, err)
					}
					checked = true
					break
				}
			}
			if !checked {
				t.Fatalf("missing schema for %q", r.Pattern)
			}
		}
		w.WriteHeader(rec.Code)
		if _, err := w.Write(rec.Body.Bytes()); err != nil {
			t.Fatal(err)
		}
	}), db
}

func multiAsset(t *testing.T, name string) []byte {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("../../docs/reference/examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return contents
}

func multiConfig(t *testing.T, name string) multiObject {
	t.Helper()
	var result multiObject
	if err := json.Unmarshal(multiAsset(t, name), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func multiSend(t *testing.T, h http.Handler, req *http.Request, status int) multiObject {
	t.Helper()
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("%s %s got HTTP %d, want %d: %s", req.Method, req.URL.Path, res.Code, status, res.Body)
	}
	var result multiObject
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func multiCall(t *testing.T, h http.Handler, method, path, key string, body multiObject, status int) multiObject {
	t.Helper()
	var data bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&data).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "/v1/"+path, &data)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer admin")
	if path == "tables" {
		req.Header.Set("Authorization", "Bearer ingest")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	return multiSend(t, h, req, status)
}

func multiUpload(t *testing.T, h http.Handler, kind, file string) string {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("kind", kind); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", filepath.Base(file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(multiAsset(t, file)); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/imports", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer admin")
	return multiSend(t, h, req, 201)["import_id"].(string)
}

func multiAwait(t *testing.T, h http.Handler, kind, key string, body multiObject) multiObject {
	t.Helper()
	path := kind + "s"
	response := multiCall(t, h, "POST", path, key, body, 202)
	id := response[kind+"_id"].(string)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		response = multiCall(t, h, "GET", path+"/"+id, "", nil, 200)
		if response["status"] == "ready" {
			return response
		}
		if response["status"] != "running" {
			t.Fatalf("%s %s: %v", kind, id, response["error"])
		}
	}
	t.Fatalf("%s %s timed out", kind, id)
	return nil
}

func TestMultiTableHTTP(t *testing.T) {
	h := multiHandler(t, nil)
	spec := multiConfig(t, "multi_table/dataset.json")
	for _, v := range spec["inputs"].([]any) {
		input := v.(multiObject)
		name := input["name"].(string)
		if name != "topics" {
			input["import_id"] = multiUpload(t, h, "table", "multi_table/"+name+".csv")
			continue
		}
		push := multiConfig(t, "api/push.json")
		first := multiCall(t, h, "POST", "tables", "topic-dictionary", push, 201)
		replay := multiCall(t, h, "POST", "tables", "topic-dictionary", push, 201)
		if first["import_id"] != replay["import_id"] {
			t.Fatal("整表推送重放产生了新编号")
		}
		input["import_id"] = first["import_id"]
		push["observed_at"] = "2026-12-15T01:01:00Z"
		multiCall(t, h, "POST", "tables", "topic-dictionary", push, 409)
	}
	data := multiAwait(t, h, "dataset", "multi-d", spec)
	report := data["report"].(multiObject)
	if report["subjects"] != float64(4) || report["empty_subjects"] != float64(1) || len(report["joins"].([]any)) != 2 {
		t.Fatal(report)
	}
	request := multiConfig(t, "multi_table/scenes.json")
	request["dataset_id"] = data["dataset_id"]
	build := multiAwait(t, h, "build", "multi-b", request)
	if build["report"].(multiObject)["matched_subjects"] != float64(2) {
		t.Fatal(build["report"])
	}
	for subject, want := range multiConfig(t, "multi_table/expected.json") {
		preview := multiCall(t, h, "POST", "previews", "", multiObject{"build_id": build["build_id"], "query": multiObject{"subject_id": subject}}, 200)
		result := preview["result"].(multiObject)
		ids := []any{}
		for _, v := range result["items"].([]any) {
			ids = append(ids, v.(multiObject)["item_id"])
		}
		if !slices.Equal(ids, want.([]any)) || slices.Contains(preview["reason_codes"].([]any), any("EMPTY_INTEREST")) != (subject == "004") {
			t.Fatalf("subject %s: %v", subject, preview)
		}
	}
	preview := multiCall(t, h, "POST", "previews", "", multiObject{"build_id": build["build_id"], "query": multiObject{"seed_item_id": "A", "scene": "detail"}}, 200)
	if result := preview["result"].(multiObject); result["scene"] != "detail" || len(result["items"].([]any)) != 2 {
		t.Fatal(preview)
	}
	multiCall(t, h, "POST", "previews", "", multiObject{"build_id": build["build_id"], "query": multiObject{"seed_item_id": "A", "scene": "missing"}}, 422)
}

func multiNextRequest(t *testing.T, h http.Handler) multiObject {
	t.Helper()
	options := multiConfig(t, "next_item/build.json")
	options["import_id"] = multiUpload(t, h, "catalog", "next_item/catalog.csv")
	options["training"].(multiObject)["events_import_id"] = multiUpload(t, h, "events", "next_item/events.csv")
	return options
}

func TestMultiTransitionHTTP(t *testing.T) {
	h, db := multiFixture(t, nil)
	options := multiNextRequest(t, h)
	multiCall(t, h, "POST", "builds", "without-training", options, 422)
	options["strategy"].(multiObject)["recall"] = []string{"transition_count", "category"}
	build := multiAwait(t, h, "build", "transition-count", options)
	report := build["report"].(multiObject)["training"].(multiObject)
	if report["train_pairs"] != float64(224) || report["valid_pairs"] != float64(48) || report["test_pairs"] != float64(48) || report["torch"] != nil {
		t.Fatal(report)
	}
	preview := multiCall(t, h, "POST", "previews", "", multiObject{"build_id": build["build_id"], "query": multiObject{"seed_item_id": "T00", "top_k": 1}}, 200)
	item := preview["result"].(multiObject)["items"].([]any)[0].(multiObject)
	if item["item_id"] != "T03" || item["reason"] != "OFTEN_NEXT" {
		t.Fatal(item)
	}
	strategy := options["strategy"].(multiObject)
	strategy["merge"] = "priority"
	repeated := multiAwait(t, h, "build", "reorder-count", multiObject{"source_build_id": build["build_id"], "strategy": strategy})
	if repeated["report"].(multiObject)["training"].(multiObject)["reused"] != true {
		t.Fatal("计数池未复用")
	}
	if err := db.Write(t.Context(), func(c *sql.Conn) error {
		_, err := c.ExecContext(t.Context(), "UPDATE items SET behavior_pools='{}' WHERE build_id=? AND item_id='T00'", repeated["build_id"])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	damaged := multiCall(t, h, "POST", "builds", "damaged", multiObject{"source_build_id": repeated["build_id"], "strategy": strategy}, 202)
	for i := 0; i < 500 && damaged["status"] == "running"; i++ {
		time.Sleep(10 * time.Millisecond)
		damaged = multiCall(t, h, "GET", "builds/"+damaged["build_id"].(string), "", nil, 200)
	}
	if damaged["status"] != "failed" || damaged["error"].(multiObject)["code"] != "MODEL_SIGNATURE_MISMATCH" {
		t.Fatal("原始池损坏后仍能重组", damaged)
	}
}

func TestMultiTorchHTTP(t *testing.T) {
	python := os.Getenv("RR_PYTHON")
	if python == "" {
		t.Skip("设置 RR_PYTHON 后运行单步模型集成测试")
	}
	trainer, err := model.Open(t.Context(), python)
	if err != nil {
		t.Fatal(err)
	}
	h := multiHandler(t, trainer)
	workspace := multiCall(t, h, "GET", "workspace", "", nil, 200)
	if len(workspace["model_catalog"].([]any)) < 2 {
		t.Fatal("缺少预期的模型目录")
	}
	build := multiAwait(t, h, "build", "first-mlp", multiNextRequest(t, h))
	swap := multiConfig(t, "next_item/swap.json")
	swap["dataset_id"] = build["dataset_id"]
	swap["scenes"] = multiObject{"detail": swap["strategy"]}
	changed := multiAwait(t, h, "build", "switch-dot", swap)
	reports := changed["report"].(multiObject)["scene_reports"].([]any)
	if len(reports) != 2 || reports[0].(multiObject)["training_digest"] != reports[1].(multiObject)["training_digest"] {
		t.Fatal("相同配置应共享训练签名")
	}
	for i, b := range []multiObject{build, changed} {
		trained := b["report"].(multiObject)["training"].(multiObject)["torch"].(multiObject)
		if trained["implementation"].(multiObject)["name"] != []string{"next_mlp", "next_dot"}[i] || trained["metrics"].(multiObject)["hit_rate_at_5"] != 1.0 {
			t.Fatal(trained)
		}
	}

	strategy := swap["strategy"].(multiObject)
	strategy["next_model"] = multiObject{"name": "next_mlp", "version": 1, "params": multiObject{}}
	remix := multiObject{"source_build_id": changed["build_id"], "strategy": strategy}
	if mismatch := multiCall(t, h, "POST", "builds", "wrong-implementation", remix, 422); mismatch["code"] != "RETRAIN_REQUIRED" {
		t.Fatal(mismatch)
	}
	delete(strategy, "next_model")
	strategy["merge"] = "priority"
	inherited := multiAwait(t, h, "build", "inherit-dot", remix)
	if inherited["strategy"].(multiObject)["next_model"].(multiObject)["name"] != "next_dot" {
		t.Fatal("未继承源版本模型")
	}
	training := inherited["report"].(multiObject)["training"].(multiObject)
	if training["reused"] != true || training["torch"].(multiObject)["training_digest"] != reports[0].(multiObject)["training_digest"] {
		t.Fatal(training)
	}
}
