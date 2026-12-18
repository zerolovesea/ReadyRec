package batch

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"readyrec/internal/source/local"
	"readyrec/internal/testutil/coursefixture"
)

const (
	capacityTargets = 50_000
	capacityCourses = 3_000
	capacityK       = 20
)

// TestBatchCapacity 每档在独立进程运行，便于用系统工具测峰值 RSS。
func TestBatchCapacity(t *testing.T) {
	value := os.Getenv("RR_BATCH_CAPACITY")
	if value == "" {
		t.Skip("请设置 RR_BATCH_CAPACITY 指定事件数")
	}
	events, err := strconv.Atoi(value)
	if err != nil || !slices.Contains([]int{100_000, 1_000_000, 1_800_000}, events) {
		t.Fatal("RR_BATCH_CAPACITY 取 100000、1000000 或 1800000")
	}
	s, d := sample(t)
	if d.Source.Days != 90 {
		t.Fatal("预期 90 天窗口")
	}
	start := time.Now()
	s.ConfigPath = capacitySource(t, &d, events)
	t.Logf("events=%d users=%d courses=%d k=%d gomaxprocs=%d buckets=%d generate=%v",
		events, capacityTargets, capacityCourses, capacityK, runtime.GOMAXPROCS(0), d.Execution.Buckets, time.Since(start))

	refresh := time.Now()
	ds := run(t, s, "Dataset", "prepare", d.Prepare)
	counts := ds["counts"].(map[string]any)
	t.Logf("prepare=%v counts=%v", time.Since(refresh), counts)
	for name, want := range map[string]int{"events": events, "targets": capacityTargets, "catalog": capacityCourses, "cold": capacityTargets / 100, "duplicates": 0, "unmatched": 0} {
		if counts[name] != float64(want) {
			t.Fatalf("%s got %v, want %d", name, counts[name], want)
		}
	}
	datasetID := ds["dataset_id"].(string)
	start = time.Now()
	prod := run(t, s, "Model", "fit", fit(t, d, datasetID, "production"))
	t.Logf("fit=%v report=%v", time.Since(start), prod["report"])
	modelID := prod["model_id"].(string)
	start = time.Now()
	review := map[string]any{"action": "approve", "expected_generation": 0, "digest": prod["digest"]}
	if call(t, s, "reviewModel", modelID, "", review)["approval"] != "approved" {
		t.Fatal("审批失败")
	}
	t.Logf("approve=%v", time.Since(start))
	start = time.Now()
	p := predict{Model: modelID, Dataset: datasetID, At: d.Source.At, Scenes: []string{"home"}, K: capacityK}
	build := run(t, s, "Build", "score", p)
	t.Logf("predict=%v coverage=%v", time.Since(start), build["coverage"])
	start = time.Now()
	capacityCheck(t, s, build["build_id"].(string), events/capacityTargets)
	t.Logf("check=%v refresh=%v", time.Since(start), time.Since(refresh))
}

// 各步长与课程数互质，同一用户在窗口内不重复学习同一门课。
func capacityCourse(user, step int) int {
	strides := [...]int{1, 7, 13, 17, 19, 23, 29}
	return (user*31 + step*strides[user%len(strides)]) % capacityCourses
}

// 仅替换隔离测试批次的五张表。边生成边计算 SHA-256，避免把整个 CSV 装入堆。
func capacitySource(t *testing.T, d *input, events int) string {
	t.Helper()
	path := coursefixture.Register(t, demo, &d.Prepare)
	var config struct {
		Batches []local.Batch `json:"batches"`
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	b := config.Batches[0]
	for role, file := range b.Files {
		f, err := os.OpenFile(filepath.Join(filepath.Dir(path), file.Path), os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		out := bufio.NewWriterSize(io.MultiWriter(f, h), 128<<10)
		file.Start = d.Source.At.AddDate(0, 0, -d.Source.Days)
		capacityRows(out, role, file.Start, events/capacityTargets)
		err = out.Flush()
		if closeErr := f.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil {
			t.Fatal(err)
		}
		file.SHA = fmt.Sprintf("%x", h.Sum(nil))
		b.Files[role] = file
	}
	raw, err = json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func capacityRows(w io.Writer, role string, start time.Time, perUser int) {
	header, suffix := "", ""
	if role == "subject_history" || role == "catalog_history" {
		header = ",start,stop,known,rev"
		at := start.Format(time.RFC3339)
		suffix = "," + at + ",," + at + ",1"
	}
	switch role {
	case "subjects", "subject_history":
		fmt.Fprintln(w, "user_id,interest_tags"+header)
		n := capacityTargets
		if role == "subject_history" {
			n += 100 // 只存在于历史，未进入当前授权目标清单。
		}
		for u := 0; u < n; u++ {
			fmt.Fprintf(w, "U%d,T%d%s\n", u, capacityCourse(u, 0)%75, suffix)
		}
	case "catalog", "catalog_history":
		fmt.Fprintln(w, "course_id,tags,category,status"+header)
		for c := 0; c < capacityCourses; c++ {
			state := 1
			if c%50 == 0 {
				state = 0
			}
			fmt.Fprintf(w, "C%d,T%d,G%d,%d%s\n", c, c%75, c%11, state, suffix)
		}
	case "interactions":
		fmt.Fprintln(w, "event_id,user_id,course_id,behavior,event_time,session_id,scene,arrival")
		for u := 0; u < capacityTargets; u++ {
			action := "study"
			if u%100 == 0 {
				action = "click"
			}
			for i := 0; i < perUser; i++ {
				day := (u*7 + (i/2)*17) % 90
				when := start.AddDate(0, 0, day).Add(time.Duration(i%2) * time.Minute).Format(time.RFC3339)
				fmt.Fprintf(w, "E%d,U%d,C%d,%s,%s,S%d,home,%s\n", u*perUser+i, u, capacityCourse(u, i), action, when, i/2, when)
			}
		}
	}
}

// Export 会逐行核验签名、分桶、场景、名次和空因。再按输入规则独立复核授权、已学过滤、组限额和覆盖。
func capacityCheck(t *testing.T, s *Service, buildID string, perUser int) {
	t.Helper()
	authorized := make(map[string]int, capacityTargets)
	for u := 0; u < capacityTargets; u++ {
		authorized["U"+strconv.Itoa(u)] = u
	}
	routes := map[string]int{}
	err := s.Export(t.Context(), buildID, "home", capacityK, func(id string, items, reasons []string) error {
		u, ok := authorized[id]
		if !ok || len(items) != capacityK || len(reasons) != len(items) {
			return fmt.Errorf("越权、重复主体或未满 K，主体 %s，课数 %d", id, len(items))
		}
		delete(authorized, id)
		learned := map[int]bool{}
		if u%100 != 0 {
			for i := 0; i < perUser; i++ {
				learned[capacityCourse(u, i)] = true
			}
		}
		groups := [11]int{}
		for i, item := range items {
			if len(item) < 2 || item[0] != 'C' {
				return fmt.Errorf("未知课程 %q", item)
			}
			c, err := strconv.Atoi(item[1:])
			if err != nil || c < 0 || c >= capacityCourses || c%50 == 0 || learned[c] || slices.Contains(items[:i], item) {
				return fmt.Errorf("主体 %s 收到非法、下架、已学或重复课程 %s", id, item)
			}
			groups[c%11]++
			if groups[c%11] > 5 || !slices.Contains([]string{"ITEM_CF", "INTEREST_MATCH", "POPULAR"}, reasons[i]) {
				return fmt.Errorf("主体 %s 的组限额或理由不符", id)
			}
			routes[reasons[i]]++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(authorized) != 0 || routes["ITEM_CF"] == 0 || routes["INTEREST_MATCH"] == 0 {
		t.Fatalf("missing=%d routes=%v", len(authorized), routes)
	}
	t.Logf("verified=%d routes=%v", capacityTargets, routes)
}
