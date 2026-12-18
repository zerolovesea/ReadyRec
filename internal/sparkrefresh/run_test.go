package sparkrefresh

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"readyrec/internal/warehouse"
)

func save(t *testing.T, path string, x any) {
	t.Helper()
	if err := os.WriteFile(path, canonical(x), 0600); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (Options, time.Time, object) {
	t.Helper()
	task, err := warehouse.ReadObject("../../docs/reference/examples/course_home/warehouse-task.json")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	o := Options{Config: filepath.Join(root, "site.json"), Profile: filepath.Join(root, "profile.json"), Until: "predict"}
	source := nested(task["source"])
	nested(task["output"])["mode"] = "append"
	at := text(source["as_of"])
	now := instant(at).Add(2 * time.Hour)
	exec := nested(task["execution"])
	source["watermark_ref"], source["grant_ref"], exec["budget_ref"] = "input", "grant", "budget"
	save(t, o.Config, object{"queue": "test", "root": root, "full_scope_ref": "scope", "feature_ref": "features", "grant_ref": "grant", "valid_until": source["valid_until"]})
	prepare := object{"source": source, "execution": exec, "features": task["features"], "samples": task["samples"]}
	save(t, o.Profile, object{"name": task["name"], "prepare": prepare, "plan": task["model_plan"], "sink_id": nested(task["output"])["sink_id"],
		"input_ref": "input", "plan_ref": "plan", "budget_ref": "budget", "reviewer": "operator"})
	save(t, filepath.Join(root, "features"), task["features"])
	save(t, filepath.Join(root, "grant"), object{"valid_until": source["valid_until"], "domain": "course", "purpose": "recommendation"})
	save(t, filepath.Join(root, "plan"), object{"domain": "course", "template": "course_home_v1", "grant_ref": "grant", "scope_ref": "scope", "feature_ref": "features", "as_of": at, "training_cutoff": at})
	save(t, filepath.Join(root, "budget"), object{"max_rows": 1000, "max_buckets": 512, "max_popular_pairs": 1000})
	save(t, filepath.Join(root, "scope"), object{"rows": 2, "subjects_digest": hash("subjects")})
	input := object{}
	for _, role := range []string{"subjects", "catalog", "interactions", "subject_history", "catalog_history"} {
		save(t, filepath.Join(root, role+".csv"), role)
		input[role] = object{"ref": role + ".csv", "rows": 2, "sha256": hash(role), "from": "2025-01-01T00:00:00Z", "complete_through": at, "received_at": at}
	}
	save(t, filepath.Join(root, "input"), input)
	return o, now, task
}

func TestWindowAndInput(t *testing.T) {
	o, now, task := fixture(t)
	ctx := t.Context()
	r, err := load(ctx, o, now)
	if err != nil || r.day != "2026-12-01" {
		t.Fatal("上海业务日", err)
	}
	o.Day = "2026-11-30"
	if _, err = load(ctx, o, now); !errors.Is(err, errRecipe) {
		t.Fatal(err)
	}
	o.Day = "2026-12-01"
	if _, err = load(ctx, o, now.AddDate(0, 0, 2)); err == nil {
		t.Fatal("过期授权")
	}
	o.Task = filepath.Join(filepath.Dir(o.Config), "task.json")
	task["top_k"] = 3
	scene := nested(nested(nested(task["model_plan"])["scenes"])["home"])
	scene["recall"], scene["recall_limits"] = []string{"popular"}, []int{30}
	save(t, o.Task, task)
	p, err := load(ctx, o, now)
	if err != nil || p.strategy.TopK != 3 || p.strategy.Algorithm != "popular" || p.version == r.version {
		t.Fatal("动态配方", err)
	}
	nested(task["source"])["evidence"] = "snapshot"
	save(t, o.Task, task)
	if _, err = load(ctx, o, now); err == nil {
		t.Fatal("接受未登记的快照")
	}
	o.Task = ""
	path := r.files["input"]
	initial, err := warehouse.ReadObject(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]any{
		"complete_through": "2026-11-29T00:00:00Z", "received_at": "2026-12-01T02:00:00+08:00",
		"from": "2026-11-29T00:00:00Z", "ref": "../private", "rows": 0, "sha256": "bad",
	} {
		changed := maps.Clone(initial)
		history := maps.Clone(nested(changed["subject_history"]))
		history[name] = bad
		changed["subject_history"] = history
		save(t, path, changed)
		if _, err = load(ctx, o, now); !errors.Is(err, ErrInput) {
			t.Fatal(name, err)
		}
	}
	nested(initial["interactions"])["sha256"] = hash("new events")
	save(t, path, initial)
	if err = r.unchanged(ctx, now); !errors.Is(err, errDrift) {
		t.Fatal(err)
	}
	updated, err := load(ctx, o, now)
	if err != nil || updated.version == r.version {
		t.Fatal("实际输入未参与调度键", err)
	}
	delete(initial, "subject_history")
	save(t, path, initial)
	if _, err = load(ctx, o, now); !errors.Is(err, ErrInput) {
		t.Fatal("缺失历史仍提交", err)
	}
}

func TestMissingProjection(t *testing.T) {
	o, now, _ := fixture(t)
	path := filepath.Join(filepath.Dir(o.Config), "interactions.csv")
	for _, mutate := range []func() error{
		func() error { return os.Truncate(path, 0) },
		func() error { return os.Remove(path) },
		func() error { return os.Symlink("subjects.csv", path) },
	} {
		if err := mutate(); err != nil {
			t.Fatal(err)
		}
		if _, err := load(t.Context(), o, now); !errors.Is(err, ErrInput) {
			t.Fatal("未就绪投影仍获准提交", err)
		}
	}
}

func TestRefresh(t *testing.T) {
	t.Run("registered", func(t *testing.T) { refreshFlow(t, false) })
	t.Run("content", func(t *testing.T) { refreshFlow(t, true) })
}

// 首次 BUSY、已受理后连接丢失、按原编号轮询。审批动作完全在模拟服务侧执行。
func refreshFlow(t *testing.T, custom bool) {
	o, now, task := fixture(t)
	if custom {
		o.Task = filepath.Join(filepath.Dir(o.Config), "task.json")
		task["top_k"] = 10
		scene := nested(nested(nested(task["model_plan"])["scenes"])["home"])
		scene["recall"], scene["recall_limits"], scene["max_per_group"] = []string{"content"}, []int{50}, 4
		save(t, o.Task, task)
	}
	r, err := load(t.Context(), o, now)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	type state struct {
		approval, check              string
		frozen, retired, badCoverage bool
	}
	current := state{approval: "pending"}
	keys, hits := map[string]string{}, map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if req.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("凭据缺失")
		}
		path := req.URL.Path
		hits[path]++
		respond := func(code int, x object) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(x) }
		if req.Method == "POST" {
			key := req.Header.Get("Idempotency-Key")
			if !hexDigest.MatchString(key) || keys[path] != "" && keys[path] != key {
				t.Error("重复提交更换幂等键", path)
			}
			keys[path] = key
			var body object
			if json.NewDecoder(req.Body).Decode(&body) != nil {
				t.Error("请求格式无效")
			}
			switch path {
			case "/v2/datasets":
				if hash(body) != hash(r.prepare) {
					t.Error("未使用登记的准备参数")
				}
				if hits[path] == 1 {
					respond(409, object{"code": "BUSY"})
					return
				}
				if hits[path] == 2 {
					panic(http.ErrAbortHandler)
				}
				respond(202, object{"dataset_id": "d", "status": "running"})
				return
			case "/v2/models":
				if nested(body["plan"])["dataset_id"] != "d" || body["training_cutoff"] != r.at || body["kind"] != "production" || body["evaluation_k"] != float64(r.strategy.TopK) {
					t.Error("模型未绑定当日批次")
				}
				respond(202, object{"model_id": "m", "status": "running"})
				return
			case "/v2/predictions":
				if current.approval != "approved" || body["dataset_id"] != "d" || body["model_id"] != "m" || body["as_of"] != r.at || body["top_k"] != float64(r.strategy.TopK) {
					t.Error("未获批准仍预测")
				}
				respond(202, object{"build_id": "b", "status": "running"})
				return
			}
		}
		if req.Method == "GET" {
			switch path {
			case "/v2/workspace":
				resp := object{"spark": r.workspace, "live": object{"projection_invalidated": current.frozen}}
				if !current.retired {
					resp["publishable_id"] = "b"
				}
				respond(200, resp)
				return
			case "/v2/datasets/d":
				respond(200, object{"status": "ready", "dataset_id": "d", "digest": hash("d"), "source": r.prepare["source"], "feature_digest": r.digests["feature"],
					"counts": object{"targets": 2, "features.user": 2, "features.item": 2, "facts": 2, "exclusions": 1}})
				return
			case "/v2/models/m":
				approval := current.approval
				if current.check != "" && hits[path] > 1 {
					approval = current.check
				}
				respond(200, object{"status": "ready", "model_id": "m", "dataset_id": "d", "kind": "production", "approval": approval, "training_cutoff": r.at,
					"digest": hash("m"), "training_digest": hash("training"), "feature_digest": r.digests["feature"], "strategy": r.strategy})
				return
			case "/v2/builds/b":
				rows := 1
				if current.badCoverage {
					rows = 20
				}
				respond(200, object{"status": "ready", "build_id": "b", "model_id": "m", "dataset_id": "d", "catalog_digest": r.catalog, "catalog_complete": true, "strategy": r.strategy,
					"coverage": []object{{"scene": "home", "processed": 2, "nonempty": 1, "empty": 1, "cold": 1, "short": 1, "rows": rows}}})
				return
			}
		}
		t.Error("定时器调用非刷新接口", req.Method, path)
		respond(403, object{})
	}))
	defer server.Close()
	c, err := local(server.Listener.Addr().String(), "test-only")
	if err != nil {
		t.Fatal(err)
	}
	c.poll = time.Millisecond
	run := func(end string, next state, success bool) Summary {
		t.Helper()
		mu.Lock()
		current = next
		hits["/v2/models/m"] = 0
		mu.Unlock()
		o.Until = end
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		value, err := c.run(ctx, o, func() time.Time { return now })
		if (err == nil) != success {
			t.Fatal(end, next, value, err)
		}
		return value
	}
	if got := run("prepare", state{}, true); got.Stage != "prepare" || got.Model != "" {
		t.Fatal(got)
	}
	if got := run("predict", state{approval: "pending"}, true); got.Status != "awaiting_approval" || got.Model != "m" || got.Build != "" {
		t.Fatal(got)
	}
	run("fit", state{approval: "approved"}, true)
	run("predict", state{approval: "approved", check: "revoked"}, false)
	run("predict", state{approval: "revoked"}, false)
	run("predict", state{frozen: true}, false)
	run("publish", state{}, false)
	run("delivery", state{}, false)
	run("approve", state{}, false)
	mu.Lock()
	early := hits["/v2/predictions"]
	mu.Unlock()
	if early != 0 {
		t.Fatal("未经批准先行预测")
	}
	a := run("predict", state{approval: "approved"}, true)
	b := run("predict", state{approval: "approved"}, true)
	if a != b || a.Build != "b" || a.Processed != 2 || a.Rows != 1 || len(keys) != 3 {
		t.Fatal(a, b)
	}
	run("predict", state{approval: "approved", retired: true}, false)
	run("predict", state{approval: "approved", badCoverage: true}, false)
}

func TestLocalOnly(t *testing.T) {
	for _, addr := range []string{"localhost:80", "127.0.0.1:0", "0.0.0.0:80", "192.168.1.2:80", "127.0.0.1:1/other"} {
		if _, err := local(addr, "secret"); err == nil {
			t.Fatal(addr)
		}
	}
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("重定向泄露凭据") }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) }))
	defer source.Close()
	c, _ := local(source.Listener.Addr().String(), "secret")
	if _, err := c.request(t.Context(), "workspace", "", nil); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

func TestTaskContract(t *testing.T) {
	o, now, task := fixture(t)
	o.Task = filepath.Join(filepath.Dir(o.Config), "task.json")
	check := func(valid bool) *recipe {
		t.Helper()
		save(t, o.Task, task)
		result, err := load(t.Context(), o, now)
		if valid != (err == nil) {
			t.Fatal("配方校验结果不符", err)
		}
		return result
	}
	plan := nested(task["model_plan"])
	scene := nested(nested(plan["scenes"])["home"])
	scene["recall"] = scene["recall"].([]any)[:1]
	scene["recall_limits"] = []int{7}
	for k := 0; k <= 21; k++ {
		task["top_k"] = k
		if k == 0 || k == 21 {
			check(false)
			continue
		}
		r := check(true)
		if r.strategy.TopK != k || r.strategy.Algorithm != "item_cf" || r.strategy.CFLimit != 7 || r.strategy.ContentLimit != 0 {
			t.Fatal(k, r.strategy)
		}
	}
	task["top_k"] = 3
	original := check(true)
	plan["dataset_id"] = "placeholder"
	if check(true).version != original.version {
		t.Fatal("占位编号改变调度幂等键")
	}
	for _, bad := range []struct {
		field object
		key   string
		value any
	}{
		{task, "name", "存在空格的名称"},
		{nested(task["output"]), "business_date", "2026-12-02"},
		{nested(task["output"]), "mode", "upsert"},
		{nested(task["output"]), "sink_id", "other"},
		{nested(task["schedule"]), "publish", "automatic"},
		{nested(task["schedule"]), "zone", "UTC"},
		{nested(plan["history"]), "gap_minutes", 1},
		{plan, "seed", 30},
		{scene, "pool_size", 2},
	} {
		original := bad.field[bad.key]
		bad.field[bad.key] = bad.value
		check(false)
		bad.field[bad.key] = original
	}
}
