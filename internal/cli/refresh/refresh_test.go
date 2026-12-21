package refresh

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"readyrec/internal/app"
	"readyrec/internal/dataset/history"
	"readyrec/internal/httpapi"
	"readyrec/internal/store"
	"readyrec/internal/testutil/coursefixture"
)

const examples = "../../../docs/reference/examples/course_home"

// TestRefresh 使用独立历史批次和真实 HTTP 处理器，人工审批、发布仅由测试管理员执行。
func TestRefresh(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(examples, "task.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc object
	var p history.Prepare
	if json.Unmarshal(data, &doc) != nil || json.Unmarshal(data, &p) != nil {
		t.Fatal("示例不能解析")
	}
	p.Source.Driver = "local"
	p.Execution.Features = "go"
	config := coursefixture.Register(t, examples, &p)
	doc["source"], doc["execution"] = p.Source, p.Execution
	doc["output"].(object)["sink_id"] = "local"
	doc["output"].(object)["mode"] = "append"
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "task.json")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	task, err := loadTask(path, "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service, err := app.New(t.Context(), db, app.Config{Protocol: 2, SubjectExport: true, BatchConfig: config, Now: func() time.Time { return p.Source.At.Add(time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	h, err := httpapi.New(service, httpapi.Tokens{Admin: "test-only"})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	defer server.Close()
	c, err := newClient(server.Listener.Addr().String(), "test-only")
	if err != nil {
		t.Fatal(err)
	}
	c.poll = 5 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	run := func(o options) object {
		t.Helper()
		got, err := c.refresh(ctx, task, o)
		if err != nil {
			t.Fatal(o.stage, err)
		}
		return got
	}
	repeat := func(o options, key string) object {
		t.Helper()
		got := run(o)
		if got[key] == nil || got[key] != run(o)[key] {
			t.Fatalf("%s 重复提交生成新作业", o.stage)
		}
		return got
	}
	manual := func(path string, body object) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPut, "/v2/"+path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer test-only")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	ds := repeat(options{stage: "prepare"}, "dataset_id")
	exp := repeat(options{stage: "experiment"}, "model_id")
	prod := repeat(options{stage: "production", baseline: exp["model_id"].(string)}, "model_id")
	if ds["dataset_id"] != prod["dataset_id"] || prod["approval"] != "pending" {
		t.Fatal("模型应复用批次并待审")
	}
	mid := prod["model_id"].(string)
	predict := options{stage: "predict", model: mid}
	if _, err = c.refresh(ctx, task, predict); err == nil {
		t.Fatal("待审模型被批推")
	}
	manual("models/"+mid+"/approval", object{"action": "approve", "expected_generation": 0, "digest": prod["digest"]})
	build := repeat(predict, "build_id")
	delivery := options{stage: "delivery", build: build["build_id"].(string), generation: 2}
	if _, err = c.refresh(ctx, task, delivery); err == nil {
		t.Fatal("未发布的名单被交付")
	}
	manual("live", object{"action": "publish", "build_id": delivery.build, "expected_generation": 1, "confirmed_catalog_digest": build["catalog_digest"]})
	receipt := repeat(delivery, "delivery_id")
	if receipt["row_count"] != float64(28) || receipt["status"] != "committed" {
		t.Fatal("交付核对失败")
	}
	delivery.generation++
	if _, err = c.refresh(ctx, task, delivery); err == nil {
		t.Fatal("代次不符仍交付")
	}
}

// TestLimits 确保地址、业务日、路径与历史证据在任何请求前经过检查。
func TestLimits(t *testing.T) {
	for _, addr := range []string{"localhost:8080", "0.0.0.0:8080", "127.0.0.1:8080/other", "192.0.2.1:8080", "127.0.0.1:0"} {
		if _, err := newClient(addr, "test"); err == nil {
			t.Fatal("非法地址", addr)
		}
	}
	path := filepath.Join(examples, "task.json")
	if _, err := loadTask(path, "2026-12-02"); err == nil {
		t.Fatal("错误业务日")
	}
	task, err := loadTask(path, "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"production", "predict", "delivery", "publish", "approve"} {
		if _, err := (&client{}).refresh(t.Context(), task, options{stage: stage}); err == nil {
			t.Fatal(stage)
		}
	}
	task.Plan["seed"] = -1
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc object
	if err = json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["model_plan"] = task.Plan
	if validateTemplate(doc) == nil {
		t.Fatal("错误的模型计划通过校验")
	}
}

// TestBusyAndUnknown 退避后仍使用同一幂等键。未决交付不进入自动重发。
func TestBusyAndUnknown(t *testing.T) {
	var calls int
	var key string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v2/deliveries" || r.Method != "POST" {
			t.Errorf("意外请求 %s", r.URL.Path)
		}
		if calls == 1 {
			key = r.Header.Get("Idempotency-Key")
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"code":"BUSY"}`))
			return
		}
		if key == "" || key != r.Header.Get("Idempotency-Key") {
			t.Error("重试换键")
		}
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"delivery_id":"d1","status":"unknown"}`))
	}))
	defer server.Close()
	c, err := newClient(server.Listener.Addr().String(), "test-only")
	if err != nil {
		t.Fatal(err)
	}
	c.poll = time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err = c.job(ctx, "delivery", "deliveries", "deliveries", "delivery_id", object{}); err == nil || calls != 2 {
		t.Fatal("未决交付应停止")
	}
}
