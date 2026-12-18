package warehouse

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/parquet-go/parquet-go"
)

type movieStage struct {
	root   string
	job    Job
	result Result
	r      *replay
}

func movieOutput(t *testing.T, root, phase string, r *replay) movieStage {
	t.Helper()
	name, output := "job_"+phase+".json", "out_"+phase
	// HTTP 任务各自分配唯一尝试号。只接受本次隔离回放的唯一封套，拒绝挑选结果。
	if os.Getenv("RR_MOVIELENS_DASHBOARD") == "1" {
		files, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		re := regexp.MustCompile("^rr_([a-f0-9]{32})_" + phase + "$")
		name = ""
		for _, f := range files {
			if m := re.FindStringSubmatch(f.Name()); m != nil {
				if name != "" {
					t.Fatal("出现重复提交", phase)
				}
				name, output = f.Name(), "out_"+f.Name()
			}
		}
	}
	raw, err := metadata(t.Context(), root, name, 2<<20)
	if err != nil {
		t.Fatal(phase, err)
	}
	job, err := ParseJob(raw)
	if err != nil || job.Phase != phase || job.Output != output || job.Mode != "production" || !job.AsOf.Equal(r.p.Source.At) || len(job.Buckets) != job.BucketCount || (name != "job_"+phase+".json" && job.AttemptID != name) {
		t.Fatal("错误作业封套", phase, err)
	}
	cfg := Config{Root: root}
	result, err := cfg.VerifyResult(t.Context(), job)
	if err != nil {
		t.Fatal(phase, err)
	}
	t.Log(phase, result.Counts)
	return movieStage{filepath.Join(root, job.Output), job, result, r}
}

// 每个预期元组只能消耗一次。分桶、重复、缺行以及多余行分别检查。
func matchMovieRows[T comparable](t *testing.T, s movieStage, role string, want map[T]string) {
	t.Helper()
	n := len(want)
	if int64(n) != s.result.Counts[role] {
		t.Fatalf("%s 行数 %d，期望 %d", role, s.result.Counts[role], n)
	}
	p := s.r.p
	p.Execution.Buckets = s.job.BucketCount
	for _, part := range s.result.Parts {
		if part.Role != role {
			continue
		}
		raw, err := metadata(t.Context(), s.root, part.Path, 8<<20)
		var files []child
		if err != nil || digest(raw) != part.Digest || json.Unmarshal(raw, &files) != nil {
			t.Fatal(role, "清单读取失败")
		}
		for _, file := range files {
			f, err := secureOpen(s.root, filepath.Join(filepath.Dir(part.Path), file.Name))
			if err != nil {
				t.Fatal(err)
			}
			rows, err := parquet.Read[T](f, file.Bytes)
			f.Close()
			if err != nil {
				t.Fatal(role, err)
			}
			for _, v := range rows {
				key, ok := want[v]
				if !ok || p.Bucket(key) != part.Bucket {
					t.Fatalf("%s 桶 %d 与 Go 核验不一致，剩余 %d", role, part.Bucket, len(want))
				}
				delete(want, v)
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("%s 缺 %d 行", role, len(want))
	}
}

func verifyMovieData(t *testing.T, s movieStage) {
	type target struct {
		ID    string `parquet:"user_id"`
		Scene string `parquet:"scene"`
	}
	type user struct {
		ID    string `parquet:"user_id"`
		Tags  string `parquet:"interest_tags"`
		Study int64  `parquet:"user_study_7d"`
	}
	type item struct {
		ID       string `parquet:"course_id"`
		Tags     string `parquet:"tags"`
		Group    string `parquet:"category"`
		Status   string `parquet:"status"`
		Learners int64  `parquet:"learner_count_30d"`
	}
	type fact struct {
		User    string `parquet:"user_id"`
		ID      string `parquet:"event_id"`
		Session string `parquet:"session_id"`
		Item    string `parquet:"course_id"`
		Scene   string `parquet:"scene"`
		Action  string `parquet:"action"`
		At      int64  `parquet:"event_us"`
		Known   int64  `parquet:"available_us"`
	}
	type pair struct {
		User string `parquet:"user_id"`
		Item string `parquet:"course_id"`
	}
	targets, users, items := map[target]string{}, map[user]string{}, map[item]string{}
	facts, exclude := map[fact]string{}, map[pair]string{}
	counts := map[string]int64{}
	at := s.r.p.Source.At
	for id, tags := range s.r.subjects {
		targets[target{id, "home"}] = id
		var studied int64
		for _, e := range s.r.events[id] {
			if e.At < at.AddDate(0, 0, -90).UnixMicro() || e.At >= at.UnixMicro() {
				continue
			}
			facts[fact{id, e.ID, e.Session, e.Item, e.Scene, e.Action, e.At, e.Known}] = id
			if e.Action != "study" {
				continue
			}
			exclude[pair{id, e.Item}] = id
			if e.At >= at.AddDate(0, 0, -7).UnixMicro() {
				studied++
			}
			// 固定归档的主体与物品组合唯一。
			if e.At >= at.AddDate(0, 0, -30).UnixMicro() {
				counts[e.Item]++
			}
		}
		users[user{id, tags, studied}] = id
	}
	for id, row := range s.r.catalog {
		items[item{id, row.Tags, row.Group, "1", counts[id]}] = id
	}
	matchMovieRows(t, s, "targets", targets)
	matchMovieRows(t, s, "features.user", users)
	matchMovieRows(t, s, "features.item", items)
	matchMovieRows(t, s, "facts", facts)
	matchMovieRows(t, s, "exclusions", exclude)
}

func verifyMovieModel(t *testing.T, s movieStage, expected *expectedReplay) {
	type content struct {
		ID   string `parquet:"course_id"`
		Tags string `parquet:"tags"`
	}
	type popular struct {
		ID string `parquet:"item_id"`
		N  int64  `parquet:"n"`
	}
	type edge struct {
		Seed string  `parquet:"seed"`
		ID   string  `parquet:"item_id"`
		Sim  float64 `parquet:"sim"`
	}
	type metric struct {
		Scene     string `parquet:"scene"`
		Pairs     int64  `parquet:"pairs"`
		Trained   int64  `parquet:"trained_items"`
		Positives int64  `parquet:"training_positives"`
	}
	type transform struct {
		Scene   string `parquet:"scene"`
		Cutoff  string `parquet:"cutoff"`
		Input   string `parquet:"input_digest"`
		Feature string `parquet:"feature_digest"`
		Grant   string `parquet:"grant_digest"`
	}
	contents, hot, neighbors := map[content]string{}, map[popular]string{}, map[edge]string{}
	for id, row := range s.r.catalog {
		contents[content{id, row.Tags}] = id
	}
	for _, w := range expected.weights {
		if w.Seed == "" {
			hot[popular{w.Item, int64(w.Score)}] = w.Item
		} else {
			neighbors[edge{w.Seed, w.Item, w.Score}] = w.Seed
		}
	}
	h := s.job.hashes
	matchMovieRows(t, s, "content", contents)
	matchMovieRows(t, s, "metrics", map[metric]string{{"home", 20074, int64(len(hot)), 20074}: "home"})
	matchMovieRows(t, s, "transformer", map[transform]string{{"home", "1998-04-23T00:00:00Z", h["input"], h["feature"], h["grant"]}: "home"})
	matchMovieRows(t, s, "popular", hot)
	matchMovieRows(t, s, "neighbors", neighbors)
}

func verifyMovieRanks(t *testing.T, s movieStage, expected *expectedReplay) {
	type row struct {
		User   string `parquet:"sample_id"`
		Item   string `parquet:"item_id"`
		Reason string `parquet:"reason"`
		Rank   int32  `parquet:"rank_no"`
		Scene  string `parquet:"scene"`
	}
	type candidate struct {
		User  string `parquet:"sample_id"`
		Item  string `parquet:"item_id"`
		Route string `parquet:"route"`
		Pos   int32  `parquet:"pos"`
	}
	type coverage struct {
		User   string `parquet:"sample_id"`
		N      int64  `parquet:"n"`
		Cold   bool   `parquet:"cold"`
		Reason string `parquet:"empty_reason"`
		Scene  string `parquet:"scene"`
	}
	rows, candidates, keys := map[row]string{}, map[candidate]string{}, map[coverage]string{}
	for id, result := range expected.results {
		keys[coverage{id, int64(len(result.Items)), result.Cold, "", "home"}] = id
		skip, groups := map[string]bool{}, map[string]int{}
		for _, e := range expected.prior[id] {
			skip[e.Item] = true
		}
		for route, values := range expected.routes[id] {
			for i, item := range values {
				if skip[item] || !s.r.catalog[item].Active {
					t.Fatal("无效候选")
				}
				candidates[candidate{id, item, route, int32(i + 1)}] = id
			}
		}
		for i, item := range result.Items {
			v := s.r.catalog[item]
			groups[v.Group]++
			if !v.Active || skip[item] || groups[v.Group] > s.r.fit.Plan.Scenes["home"].MaxGroup || i >= s.r.fit.K {
				t.Fatal("无效结果")
			}
			skip[item] = true
			rows[row{id, item, result.Reasons[i], int32(i + 1), "home"}] = id
		}
	}
	matchMovieRows(t, s, "coverage", keys)
	matchMovieRows(t, s, "candidates", candidates)
	matchMovieRows(t, s, "results", rows)
}

// TestMovieLensReplay 从固定 CSV 重算所有阶段，与独立 JVM 的十三种 Parquet 角色逐行比对。
func TestMovieLensReplay(t *testing.T) {
	root := movieWork(t)
	r := readReplay(t, root)
	expected := r.score(t, r.p.Source.At)
	var first Job
	for _, phase := range []string{"prepare", "fit", "predict"} {
		s := movieOutput(t, root, phase, r)
		if phase == "prepare" {
			first = s.job
		}
		for _, key := range []string{"scope", "grant", "feature", "code"} {
			if first.BucketCount != s.job.BucketCount || first.hashes[key] != s.job.hashes[key] {
				t.Fatalf("%s 的 %s 摘要或桶数改变", phase, key)
			}
		}
		switch phase {
		case "prepare":
			verifyMovieData(t, s)
		case "fit":
			verifyMovieModel(t, s, expected)
		case "predict":
			verifyMovieRanks(t, s, expected)
			var short int64
			for _, row := range expected.results {
				if len(row.Items) > 0 && len(row.Items) < r.fit.K {
					short++
				}
			}
			for k, n := range map[string]int64{"processed": 943, "empty": 0, "nonempty": 943, "cold": 490, "short": short} {
				if got, ok := s.result.Counts[k]; !ok || got != n {
					t.Fatal("汇总指标与逐行核验不一致", k)
				}
			}
		}
	}
	r.summary(t, expected)
}
