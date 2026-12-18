package httpapi

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
	"readyrec/internal/app"
	"readyrec/internal/sink"
	"readyrec/internal/store"
	"readyrec/internal/warehouse"
)

func sparkWrite(t *testing.T, dir, name string, doc any) string {
	t.Helper()
	raw, ok := doc.([]byte)
	if !ok {
		var err error
		raw, err = json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// sparkSite 在本机创建受信模板和五表，有效身份只在测试目录使用。两个子进程模拟 YARN。
func sparkSite(t *testing.T) (app.Config, string, object) {
	t.Helper()
	dir, root := t.TempDir(), t.TempDir()
	demo, err := warehouse.ReadObject("../../docs/reference/examples/course_home/warehouse-task.json")
	if err != nil {
		t.Fatal(err)
	}
	prepare := object{}
	for _, key := range []string{"source", "features", "samples", "execution"} {
		prepare[key] = demo[key]
	}
	source, runtime := child(prepare, "source"), child(prepare, "execution")
	asOf, until := source["as_of"], time.Now().UTC().AddDate(10, 0, 0)
	source["valid_until"], source["grant_ref"], source["watermark_ref"] = until, "grant.json", "input.json"
	runtime["buckets"], runtime["budget_ref"] = 1, "budget.json"
	profile := object{"name": "课程回放", "prepare": prepare, "plan": demo["model_plan"], "input_ref": "input.json",
		"budget_ref": "budget.json", "plan_ref": "plan.json", "sink_id": "archive", "reviewer": "test_reviewer"}
	sparkWrite(t, dir, "profile.json", profile)
	site := warehouse.Config{Root: root, WorkerRoot: "private", Queue: "trial", Grant: "grant.json", Feature: "feature.json",
		FullScope: "scope.json", Expires: until, Jar: filepath.Join(dir, "code"), Submit: filepath.Join(dir, "gateway"), Gateway: filepath.Join(dir, "gateway")}
	sparkWrite(t, dir, "site.json", site)
	sparkWrite(t, dir, "code", []byte("test"))
	sparkWrite(t, dir, "gateway", []byte(`#!/bin/sh
set -eu
case "$1" in
--master) echo application_123_456 ;;
lookup) printf '{"attempt_id":"%s","remote_id":"application_123_456","state":"succeeded"}\n' "$2" ;;
*) exit 1 ;;
esac
`))
	if err := os.Chmod(site.Submit, 0700); err != nil {
		t.Fatal(err)
	}
	input := object{}
	for name, data := range map[string]string{
		"catalog":         "course_id,tags,category,status\nc1,x,x,1\n",
		"subjects":        "user_id,interest_tags\nu1,x\nu2,y\n",
		"interactions":    "event_id,user_id,course_id,behavior,event_time,session_id,scene,arrived_at\ne1,u2,c1,study,2026-11-01T00:00:00Z,s1,home,2026-11-01T00:00:00Z\n",
		"catalog_history": "course_id,effective,until,published,revision,tags,category,status\nc1,2025-01-01T00:00:00Z,,2025-01-01T00:00:00Z,1,x,x,1\n",
		"subject_history": "user_id,effective,until,published,revision,interest_tags\nu1,2025-01-01T00:00:00Z,,2025-01-01T00:00:00Z,1,x\nu2,2025-01-01T00:00:00Z,,2025-01-01T00:00:00Z,1,y\n",
	} {
		input[name] = object{"ref": name + ".csv", "sha256": sparkWrite(t, root, name+".csv", []byte(data)),
			"rows": strings.Count(data, "\n") - 1, "from": "2025-01-01T00:00:00Z", "complete_through": asOf, "received_at": asOf}
	}
	sparkWrite(t, root, "input.json", input)
	sparkWrite(t, root, "plan.json", object{"as_of": asOf, "training_cutoff": asOf, "template": "course_home_v1", "domain": "course", "grant_ref": site.Grant, "feature_ref": site.Feature, "scope_ref": site.FullScope})
	sparkWrite(t, root, "budget.json", object{"max_rows": 1000, "max_buckets": 4, "max_popular_pairs": 10000})
	sparkWrite(t, root, site.Feature, demo["features"])
	sparkWrite(t, root, site.Grant, object{"valid_until": until, "purpose": "recommendation", "domain": "course"})
	sparkWrite(t, root, site.FullScope, object{"subjects_digest": child(input, "subjects")["sha256"], "rows": 2})
	t.Setenv("RR_SUBJECT_EXPORT", "true")
	t.Setenv("RR_SINK_ARCHIVE_FILE", filepath.Join(dir, "mount.json"))
	sparkWrite(t, dir, "mount.json", object{"mount_path": t.TempDir()})
	sparkWrite(t, dir, "targets.yaml", []byte(`sinks:
  archive:
    driver: hdfs
    connection_ref: archive
    by: [subject]
    scenes: [home]
    modes: [append]
    max_k: 20
`))
	registry, err := sink.OpenRegistry(t.Context(), filepath.Join(dir, "targets.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return app.Config{Protocol: 2, SubjectExport: true, SparkConfig: filepath.Join(dir, "site.json"), SparkProfile: filepath.Join(dir, "profile.json"), Sinks: registry, Now: func() time.Time { return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) }}, root, profile
}

func TestSparkConfigAndWorkspace(t *testing.T) {
	cfg, root, profile := sparkSite(t)
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, bad := range []app.Config{
		{Protocol: 1, SparkConfig: cfg.SparkConfig, SparkProfile: cfg.SparkProfile},
		{Protocol: 2, SparkConfig: cfg.SparkConfig},
		{Protocol: 2, SparkProfile: cfg.SparkProfile},
		{Protocol: 2, SparkConfig: cfg.SparkConfig, SparkProfile: cfg.SparkProfile, BatchConfig: "other"},
	} {
		if _, err := app.New(t.Context(), db, bad); err == nil {
			t.Fatal("错误部署获准启动")
		}
	}
	svc, err := app.New(t.Context(), db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(svc, Tokens{Admin: "manager", Service: "reader"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/models", "/v1/sinks", "/v2/workspace"} {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer manager")
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != 200 || strings.Contains(res.Body.String(), root) || strings.Contains(res.Body.String(), "test_reviewer") {
			t.Fatal(path, res.Code, res.Body)
		}
		switch path {
		case "/v1/models":
			if strings.Count(res.Body.String(), `"runtime":"spark"`) != 3 {
				t.Fatal(res.Body)
			}
		case "/v1/sinks":
			if !strings.Contains(res.Body.String(), `"sink_id":"archive"`) || strings.Contains(res.Body.String(), `"local"`) {
				t.Fatal(res.Body)
			}
		case "/v2/workspace":
			var reply object
			if err := json.Unmarshal(res.Body.Bytes(), &reply); err != nil || child(reply, "spark")["business_date"] != "2026-12-01" {
				t.Fatal(err, res.Body)
			}
			ops, err := contract("batch")
			if err != nil {
				t.Fatal(err)
			}
			for _, op := range ops {
				if op.name == "workspace" {
					if err := op.response.Validate(reply); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		req = httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer reader")
		res = httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != 403 {
			t.Fatal(path, res.Code)
		}
	}
	svc.Close()
	if _, err := app.New(t.Context(), db, app.Config{Protocol: 2}); err == nil {
		t.Fatal("Spark 目录回退到本机引擎")
	}
	child(profile, "plan", "scenes", "home")["max_per_group"] = 8
	sparkWrite(t, filepath.Dir(cfg.SparkProfile), "profile.json", profile)
	if _, err := app.New(t.Context(), db, cfg); err == nil {
		t.Fatal("漂移模板获准启动")
	}
}

// sparkFragment 输出一个带独立清单的 Parquet 分片。空桶也必须有清单。
func sparkFragment[T any](t *testing.T, root, role string, rows []T) warehouse.Part {
	t.Helper()
	p := warehouse.Part{Role: role, Path: role + "/bucket-0/files.json", Rows: int64(len(rows))}
	files := []object{}
	if len(rows) > 0 {
		var buf bytes.Buffer
		if err := parquet.Write(&buf, rows); err != nil {
			t.Fatal(err)
		}
		p.Bytes = int64(buf.Len())
		digest := sparkWrite(t, root, role+"/bucket-0/part.parquet", buf.Bytes())
		files = append(files, object{"name": "part.parquet", "sha256": digest, "rows": p.Rows, "bytes": p.Bytes})
	}
	p.Digest = sparkWrite(t, root, p.Path, files)
	return p
}

// sparkOutput 用本机样本代替集群返回；注册、指纹、审批、封存和交付均走真实服务。
func sparkOutput(t *testing.T, db *store.Store, root, id string) {
	t.Helper()
	var attempt string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err := db.Read.QueryRow("SELECT attempt_id FROM attempts WHERE resource LIKE ? AND state='submitted'", "%/"+id).Scan(&attempt); err == nil {
			break
		}
	}
	if attempt == "" {
		t.Fatal("未接到提交", id)
	}
	raw, err := os.ReadFile(filepath.Join(root, attempt))
	if err != nil {
		t.Fatal(err)
	}
	j, err := warehouse.ParseJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, j.Output)
	var roles []warehouse.Part
	counts := map[string]int64{}
	switch j.Phase {
	case "prepare":
		type query struct {
			ID    string `parquet:"user_id"`
			Scene string `parquet:"scene"`
		}
		type person struct {
			ID   string `parquet:"user_id"`
			Tags string `parquet:"interest_tags"`
		}
		type course struct {
			ID       string `parquet:"course_id"`
			Tags     string `parquet:"tags"`
			Category string `parquet:"category"`
			Status   string `parquet:"status"`
		}
		type viewed struct {
			ID   string `parquet:"user_id"`
			Item string `parquet:"course_id"`
		}
		roles = []warehouse.Part{
			sparkFragment(t, dst, "targets", []query{{"u1", "home"}, {"u2", "home"}}),
			sparkFragment(t, dst, "features.user", []person{{"u1", "x"}, {"u2", "y"}}),
			sparkFragment(t, dst, "features.item", []course{{"c1", "x", "x", "1"}}),
			sparkFragment(t, dst, "facts", []viewed{{"u2", "c1"}}),
			sparkFragment(t, dst, "exclusions", []viewed{{"u2", "c1"}}),
		}
	case "fit":
		type metadata struct {
			Scene   string `parquet:"scene"`
			Cutoff  string `parquet:"cutoff"`
			Input   string `parquet:"input_digest"`
			Feature string `parquet:"feature_digest"`
			Grant   string `parquet:"grant_digest"`
		}
		type summary struct {
			Name string `parquet:"name"`
		}
		roles = []warehouse.Part{
			sparkFragment(t, dst, "transformer", []metadata{{"home", doc["as_of"].(string), doc["input_digest"].(string), doc["feature_digest"].(string), doc["grant_digest"].(string)}}),
			sparkFragment(t, dst, "metrics", []summary{{"home"}}),
			sparkFragment(t, dst, "neighbors", []summary{}),
			sparkFragment(t, dst, "content", []summary{{"c1"}}),
			sparkFragment(t, dst, "popular", []summary{{"c1"}}),
		}
	case "predict":
		type list struct {
			ID    string `parquet:"sample_id"`
			Count int64  `parquet:"n"`
			Scene string `parquet:"scene"`
		}
		type item struct {
			ID     string `parquet:"sample_id"`
			Rank   int32  `parquet:"rank_no"`
			Item   string `parquet:"item_id"`
			Reason string `parquet:"reason"`
			Scene  string `parquet:"scene"`
		}
		type candidate struct {
			ID    string `parquet:"sample_id"`
			Item  string `parquet:"item_id"`
			Route string `parquet:"route"`
			Pos   int32  `parquet:"pos"`
		}
		rows := []item{{"u1", 1, "c1", "POPULAR", "home"}}
		roles = []warehouse.Part{
			sparkFragment(t, dst, "candidates", []candidate{{"u1", "c1", "popular", 1}}),
			sparkFragment(t, dst, "results", rows),
			sparkFragment(t, dst, "coverage", []list{{"u1", 1, "home"}, {"u2", 0, "home"}}),
		}
		counts = map[string]int64{"processed": 2, "nonempty": 1, "empty": 1, "short": 1, "cold": 1}
	}
	for _, r := range roles {
		counts[r.Role] = r.Rows
	}
	sparkWrite(t, dst, "metrics.json", counts)
	sparkWrite(t, dst, "result.json", object{"format": 1, "attempt_id": attempt, "phase": j.Phase, "fingerprint": j.Fingerprint, "counts": counts, "metrics_ref": "metrics.json", "roles": roles})
}

type sparkEndpoint struct {
	t       *testing.T
	cfg     app.Config
	ledger  string
	db      *store.Store
	svc     *app.Service
	site    *httptest.Server
	matcher *http.ServeMux
	routes  map[string]operation
}

func (api *sparkEndpoint) start() {
	t := api.t
	t.Helper()
	var err error
	api.db, err = store.Open(api.ledger)
	if err != nil {
		t.Fatal(err)
	}
	api.svc, err = app.New(t.Context(), api.db, api.cfg)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(api.svc, Tokens{Admin: "admin", Service: "service", Ingest: "ingest"})
	if err != nil {
		t.Fatal(err)
	}
	api.site = httptest.NewServer(h)
	if api.matcher != nil {
		return
	}
	api.matcher = http.NewServeMux()
	api.routes = map[string]operation{}
	ops, err := contract("batch")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range ops {
		api.matcher.Handle(op.pattern, http.NotFoundHandler())
		api.routes[op.pattern] = op
	}
}
func (api *sparkEndpoint) stop() {
	if api.site != nil {
		api.site.Close()
		api.site = nil
	}
	if api.svc != nil {
		api.svc.Close()
		api.svc = nil
	}
	if api.db != nil {
		api.db.Close()
		api.db = nil
	}
}

func (api *sparkEndpoint) request(method, path, token, key string, body any, want int, origins ...string) object {
	t := api.t
	t.Helper()
	var data bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&data).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), method, api.site.URL+path, &data)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	for _, origin := range origins {
		req.Header.Add("Origin", origin)
	}
	resp, err := api.site.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want || resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("%s %s 应返回 %d，实际 %d %s %v", method, path, want, resp.StatusCode, raw, err)
	}
	var result object
	if want < 300 && json.Unmarshal(raw, &result) != nil {
		t.Fatal("未返回 JSON")
	}
	if want < 300 {
		_, pattern := api.matcher.Handler(req)
		op, ok := api.routes[pattern]
		if !ok || op.status != want {
			t.Fatal("缺失接口契约", method, path)
		}
		if err := op.response.Validate(result); err != nil {
			t.Fatal(path, err, string(raw))
		}
	}
	return result
}

func TestSparkPublishAndDeliver(t *testing.T) {
	sparkPublication(t, "control")
}

func TestSparkRollbackAfterLogFailure(t *testing.T) {
	sparkPublication(t, "log_failure")
}

func TestSparkSubjectWithdrawal(t *testing.T) {
	sparkPublication(t, "withdraw")
}

func sparkPublication(t *testing.T, scenario string) {
	t.Helper()
	failRollbackLog := scenario == "log_failure"
	cfg, root, _ := sparkSite(t)
	if scenario == "hive" {
		cfg.Sinks = hiveSite(t)
	}
	api := sparkEndpoint{t: t, cfg: cfg, ledger: t.TempDir()}
	defer api.stop()
	api.start()
	call := func(method, path, key string, body any, want int) object {
		t.Helper()
		return api.request(method, "/v2/"+path, "admin", key, body, want)
	}
	wait := func(resource, id string) object {
		t.Helper()
		if resource != "deliveries" {
			sparkOutput(t, api.db, root, id)
		}
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			j := call("GET", resource+"/"+id, "", nil, 200)
			switch j["status"] {
			case "ready", "committed":
				return j
			case "running", "pending", "staging", "committing":
			default:
				t.Fatal("作业未完成", j)
			}
		}
		t.Fatal("作业超时", id)
		return nil
	}
	// 空工作区不允许预先暂停，也不能增加代次。
	call("PUT", "live", "", object{"action": "disable", "expected_generation": 0}, 409)
	cfgView := child(call("GET", "workspace", "", nil, 200), "spark")
	prep := child(cfgView, "prepare")
	asOf := child(prep, "source")["as_of"]
	child(prep, "execution")["buckets"] = 2
	call("POST", "datasets", "bad", prep, 422)
	child(prep, "execution")["buckets"] = 1
	ds := call("POST", "datasets", "prepare", prep, 202)["dataset_id"].(string)
	if call("POST", "datasets", "prepare", prep, 202)["dataset_id"] != ds {
		t.Fatal("同键重复提交")
	}
	wait("datasets", ds)
	plan := child(cfgView, "plan")
	plan["dataset_id"] = ds
	k := 20
	if scenario == "withdraw" {
		k = 3
		home := child(plan, "scenes", "home")
		home["recall"], home["recall_limits"], home["fallback_limit"] = []string{"popular"}, []int{7}, 7
		home["pool_size"], home["max_per_group"] = 10, 3
		child(plan, "history")["max_sessions"] = 2
	}
	fit := object{"plan": plan, "kind": "production", "training_cutoff": asOf, "evaluation_k": k}
	mid := call("POST", "models", "fit", fit, 202)["model_id"].(string)
	model := wait("models", mid)
	predict := object{"dataset_id": ds, "model_id": mid, "as_of": asOf, "scenes": []string{"home"}, "top_k": k}
	call("POST", "predictions", "early", predict, 409)
	review := object{"action": "approve", "digest": model["digest"], "expected_generation": 0}
	call("PUT", "models/"+mid+"/approval", "", review, 200)
	if scenario == "withdraw" {
		predict["top_k"] = 20
		call("POST", "predictions", "wrong-k", predict, 422)
		predict["top_k"] = k
	}
	bid := call("POST", "predictions", "predict", predict, 202)["build_id"].(string)
	build := wait("builds", bid)
	if call("GET", "workspace", "", nil, 200)["publishable_id"] != bid {
		t.Fatal("未返回可发布版本")
	}
	preview := object{"build_id": bid, "subject_id": "u1", "top_k": k, "scene": "home"}
	if scenario == "withdraw" {
		preview["top_k"] = k + 1
		call("POST", "previews", "", preview, 422)
		preview["top_k"] = 1
	}
	if got := call("POST", "previews", "", preview, 200); len(got["items"].([]any)) != 1 {
		t.Fatal("名单缺失")
	}
	preview["subject_id"] = "u2"
	if got := call("POST", "previews", "", preview, 200); len(got["items"].([]any)) != 0 {
		t.Fatal("已学课程被推荐")
	}
	change := object{"action": "publish", "build_id": bid, "expected_generation": 1, "confirmed_catalog_digest": build["catalog_digest"]}
	if got := call("PUT", "live", "", change, 200); got["enabled"] != true || got["active_id"] != bid || got["catalog_id"] != bid {
		t.Fatal("首次发布应启用并采纳完整目录", got)
	}
	call("PUT", "live", "", change, 409)
	spec := object{"build_id": bid, "scene": "home", "sink_id": "archive", "by": "subject", "mode": "append", "expected_generation": 2, "business_date": cfgView["business_date"], "top_k": k}
	if scenario == "hive" {
		hiveFlow(t, &api, cfgView, spec)
		return
	}
	if scenario == "withdraw" {
		spec["top_k"] = k + 1
		call("POST", "deliveries", "too-many", spec, 422)
		spec["top_k"] = 1
	}
	delivery := call("POST", "deliveries", "send", spec, 202)["delivery_id"].(string)
	receipt := wait("deliveries", delivery)
	if receipt["row_count"] != float64(1) || !strings.HasPrefix(receipt["receipt"].(string), "hdfs-") {
		t.Fatal(receipt)
	}
	api.stop()
	api.start()
	if call("POST", "deliveries", "send", spec, 202)["receipt"] != receipt["receipt"] {
		t.Fatal("重启后未恢复原号回执")
	}
	if scenario == "withdraw" {
		if child(receipt, "spec")["top_k"] != float64(1) {
			t.Fatal("回执未绑定交付 K", receipt)
		}
		spec["top_k"] = k
		call("POST", "deliveries", "send", spec, 409)
		spec["top_k"] = 1
		for _, strategy := range []object{child(model, "strategy"), child(build, "strategy")} {
			if strategy["top_k"] != float64(k) || strategy["algorithm"] != "popular" ||
				strategy["content_limit"] != float64(0) || strategy["cf_limit"] != float64(0) || strategy["fallback_limit"] != float64(7) {
				t.Fatal("预测未沿用已审批的召回策略", strategy)
			}
		}
		sparkWithdraw(t, &api, root, prep, predict, spec, receipt)
		return
	}
	if got := call("PUT", "live", "", object{"action": "disable", "expected_generation": 2}, 200); got["enabled"] != false {
		t.Fatal(got)
	}
	if got := call("GET", "deliveries/"+delivery, "", nil, 200); got["status"] != "invalidated" || got["receipt"] != receipt["receipt"] {
		t.Fatal("停用后未保留已失效批次的回执", got)
	}
	spec["expected_generation"] = 3
	call("POST", "deliveries", "disabled", spec, 403)
	// B 在暂停期间发布。只有显式恢复允许重新交付。
	newID := call("POST", "predictions", "predict-again", predict, 202)["build_id"].(string)
	next := wait("builds", newID)
	change["expected_generation"], change["build_id"], change["confirmed_catalog_digest"] = 3, newID, next["catalog_digest"]
	if got := call("PUT", "live", "", change, 200); got["previous_id"] != bid || got["active_id"] != newID || got["catalog_id"] != newID || got["enabled"] != false {
		t.Fatal("暂停期间的发布改变开关或目录", got)
	}
	spec["build_id"], spec["expected_generation"] = newID, 4
	call("POST", "deliveries", "paused-B", spec, 403)
	api.stop()
	api.start()
	if got := child(call("GET", "workspace", "", nil, 200), "live"); got["enabled"] != false || got["active_id"] != newID {
		t.Fatal("重启后丢失暂停状态", got)
	}
	if got := call("PUT", "live", "", object{"action": "resume", "expected_generation": 4}, 200); got["enabled"] != true || got["active_id"] != newID {
		t.Fatal("新版本显式恢复失败", got)
	}
	// 回退仅恢复策略指针。保留目录 B，禁用历史主体池 A，并永久退役 B。
	checkRollback := func(got object) {
		t.Helper()
		if got["previous_id"] != nil || got["active_id"] != bid || got["catalog_id"] != newID ||
			got["enabled"] != false || got["generation"] != float64(6) {
			t.Fatal("回退错误恢复历史名单或改动目录", got)
		}
	}
	rollback := object{"action": "rollback", "expected_generation": 5}
	if failRollbackLog {
		sparkFailRollbackLog(t, &api, newID)
	} else {
		checkRollback(call("PUT", "live", "", rollback, 200))
	}
	api.stop()
	api.start()
	workspace := call("GET", "workspace", "", nil, 200)
	checkRollback(child(workspace, "live"))
	if failRollbackLog {
		var logged, retired int
		if err := api.db.Read.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM live_log WHERE generation=6 AND action='rollback' AND enabled=0 AND active_id=? AND catalog_id=?),
 (SELECT count(*) FROM retired WHERE generation=6 AND reason='rollback' AND build_id=?)`, bid, newID, newID).Scan(&logged, &retired); err != nil || logged != 1 || retired != 1 {
			t.Fatal("未按原意图恢复日志或退役记录", logged, retired, err)
		}
		call("PUT", "live", "", rollback, 409)
		return
	}
	if workspace["publishable_id"] != nil {
		t.Fatal("回退版本成为发布候选", workspace["publishable_id"])
	}
	for _, action := range []string{"rollback", "resume"} {
		call("PUT", "live", "", object{"action": action, "expected_generation": 6}, 409)
	}
	for _, old := range []string{bid, newID} {
		preview["build_id"], preview["subject_id"] = old, "u1"
		call("POST", "previews", "", preview, 409)
		spec["build_id"], spec["expected_generation"] = old, 6
		call("POST", "deliveries", "retired-"+old, spec, 403)
		change["build_id"], change["expected_generation"] = old, 6
		call("PUT", "live", "", change, 409)
	}
	checkRollback(child(call("GET", "workspace", "", nil, 200), "live"))
	// 只有新建名单 C、确认目录并显式恢复后，才能产生新的交付。
	freshID := call("POST", "predictions", "predict-fresh", predict, 202)["build_id"].(string)
	fresh := wait("builds", freshID)
	change["build_id"], change["confirmed_catalog_digest"] = freshID, fresh["catalog_digest"]
	if got := call("PUT", "live", "", change, 200); got["enabled"] != false || got["catalog_id"] != freshID || got["active_id"] != freshID {
		t.Fatal("重新发布未保留暂停状态", got)
	}
	spec["build_id"], spec["expected_generation"] = freshID, 7
	call("POST", "deliveries", "paused-C", spec, 403)
	preview["build_id"] = bid
	call("POST", "previews", "", preview, 409)
	if got := call("PUT", "live", "", object{"action": "resume", "expected_generation": 7}, 200); got["enabled"] != true || got["active_id"] != freshID {
		t.Fatal("显式恢复新名单失败", got)
	}
	spec["expected_generation"] = 8
	freshDelivery := call("POST", "deliveries", "send-fresh", spec, 202)["delivery_id"].(string)
	if got := wait("deliveries", freshDelivery); got["row_count"] != float64(1) || got["receipt"] == receipt["receipt"] {
		t.Fatal("交付沿用旧批次", got)
	}
	review["action"], review["expected_generation"] = "revoke", 8
	call("PUT", "models/"+mid+"/approval", "", review, 200)
	if child(call("GET", "workspace", "", nil, 200), "live")["enabled"] != false {
		t.Fatal("撤销后名单仍启用")
	}
	preview["build_id"] = freshID
	call("POST", "previews", "", preview, 409)
	spec["expected_generation"] = 9
	call("POST", "deliveries", "revoked", spec, 403)
	review["action"], review["expected_generation"] = "approve", 9
	call("PUT", "models/"+mid+"/approval", "", review, 409)
	checkSparkControlLedger(t, api.db, ds, mid, bid, newID, freshID, delivery, freshDelivery, build["catalog_digest"].(string))
}

// 仅在本测试的临时数据库中让第六代日志写入失败。日志、退役记录与控制状态
// 均不得提交。故障后需保留未决意图，以便重启时和已写入的签名指针对账。
func sparkFailRollbackLog(t *testing.T, api *sparkEndpoint, current string) {
	t.Helper()
	exec := func(stmt string) {
		t.Helper()
		err := api.db.Write(t.Context(), func(tx *sql.Conn) error {
			_, err := tx.ExecContext(t.Context(), stmt)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER spark_test_log_error BEFORE INSERT ON live_log WHEN NEW.generation=6
 BEGIN SELECT RAISE(ABORT,'TEST_LOG_FAILURE'); END`)
	api.request("PUT", "/v2/live", "admin", "", object{"action": "rollback", "expected_generation": 5}, 500)
	var generation, logged, retired int
	var active, pending string
	err := api.db.Read.QueryRowContext(t.Context(), `SELECT json_extract(doc,'$.Generation'),json_extract(doc,'$.Active'),
 json_extract(doc,'$.Pending.Action'),(SELECT count(*) FROM live_log),(SELECT count(*) FROM retired)
 FROM spark_api_control WHERE id=1`).Scan(&generation, &active, &pending, &logged, &retired)
	if err != nil || generation != 5 || active != current || pending != "rollback" || logged != 5 || retired != 0 {
		t.Fatal("日志失败后应用了部分回退", generation, active, pending, logged, retired, err)
	}
	exec("DROP TRIGGER spark_test_log_error")
}

// 核对独立审计表，失败请求不能消耗代次，也不能产生虚构的依赖关系。
func checkSparkControlLedger(t *testing.T, db *store.Store, ds, model, a, b, c, first, last, digest string) {
	t.Helper()
	type entry struct {
		action, active, catalog string
		enabled                 bool
	}
	expected := []entry{
		{"approve", "", "", false},
		{"publish", a, a, true},
		{"disable", a, a, false},
		{"publish", b, b, false},
		{"resume", b, b, true},
		{"rollback", a, b, false},
		{"publish", c, c, false},
		{"resume", c, c, true},
		{"revoke", c, c, false},
	}
	rows, err := db.Read.QueryContext(t.Context(), `SELECT generation,action,IFNULL(active_id,''),IFNULL(catalog_id,''),enabled,actor,at_us,IFNULL(confirmed_digest,'') FROM live_log ORDER BY generation`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for i, want := range expected {
		var got entry
		var generation, at int64
		var actor, confirmed string
		if !rows.Next() {
			t.Fatal("缺少控制日志", i+1, rows.Err())
		}
		if err := rows.Scan(&generation, &got.action, &got.active, &got.catalog, &got.enabled, &actor, &at, &confirmed); err != nil {
			t.Fatal(err)
		}
		if generation != int64(i+1) || got != want || actor == "" || at <= 0 || want.action == "publish" && confirmed != digest {
			t.Fatalf("控制日志代次 %d 不符，实际 %+v，预期 %+v", generation, got, want)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("存在未提交动作的额外日志", rows.Err())
	}
	var retiredID, reason string
	var retiredAt, count int
	if err := db.Read.QueryRowContext(t.Context(), `SELECT build_id,generation,reason,(SELECT count(*) FROM retired) FROM retired`).Scan(&retiredID, &retiredAt, &reason, &count); err != nil || retiredID != b || retiredAt != 6 || reason != "rollback" || count != 1 {
		t.Fatal("独立退役记录与回退不一致", retiredID, retiredAt, reason, count, err)
	}
	links := [][2]string{
		{"dataset/" + ds, "model/" + model},
		{"build/" + a, "delivery/" + first},
		{"build/" + c, "delivery/" + last},
	}
	for _, id := range []string{a, b, c} {
		links = append(links, [2]string{"model/" + model, "build/" + id}, [2]string{"dataset/" + ds, "build/" + id})
	}
	for _, pair := range links {
		if err := db.Read.QueryRowContext(t.Context(), "SELECT count(*) FROM lineage WHERE parent=? AND child=?", pair[0], pair[1]).Scan(&count); err != nil || count != 1 {
			t.Fatal("缺少资源依赖", pair, err)
		}
	}
}

// TestSparkRecoveryHTTP 真正监听回环端口，中断后关闭服务和数据库，再用同目录启动。
// 模拟提交应答丢失，只有按原标签查询后才知道应用号。
func TestSparkRecoveryHTTP(t *testing.T) {
	cfg, root, profile := sparkSite(t)
	ledger := t.TempDir()
	dir := filepath.Dir(cfg.SparkConfig)
	sparkWrite(t, dir, "gateway", []byte(`#!/bin/sh
set -eu
dir=$(dirname "$0")
case "$1" in
--master)
   for arg in "$@"; do
     if [ "${last:-}" = --job-ref ]; then printf 'submit %s\n' "$arg" >> "$dir/actions"; fi
     last=$arg
   done
   exit 72 ;;
lookup)
   [ -e "$dir/recovered" ] || exit 72
   if [ -f "$dir/killed" ]; then state=cancelled; else state=running; fi
   printf '{"attempt_id":"%s","remote_id":"application_123_456","state":"%s"}\n' "$2" "$state" ;;
kill)
   test "$3" = application_123_456
   printf 'kill %s\n' "$2" >> "$dir/actions"
   touch "$dir/killed" ;;
*) exit 1 ;;
esac
`))
	api := sparkEndpoint{t: t, cfg: cfg, ledger: ledger}
	defer api.stop()
	api.start()
	request := api.request
	var err error
	for _, op := range api.routes {
		method, path, _ := strings.Cut(op.pattern, " ")
		path = strings.ReplaceAll(path, "{id}", "attempt")
		for _, role := range []string{"service", "ingest"} {
			request(method, path, role, "", nil, 403)
		}
	}
	request("POST", "/v2/workspace", "admin", "", nil, 405)
	request("GET", "/v2/datasets", "admin", "", nil, 405)
	request("HEAD", "/v2/workspace", "admin", "", nil, 405)
	request("GET", "/v2/workspace", "", "", nil, 401)
	request("GET", "/v2/workspace", "admin", "", nil, 403, "https://other.invalid")
	request("GET", "/v2/workspace", "admin", "", nil, 403, api.site.URL, "https://other.invalid")
	request("GET", "/v2/workspace", "admin", "", nil, 200, api.site.URL)
	request("POST", "/v1/builds", "admin", "", nil, 404)
	request("GET", "/v1/workspace", "admin", "", nil, 404)
	request("PUT", "/v2/blocks", "admin", "", object{"item_id": "c1", "blocked": true, "expected_generation": 0}, 403)
	prep := child(profile, "prepare")
	request("POST", "/v2/datasets", "admin", "", prep, 422)
	first := request("POST", "/v2/datasets", "admin", "lost", prep, 202)
	id := first["dataset_id"].(string)
	path := "/v2/datasets/" + id
	wait := func(field, expected string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
			result := request("GET", path, "admin", "", nil, 200)
			if result[field] == expected {
				return
			}
			if result["status"] == "failed" {
				t.Fatal(result)
			}
		}
		t.Fatalf("等待 %s=%s 超时", field, expected)
	}
	wait("stage", "reconciling")
	request("POST", "/v2/datasets", "admin", "other", prep, 409)
	child(prep, "execution")["buckets"] = 2
	request("POST", "/v2/datasets", "admin", "lost", prep, 409)
	child(prep, "execution")["buckets"] = 1
	api.stop()
	blockedRestart := func() {
		t.Helper()
		db, err := store.Open(ledger)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if service, err := app.New(t.Context(), db, cfg); err == nil {
			service.Close()
			t.Fatal("部署范围变化后仍接管旧任务")
		}
	}
	grant, err := warehouse.ReadObject(filepath.Join(root, "grant.json"))
	if err != nil {
		t.Fatal(err)
	}
	grant["purpose"] = "public_replay"
	sparkWrite(t, root, "grant.json", grant)
	blockedRestart()
	grant["purpose"] = "recommendation"
	sparkWrite(t, root, "grant.json", grant)
	sparkWrite(t, dir, "recovered", []byte("yes"))
	api.start()
	if replay := request("POST", "/v2/datasets", "admin", "lost", prep, 202); replay["dataset_id"] != id {
		t.Fatal("重启后重新发起尝试")
	}
	request("GET", "/v2/models/"+id, "admin", "", nil, 404)
	request("POST", path+"/cancel", "service", "", nil, 403)
	request("POST", path+"/cancel", "admin", "", nil, 200)
	wait("status", "cancelled")
	request("POST", path+"/cancel", "admin", "", nil, 200)
	var attempt string
	if err = api.db.Read.QueryRow("SELECT attempt_id FROM attempts WHERE engine='spark' AND state='cancelled' AND remote_id='application_123_456'").Scan(&attempt); err != nil {
		t.Fatal(err)
	}
	actions, err := os.ReadFile(filepath.Join(dir, "actions"))
	if err != nil || string(actions) != "submit "+attempt+"\nkill "+attempt+"\n" {
		t.Fatal("非原号或重复操作", err, string(actions))
	}
	var n int
	if err = api.db.Read.QueryRow("SELECT (SELECT count(*) FROM attempts)+(SELECT count(*) FROM datasets)").Scan(&n); err != nil || n != 1 {
		t.Fatal("发生了二次执行或本机回退", n, err)
	}
	api.stop()
	originalClock := api.cfg.Now
	api.cfg.Now = func() time.Time { return time.Now().AddDate(20, 0, 0) }
	api.start()
	request("POST", "/v2/datasets", "admin", "expired", prep, 422)
	request("GET", path, "admin", "", nil, 200)
	if w := request("GET", "/v2/workspace", "admin", "", nil, 200); child(w, "live")["enabled"] != false || w["publishable_id"] != nil {
		t.Fatal("过期授权仍可用")
	}
	api.stop()
	api.cfg.Now = originalClock
	// 新授权期只接管更新的业务日。旧记录保留用于域内审计，不在新工作区暴露。
	oldPrepare, err := json.Marshal(prep)
	if err != nil {
		t.Fatal(err)
	}
	const next = "2026-12-02T00:00:00+08:00"
	child(prep, "source")["as_of"] = next
	child(prep, "source")["batch_id"] = "batch_20261202"
	child(profile, "plan", "split")["complete_through"] = next
	sparkWrite(t, dir, "profile.json", profile)
	plan, err := warehouse.ReadObject(filepath.Join(root, "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	plan["as_of"], plan["training_cutoff"] = next, next
	sparkWrite(t, root, "plan.json", plan)
	input, err := warehouse.ReadObject(filepath.Join(root, "input.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range input {
		values := entry.(object)
		values["complete_through"], values["received_at"] = next, next
	}
	sparkWrite(t, root, "input.json", input)
	api.start()
	request("GET", path, "admin", "", nil, 404)
	request("POST", path+"/cancel", "admin", "", nil, 404)
	request("POST", "/v2/datasets", "admin", "lost", json.RawMessage(oldPrepare), 409)
	if w := request("GET", "/v2/workspace", "admin", "", nil, 200); len(w["recent_jobs"].([]any)) != 0 || child(w, "spark")["business_date"] != "2026-12-02" {
		t.Fatal("旧批次记录出现在新工作区")
	}
}
