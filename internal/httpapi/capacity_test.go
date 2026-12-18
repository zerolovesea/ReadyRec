//go:build darwin || linux

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCapacity 通过公开接口检查纯规则小表。每组新开一个进程，避免前一组抬高 RSS 峰值。
func TestCapacity(t *testing.T) {
	if os.Getenv("RR_CAPACITY") != "1" {
		t.Skip("设置 RR_CAPACITY=1 启用容量测试")
	}
	seconds := 10
	if val := os.Getenv("RR_CAPACITY_SECONDS"); val != "" {
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > 3600 {
			t.Fatal("RR_CAPACITY_SECONDS 应为 1 至 3600 的整数")
		}
		seconds = n
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	selected := os.Getenv("RR_CAPACITY_CASE")
	for _, n := range []int{1000, 5000, 10000} {
		for _, count := range []int{1, 4} {
			name := fmt.Sprintf("%dx%d", n, count)
			if selected == name {
				runCapacity(t, n, []string{"default", "home", "detail", "discover"}[:count], seconds)
				return
			}
			if selected == "" {
				t.Run(name, func(t *testing.T) {
					cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestCapacity$", "-test.v")
					cmd.Env = append(os.Environ(), "RR_CAPACITY_CASE="+name)
					out, err := cmd.CombinedOutput()
					t.Logf("%s", out)
					if err != nil {
						t.Error(err)
					}
				})
			}
		}
	}
	if selected != "" {
		t.Fatal("未知 RR_CAPACITY_CASE", selected)
	}
}

// 每个主题覆盖 50 条物品和 50 个主体，同主题内每 10 条有一个相同的标题词。
func capacityTables(n int) map[string]string {
	var items, people, events strings.Builder
	items.WriteString("编号,名称,栏目,上架,展示组,主题\n")
	people.WriteString("访客号,兴趣\n")
	events.WriteString("事件,会话,资源,时间\n")
	for i := range n {
		fmt.Fprintf(&items, "i%05d,t%d v%d,c%d,是,g%d,k%d\n", i, i/10, i, i/50, i, i/50)
		fmt.Fprintf(&people, "u%d,k%d\n", i, i/50)
		fmt.Fprintf(&events, "e%d,s%d,i%05d,2026-12-15T00:00:%02dZ\n", i, i/10, i, i%10)
	}
	return map[string]string{"items": items.String(), "people": people.String(), "events": events.String()}
}

func capacityDataset(f *flow, tables map[string]string) object {
	spec := multiConfig(f.t, "related/dataset.json")
	var inputs []object
	for _, name := range []string{"items", "people", "events"} {
		inputs = append(inputs, object{"name": name, "import_id": f.upload(tables[name], 201)})
	}
	spec["inputs"] = inputs
	extract := object{"mode": "single", "on_unmapped": "keep"}
	outputs := spec["outputs"].(object)
	mapping := outputs["catalog"].(object)["mapping"].(object)
	mapping["features"] = []object{{"key": "topics", "kind": "tags", "column": "主题", "extract": extract}}
	outputs["subjects"] = object{"from": "people", "subject_id": "访客号", "column": "兴趣", "extract": extract}
	outputs["events"] = object{"from": "events", "mapping": object{
		"event_id": "事件", "session_id": "会话", "item_id": "资源", "event_time": "时间",
	}}
	job := f.call("prepareDataset", "", "capacity-dataset", spec, 202)
	return capacityReady(f, "getDataset", job["dataset_id"].(string))
}

func capacityReady(f *flow, op, id string) object {
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		job := f.call(op, id, "", nil, 200)
		switch job["status"] {
		case "ready":
			return job
		case "running", "pending":
			time.Sleep(25 * time.Millisecond)
		default:
			f.t.Fatalf("%s 状态 %v，错误 %v", op, job["status"], job["error"])
		}
	}
	f.t.Fatalf("%s 超时", op)
	return nil
}

func capacityProbe(f *flow, scenes []string, blocked bool) {
	for _, scene := range scenes {
		query := object{"seed_item_id": "i00000", "scene": scene, "top_k": 10}
		items := f.call("recommend", "", "", query, 200)["items"].([]any)
		found := slices.ContainsFunc(items, func(it any) bool { return it.(object)["item_id"] == "i00001" })
		if found == blocked {
			f.t.Fatalf("场景 %s 停荐状态不符", scene)
		}
	}
}

func runCapacity(t *testing.T, n int, scenes []string, seconds int) {
	f := newFlow(t)
	tables := capacityTables(n)
	start := time.Now()
	dataset := capacityDataset(f, tables)
	prepared := time.Since(start)
	build := multiConfig(t, "related/build.json")
	build["dataset_id"] = dataset["dataset_id"]
	strategy := build["strategy"].(object)
	strategy["interest_feature"] = "topics"
	if len(scenes) > 1 {
		extra := object{}
		for _, s := range scenes[1:] {
			extra[s] = strategy
		}
		build["scenes"] = extra
	}
	submit := func(key string) string {
		return f.call("createBuild", "", key, build, 202)["build_id"].(string)
	}
	start = time.Now()
	job := capacityReady(f, "getBuild", submit("capacity-first"))
	built := time.Since(start)
	report := job["report"].(object)
	if report["active_count"] != float64(n) || report["matched_subjects"] != float64(n) || len(report["scene_reports"].([]any)) != len(scenes) {
		t.Fatal("构建覆盖与输入不一致")
	}
	f.call("changeLive", "", "", publishBody(job, 0), 200)
	capacityProbe(f, scenes, false)
	server := httptest.NewServer(f.handler)
	defer server.Close()
	server.Client().Timeout = 30 * time.Second
	const qps = 10
	total := seconds * qps
	results := make(chan capacityResult, total)
	var rebuild string
	start = time.Now()
	for i := range total {
		time.Sleep(time.Until(start.Add(time.Duration(i) * time.Second / qps)))
		if i == total/5 {
			rebuild = submit("capacity-rebuild")
		}
		if i == total/2 {
			f.call("setBlocked", "", "", object{"item_id": "i00001", "blocked": true, "expected_generation": 1}, 200)
		}
		go func() { results <- capacityQuery(t.Context(), f, server, i, n, scenes[i%len(scenes)], i >= total/2) }()
	}
	latencies := make(map[string][]time.Duration)
	failures := 0
	for range total {
		r := <-results
		latencies[r.kind] = append(latencies[r.kind], r.latency)
		if r.err != nil {
			if failures == 0 {
				t.Errorf("首个错误 %v", r.err)
			}
			failures++
		}
		if r.feedback > 0 {
			latencies["feedback"] = append(latencies["feedback"], r.feedback)
		}
	}
	capacityReady(f, "getBuild", rebuild)
	capacityProbe(f, scenes, true)
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	rss := int64(usage.Maxrss)
	if runtime.GOOS == "linux" {
		rss *= 1024
	}
	t.Logf("N=U=E=%d S=%d prepare=%.3fs build=%.3fs peakRSS=%.1fMiB failures=%d/%d", n, len(scenes), prepared.Seconds(), built.Seconds(), float64(rss)/(1<<20), failures, total)
	if len(scenes) == 1 && (built > 120*time.Second || rss >= 2<<30) {
		t.Error("单场景构建耗时或峰值内存超标")
	}
	capacityPercentiles(t, latencies)
}

func capacityPercentiles(t *testing.T, latencies map[string][]time.Duration) {
	for _, kind := range []string{"detail", "recent", "tags", "feedback"} {
		times := latencies[kind]
		if len(times) == 0 {
			t.Errorf("缺少 %s 采样", kind)
			continue
		}
		slices.Sort(times)
		// 最近秩法以 ceil(p*n/100) 为序号，Go 下标从零开始。
		ms := func(p int) float64 { return float64(times[(p*len(times)-1)/100]) / float64(time.Millisecond) }
		t.Logf("%s n=%d P50=%.3f P95=%.3f P99=%.3f ms", kind, len(times), ms(50), ms(95), ms(99))
		if ms(95) >= 100 {
			t.Errorf("%s P95 超标", kind)
		}
	}
}

type capacityResult struct {
	kind              string
	latency, feedback time.Duration
	err               error
}

// 查询通过真实本地 HTTP 连接。计时截止响应体读完，结果校验及后续反馈单独计算。
func capacityQuery(ctx context.Context, f *flow, server *httptest.Server, i, n int, scene string, blocked bool) capacityResult {
	var result capacityResult
	post := func(op string, body object, elapsed *time.Duration) (object, error) {
		route := f.ops[op]
		_, path, _ := strings.Cut(route.pattern, " ")
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+path, bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+route.role)
		start := time.Now()
		res, err := server.Client().Do(req)
		if err != nil {
			*elapsed = time.Since(start)
			return nil, err
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		*elapsed = time.Since(start)
		if err != nil {
			return nil, err
		}
		if res.StatusCode != 200 {
			return nil, fmt.Errorf("%s HTTP %d %s", op, res.StatusCode, raw)
		}
		var out object
		if err = json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
		return out, route.response.Validate(out)
	}
	first := (i * 37 % (n / 50)) * 50
	ids := make([]string, 5)
	for k := range ids {
		ids[k] = fmt.Sprintf("i%05d", first+k)
	}
	query := object{"scene": scene, "top_k": 10}
	result.kind = []string{"detail", "recent", "tags"}[i%3]
	switch result.kind {
	case "detail":
		query["seed_item_id"] = ids[0]
	case "recent":
		query["recent_item_ids"] = ids
	case "tags":
		query["interest_tags"] = []string{fmt.Sprintf("k%d", first/50)}
	}
	reply, err := post("recommend", query, &result.latency)
	if err != nil {
		result.err = err
		return result
	}
	items := reply["items"].([]any)
	seen := map[string]bool{}
	if result.kind == "detail" {
		seen[ids[0]] = true
	} else if result.kind == "recent" {
		for _, id := range ids {
			seen[id] = true
		}
	}
	for k, item := range items {
		id := item.(object)["item_id"].(string)
		if seen[id] || blocked && id == "i00001" || item.(object)["rank"] != float64(k+1) {
			result.err = fmt.Errorf("返回种子、重复、已停荐或错排的物品 %s", id)
			return result
		}
		seen[id] = true
	}
	if len(items) != 10 {
		result.err = fmt.Errorf("%s 数量异常 %d", result.kind, len(items))
		return result
	}
	if scene == "default" {
		event := object{"event_id": fmt.Sprintf("show%d", i), "action": "impression", "position": 1, "item_id": items[0].(object)["item_id"], "event_time": time.UnixMicro(f.now.Load()).UTC()}
		_, result.err = post("ingestFeedback", object{"request_id": reply["request_id"], "events": []object{event}}, &result.feedback)
	}
	return result
}
