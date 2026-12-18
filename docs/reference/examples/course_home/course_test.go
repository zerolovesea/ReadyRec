// Package coursehome 使用固定课程小样验算两次决策。
// 假设输入已经获准，属性保持不变，事件发生时即可见。
package coursehome

import (
	"encoding/csv"
	"encoding/json"
	"math"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

type set map[string]bool
type scores map[string]float64
type event struct {
	at                          time.Time
	user, session, item, action string
}
type scene struct {
	Limits  []int `json:"recall_limits"`
	Pool    int   `json:"pool_size"`
	Popular int   `json:"fallback_limit"`
	Group   int   `json:"max_per_group"`
}
type task struct {
	K      int    `json:"top_k"`
	Scene  string `json:"scene"`
	Source struct {
		AsOf time.Time `json:"as_of"`
	} `json:"source"`
	Samples struct{ Positive []string } `json:"samples"`
	Plan    struct {
		History struct {
			S int `json:"max_sessions"`
			L int `json:"max_items"`
		} `json:"history"`
		Split  map[string]time.Time
		Scenes map[string]scene
	} `json:"model_plan"`
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func rows(t *testing.T, table string) []map[string]string {
	values, err := csv.NewReader(strings.NewReader(string(read(t, table+".csv")))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var result []map[string]string
	for _, r := range values[1:] {
		v := map[string]string{}
		for i, col := range values[0] {
			v[col] = r[i]
		}
		result = append(result, v)
	}
	return result
}

func terms(s string) set {
	tags := set{}
	for _, v := range strings.Split(s, ",") {
		if v != "" {
			tags[v] = true
		}
	}
	return tags
}

func intersection(a, b set) float64 {
	var n float64
	for v := range a {
		if b[v] {
			n++
		}
	}
	return n
}

func top(s scores, limit int) []string { return ordered(s, nil, limit) }

func ordered(s scores, best map[string]int, limit int) []string {
	var ids []string
	for id, v := range s {
		if v > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := ids[i], ids[j]
		if s[a] == s[b] {
			if best[a] != best[b] {
				return best[a] < best[b]
			}
			return a < b
		}
		return s[a] > s[b]
	})
	return ids[:min(limit, len(ids))]
}

// fuse 按配置顺序累加 RRF 分数，并保留最佳单路名次用于打破平局。
func fuse(routes [][]string, limit int) []string {
	merged, best := scores{}, map[string]int{}
	for _, route := range routes {
		for i, id := range route {
			rank := i + 1
			merged[id] += 1 / float64(60+rank)
			if best[id] == 0 || rank < best[id] {
				best[id] = rank
			}
		}
	}
	return ordered(merged, best, limit)
}

func latestDistinct(items []string, n int) []string {
	seen := set{}
	var out []string
	for i := len(items) - 1; i >= 0 && len(out) < n; i-- {
		if !seen[items[i]] {
			out = append(out, items[i])
			seen[items[i]] = true
		}
	}
	return out
}

// visibleHistory 要求输入已按时间升序排列、已裁剪到授权窗口且会话互不交叠。
// 排除集覆盖整个窗口，只有召回种子受会话数与每会话长度限制。
func visibleHistory(events []event, user string, at time.Time, maxSessions, maxItems int) (set, []string) {
	excluded, used := set{}, set{}
	sessions := map[string]int{}
	var seeds []string
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.user != user || !e.at.Before(at) {
			continue
		}
		excluded[e.item] = true
		if _, ok := sessions[e.session]; !ok && len(sessions) >= maxSessions {
			continue
		}
		sessions[e.session]++
		if sessions[e.session] > maxItems || used[e.item] {
			continue
		}
		seeds = append(seeds, e.item)
		used[e.item] = true
	}
	return excluded, seeds
}

func TestSeenBeyondSeedWindow(t *testing.T) {
	events := []event{{user: "u", item: "a", session: "x"}, {user: "u", item: "b", session: "y"}, {user: "u", item: "c", session: "y"}}
	excluded, seeds := visibleHistory(events, "u", time.Unix(10, 0), 1, 1)
	if len(excluded) != 3 || !slices.Equal(seeds, []string{"c"}) {
		t.Fatal(excluded, seeds)
	}
}

func TestLimitsAndFusion(t *testing.T) {
	if !slices.Equal(ordered(scores{"a": 1, "z": 1, "y": 1}, map[string]int{"a": 62, "z": 1, "y": 1}, 3), []string{"y", "z", "a"}) {
		t.Fatal("RRF tie")
	}
	seq := []string{"old"}
	for i := 0; i < 50; i++ {
		seq = append(seq, string(rune('A'+i)))
	}
	seq = append(seq, "A")
	got := latestDistinct(seq, 50)
	if len(got) != 50 || got[0] != "A" || slices.Contains(got, "old") {
		t.Fatal(got)
	}
}

func TestCourseHome(t *testing.T) {
	var cfg task
	if err := json.Unmarshal(read(t, "task.json"), &cfg); err != nil {
		t.Fatal(err)
	}
	spec := cfg.Plan.Scenes[cfg.Scene]
	users, items := map[string]set{}, map[string]set{}
	groups := map[string]string{}
	for _, r := range rows(t, "dim_user") {
		users[r["user_id"]] = terms(r["interest_tags"])
	}
	for _, r := range rows(t, "dim_course") {
		if r["status"] == "1" {
			items[r["course_id"]] = terms(r["tags"])
			groups[r["course_id"]] = r["category"]
		}
	}
	var events []event
	for _, r := range rows(t, "dwd_user_behavior") {
		if r["scene"] != cfg.Scene || !slices.Contains(cfg.Samples.Positive, r["behavior"]) {
			continue
		}
		stamp, err := time.Parse(time.RFC3339, r["event_time"])
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event{stamp, r["user_id"], r["session_id"], r["course_id"], r["behavior"]})
	}
	sort.Slice(events, func(i, j int) bool { return events[i].at.Before(events[j].at) })
	seen := map[[3]string]bool{}
	var positives []event
	for _, e := range events {
		key := [3]string{e.user, e.session, e.item}
		if !seen[key] {
			seen[key] = true
			positives = append(positives, e)
		}
	}
	if len(positives) != 14 {
		t.Fatalf("positive rows: %d", len(positives))
	}
	// 固定训练索引，只刷新可见历史，以便区分名单变化与模型变化。
	learners := map[string]set{}
	for id := range items {
		learners[id] = set{}
	}
	train := map[string][]string{}
	popular := scores{}
	for _, e := range positives {
		if e.at.Before(cfg.Plan.Split["train_end"]) {
			train[e.user] = append(train[e.user], e.item)
		}
	}
	for user, seq := range train {
		for _, id := range latestDistinct(seq, len(seq)) {
			popular[id]++
		}
		for _, id := range latestDistinct(seq, 50) {
			learners[id][user] = true
		}
	}
	recommend := func(user string, at time.Time) ([]string, []string, []string) {
		excluded, history := visibleHistory(positives, user, at, cfg.Plan.History.S, cfg.Plan.History.L)
		cf, content, pop := scores{}, scores{}, scores{}
		for id, tags := range items {
			if excluded[id] {
				continue
			}
			for j, seed := range history {
				n := len(learners[seed]) * len(learners[id])
				if n > 0 {
					cf[id] += intersection(learners[seed], learners[id]) / math.Sqrt(float64(n)) / float64(j+1)
				}
			}
			common := intersection(users[user], tags)
			if common > 0 {
				content[id] = common / (float64(len(users[user])+len(tags)) - common)
			}
			pop[id] = popular[id]
		}
		a, b := top(cf, spec.Limits[0]), top(content, spec.Limits[1])
		merged := fuse([][]string{a, b}, spec.Pool)
		used, counts := set{}, map[string]int{}
		var result []string
		for _, id := range append(merged, top(pop, spec.Popular)...) {
			if used[id] || counts[groups[id]] >= spec.Group {
				continue
			}
			result = append(result, id)
			used[id] = true
			counts[groups[id]]++
			if len(result) == cfg.K {
				break
			}
		}
		return a, b, result
	}
	cut := cfg.Plan.Split["valid_end"]
	a, b, ranked := recommend("U001", cut)
	if !slices.Equal(a, strings.Fields("C003 C005 C004 C006")) ||
		!slices.Equal(b, strings.Fields("C003 C004 C006")) ||
		!slices.Equal(ranked, strings.Fields("C003 C004 C006 C005")) {
		t.Fatal(a, b, ranked)
	}
	t.Log("test start", a, b, ranked)
	// 排名冻结后才读取测试答案，防止未来行为进入候选计算。
	testEnd := cfg.Plan.Split["test_end"]
	if !cut.Before(testEnd) || testEnd.After(cfg.Source.AsOf) {
		t.Fatal("invalid test window")
	}
	known := set{}
	target := ""
	for _, e := range positives {
		if e.user != "U001" || !e.at.Before(testEnd) {
			continue
		}
		if e.at.Before(cut) {
			known[e.item] = true
		} else if !known[e.item] {
			target = e.item
			break
		}
	}
	rank := slices.Index(ranked, target) + 1
	if target != "C004" || rank != 2 {
		t.Fatalf("test target %q at rank %d", target, rank)
	}
	rr, ndcg := 1/float64(rank), 1/math.Log2(float64(rank+1))
	if rr != 0.5 || math.Abs(ndcg-0.631) > 0.0005 {
		t.Fatal(rr, ndcg)
	}
	t.Logf("U001 target %s, rank %d, RR %.3f, NDCG %.3f", target, rank, rr, ndcg)
	// Go 与 Spark 共用逐行期望值，避免总行数正确却把名单发给另一人。
	expected := map[[2]string][2]string{}
	for _, row := range rows(t, "expected") {
		key := [2]string{row["sample_id"], row["rank_no"]}
		if _, ok := expected[key]; ok {
			t.Fatalf("duplicate expected key %v", key)
		}
		expected[key] = [2]string{row["item_id"], row["reason"]}
	}
	n := 0
	for user := range users {
		a, b, out := recommend(user, cfg.Source.AsOf)
		if slices.Contains(out, "C007") {
			t.Fatal("inactive item")
		}
		if user == "U001" && !slices.Equal(out, strings.Fields("C003 C006 C005")) {
			t.Fatal(out)
		}
		if user == "U004" && (len(a) > 0 || len(b) == 0) {
			t.Fatal("expected interest route")
		}
		if user == "U007" && (len(a)+len(b) != 0 || len(out) == 0) {
			t.Fatal("expected popular route")
		}
		for i, id := range out {
			cfRank, interestRank := slices.Index(a, id), slices.Index(b, id)
			reason := "POPULAR"
			if cfRank >= 0 && (interestRank < 0 || cfRank <= interestRank) {
				reason = "ITEM_CF"
			} else if interestRank >= 0 {
				reason = "INTEREST_MATCH"
			}
			key := [2]string{user, strconv.Itoa(i + 1)}
			if want := expected[key]; want != [2]string{id, reason} {
				t.Fatalf("%v got %s %s, want %v", key, id, reason, want)
			}
			delete(expected, key)
		}
		n += len(out)
	}
	if len(expected) != 0 {
		t.Fatalf("missing results %v", expected)
	}
	if n != 28 {
		t.Fatal("delivery rows", n)
	}
	t.Log("serving snapshot", len(users), "users,", n, "rows")
}
