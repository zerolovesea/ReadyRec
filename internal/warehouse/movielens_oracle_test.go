package warehouse

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"readyrec/internal/dataset/history"
	"readyrec/internal/engine/course"
)

// 固定投影摘要防止用另一组数据及其自制 manifest 替代公开回放样本。
var movieInputs = map[string]string{
	"catalog":         "5165021b1e615019d2ca2b7536fb59ad68afb03a24fc59093a44aa6c0e4fc956",
	"catalog_history": "674a51a9b53c7fe7957ca818e96fe3cdfe09704c755c2cc3601cd63c90401991",
	"interactions":    "6056a1e19cf9d4f21611ca45c366848316b3ab43fee8afa4cb86545d123f44c2",
	"subject_history": "9e9e0ed05aa403ffb2d30ac4b520051d5b8283f91f920971c326737e7e37ec3c",
	"subjects":        "11fe51becccaee71d519c8e50b9bd0c09af6a65a5119ec8e96f6a4fa622e5127",
}

type replay struct {
	p        history.Prepare
	fit      course.Fit
	catalog  map[string]history.Version
	subjects map[string]string
	events   map[string][]history.Event
}

func movieWork(t *testing.T) string {
	t.Helper()
	root := os.Getenv("RR_MOVIELENS_WORK")
	if root == "" {
		t.Skip("需要 scripts/prepare_movielens.py 生成的回放工作目录")
	}
	return root
}

func readReplay(t *testing.T, root string) *replay {
	t.Helper()
	raw, err := os.ReadFile("../../docs/reference/examples/course_home/warehouse-task.json")
	if err != nil {
		t.Fatal(err)
	}
	r := &replay{catalog: map[string]history.Version{}, subjects: map[string]string{}, events: map[string][]history.Event{}}
	var template struct {
		Plan json.RawMessage `json:"model_plan"`
	}
	if json.Unmarshal(raw, &r.p) != nil || json.Unmarshal(raw, &template) != nil || json.Unmarshal(template.Plan, &r.fit.Plan) != nil {
		t.Fatal("课程回放模板无效")
	}
	cutoff := time.Date(1998, 4, 23, 0, 0, 0, 0, time.UTC)
	r.p.Source.At = cutoff
	r.p.Source.Until = cutoff.Add(24 * time.Hour)
	r.fit.Kind, r.fit.Cutoff, r.fit.K = "production", cutoff, 20
	if os.Getenv("RR_SPARK_VARIANT") == "custom" {
		home := r.fit.Plan.Scenes["home"]
		home.Recall, home.Limits, home.MaxGroup = home.Recall[1:], home.Limits[1:], 4
		r.fit.Plan.Scenes["home"] = home
		r.fit.K = 10
	}
	w := &r.fit.Plan.Split
	w.Train, w.Valid, w.Test, w.Complete = cutoff.AddDate(0, 0, -42), cutoff.AddDate(0, 0, -21), cutoff, cutoff
	if err = r.p.Validate(); err != nil {
		t.Fatal(err)
	}
	if err = r.fit.Validate(r.p); err != nil {
		t.Fatal(err)
	}
	var files map[string]inputFile
	raw, err = metadata(t.Context(), root, "input.json", 1<<20)
	if err != nil || json.Unmarshal(raw, &files) != nil || len(files) != 5 {
		t.Fatal("缺失或无效的输入清单")
	}
	for role, want := range movieInputs {
		f := files[role]
		if f.Ref != role+".csv" || f.Digest != want || !f.Through.Equal(cutoff) || !f.Received.Equal(cutoff) || f.From.Format(time.RFC3339) != "1997-01-01T00:00:00Z" {
			t.Fatal("输入清单不符", role)
		}
		data, err := metadata(t.Context(), root, f.Ref, 32<<20)
		if err != nil || digest(data) != want {
			t.Fatal("公开样本投影不符", role)
		}
		rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if err != nil || int64(len(rows)-1) != f.Rows {
			t.Fatal("输入行数不符", role)
		}
		for _, v := range rows[1:] {
			switch role {
			case "catalog":
				r.catalog[v[0]] = history.Version{Key: v[0], Tags: v[1], Group: v[2], Active: v[3] == "1"}
			case "subjects":
				r.subjects[v[0]] = v[1]
			case "interactions":
				at, err := time.Parse(time.RFC3339, v[4])
				if err != nil || v[4] != v[7] {
					t.Fatal("到达时间不符")
				}
				e := history.Event{ID: v[0], Subject: v[1], Item: v[2], Action: v[3], At: at.UnixMicro(), Known: at.UnixMicro(), Session: v[5], Scene: v[6]}
				r.events[e.Subject] = append(r.events[e.Subject], e)
			}
		}
	}
	if len(r.catalog) != 1682 || len(r.subjects) != 943 || len(r.events) != 943 || files["interactions"].Rows != 100000 {
		t.Fatal("维度或行为覆盖错误")
	}
	for _, ev := range r.events {
		history.Order(ev)
	}
	return r
}

type expectedReplay struct {
	prior   map[string][]history.Event
	weights []course.Weight
	results map[string]course.Result
	routes  map[string]map[string][]string
}

func (r *replay) score(t *testing.T, at time.Time) *expectedReplay {
	t.Helper()
	trainer := course.NewTrainer(r.fit.Plan.Scenes["home"])
	out := &expectedReplay{prior: map[string][]history.Event{}, results: map[string]course.Result{}, routes: map[string]map[string][]string{}}
	for id := range r.subjects {
		ev := r.p.Positive(r.events[id], at.UnixMicro(), at.UnixMicro(), 30)
		out.prior[id] = ev
		if err := trainer.Add(ev, r.p.Samples.History, r.catalog); err != nil {
			t.Fatal(err)
		}
	}
	out.weights, _ = trainer.Finish("home")
	idx := course.NewIndex(r.catalog, nil, out.weights, r.p.Separators())
	for id, tags := range r.subjects {
		out.results[id] = idx.Resolve(r.p, r.fit, "home", tags, out.prior[id], r.fit.K)
		all := out.results[id]
		out.routes[id] = map[string][]string{"cf": all.Routes["item_cf"], "interest": all.Routes["content"], "popular": all.Backup}
	}
	return out
}

// TestMovieLensQuality 另行冻结 4 月 2 日以前的 90 天正向行为，仅评估之后 21 天的首个未学目标。
// 正式回放截止后已无未来标签，不能用同一份行为同时拟合、宣称离线命中率。
func TestMovieLensQuality(t *testing.T) {
	r := readReplay(t, movieWork(t))
	at := r.p.Source.At.AddDate(0, 0, -21)
	frozen := r.score(t, at)
	var eval course.Evaluation
	for _, user := range slices.Sorted(maps.Keys(r.subjects)) {
		answers := r.p.PositiveBetween(r.events[user], at.UnixMicro(), r.p.Source.At.UnixMicro(), r.p.Source.At.UnixMicro(), 30)
		eval.Observe(r.p, "home", r.fit.K, at.UnixMicro(), frozen.prior[user], answers, r.catalog, nil, frozen.results[user])
	}
	report := eval.Finish(r.fit.K)
	hits, fallback := 21.0, 36.0
	if r.fit.K == 10 {
		hits, fallback = 7, 22
	}
	key := fmt.Sprintf("recall_at_%d", r.fit.K)
	if report.Eligible != 124 || report.WithoutTarget != 819 || report.Metrics["coverage"] != 1 || report.Metrics[key] != hits/124 || report.Metrics["fallback_"+key] != fallback/124 {
		t.Fatal(report)
	}
	t.Logf("held-out targets=%d no_target=%d metrics=%v", report.Eligible, report.WithoutTarget, report.Metrics)
}

func (r *replay) summary(t *testing.T, scored *expectedReplay) string {
	t.Helper()
	var lines strings.Builder
	var n, cold, events, short, empty int
	distinct := map[string]bool{}
	reasons := map[string]int{}
	for _, id := range slices.Sorted(maps.Keys(r.subjects)) {
		results := scored.results[id]
		if results.Cold {
			cold++
		}
		if len(results.Items) == 0 {
			empty++
		} else if len(results.Items) < r.fit.K {
			short++
		}
		events += len(scored.prior[id])
		for rank, item := range results.Items {
			reasons[results.Reasons[rank]]++
			distinct[item] = true
			n++
			fmt.Fprintf(&lines, "%s,%d,%s,%s\n", id, rank+1, item, results.Reasons[rank])
		}
	}
	hash := digest([]byte(lines.String()))
	t.Logf("targets=%d positive=%d cold=%d empty=%d short=%d rows=%d distinct=%d reasons=%v sha256=%s", len(r.subjects), events, cold, empty, short, n, len(distinct), reasons, hash)
	want := "83609eef952998927faffdee084c5c839f63c96a74550138e7dfa3edb86a0db3"
	if r.fit.K == 10 {
		want = "7b92398a246fd11f218536e0a01179feef7ce68163d7273c84abec7c75d80db7"
	}
	if events != 20074 || cold != 490 || hash != want {
		t.Fatal("回放窗口错误")
	}
	return hash
}

// TestMovieLensBaseline 独立生成可与 Spark 核对的稳定有序摘要。
func TestMovieLensBaseline(t *testing.T) {
	r := readReplay(t, movieWork(t))
	r.summary(t, r.score(t, r.p.Source.At))
}
