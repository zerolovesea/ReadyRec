package warehouse

import (
	"cmp"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"os"
	"slices"
	"testing"
	"time"
)

// 输入由 scripts/prepare_capacity.py 从固定公开归档流式派生。每档五表摘要一起冻结。
var capacityInputs = map[string]int64{
	"25676f0d018f545f8944fb5974e6db1cfc356b776120b8bb30467fc794e16938": 100000,
	"d2384b44ee27614a1c4b1a62d2eaf5c4c375e835804d2fe5a0035bda25d07771": 1000000,
	"a605b9af866b1cfa861a74f0905f071b8ea8e37e5edbaaa125a6912fb8a95097": 1800000,
}

type capacityTarget struct {
	seen                   []string
	candidates, results    []string
	bucket, routed, ranked int
	covered                bool
}

type capacityReplay struct {
	targets                                         map[string]*capacityTarget
	events, results, cold, short, empty, candidates int64
}

func capacityBaseline(t *testing.T, root string) capacityReplay {
	t.Helper()
	raw, err := metadata(t.Context(), root, "input.json", 1<<20)
	var files map[string]inputFile
	a := capacityReplay{targets: map[string]*capacityTarget{}, events: capacityInputs[digest(raw)]}
	if err != nil || a.events == 0 || json.Unmarshal(raw, &files) != nil {
		t.Fatal("容量清单不符")
	}
	groups, freq := map[string]string{}, map[string]int{}
	for _, role := range []string{"catalog", "subjects", "catalog_history", "subject_history", "interactions"} {
		spec := files[role]
		f, err := secureOpen(root, spec.Ref)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		reader := csv.NewReader(io.TeeReader(f, h))
		reader.ReuseRecord = true
		if _, err := reader.Read(); err != nil {
			t.Fatal(err)
		}
		var count int64
		for {
			v, err := reader.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			count++
			switch role {
			case "catalog":
				if v[3] == "1" {
					groups[v[0]] = v[2]
				}
			case "subjects":
				a.targets[v[0]] = &capacityTarget{}
			case "interactions":
				s := a.targets[v[1]]
				if s == nil {
					t.Fatal("未知主体")
				}
				if v[3] == "study" && !slices.Contains(s.seen, v[2]) {
					s.seen = append(s.seen, v[2])
					if groups[v[2]] != "" {
						freq[v[2]]++
					}
				}
			}
		}
		f.Close()
		if count != spec.Rows || hex.EncodeToString(h.Sum(nil)) != spec.Digest {
			t.Fatal("源端校验失败", role)
		}
	}
	if len(groups) != 2940 || len(a.targets) != 50000 {
		t.Fatal("维表规模错误")
	}
	// 直接按源端去重人数重排热门项，不读取任何 Spark 权重或候选。
	order := slices.Collect(maps.Keys(freq))
	slices.SortFunc(order, func(x, y string) int {
		if d := cmp.Compare(freq[y], freq[x]); d != 0 {
			return d
		}
		return cmp.Compare(x, y)
	})
	for _, s := range a.targets {
		if len(s.seen) == 0 {
			a.cold++
		}
		used := map[string]int{}
		for _, id := range order {
			if slices.Contains(s.seen, id) {
				continue
			}
			s.candidates = append(s.candidates, id)
			if g := groups[id]; used[g] < 5 && len(s.results) < 20 {
				used[g]++
				s.results = append(s.results, id)
			}
			if len(s.candidates) == 30 {
				break
			}
		}
		a.candidates += int64(len(s.candidates))
		a.results += int64(len(s.results))
		if len(s.results) == 0 {
			a.empty++
		} else if len(s.results) < 20 {
			a.short++
		}
	}
	t.Logf("events=%d subjects=%d cold=%d empty=%d short=%d candidates=%d results=%d", a.events, len(a.targets), a.cold, a.empty, a.short, a.candidates, a.results)
	return a
}

func TestCapacityBaseline(t *testing.T) {
	if root := os.Getenv("RR_CAPACITY_WORK"); root != "" {
		capacityBaseline(t, root)
	} else {
		t.Skip("需要派生公开样本")
	}
}

func TestMovieLensCapacity(t *testing.T) {
	if os.Getenv("RR_SPARK_VARIANT") != "capacity" {
		t.Skip("需要容量回放产物")
	}
	root := movieWork(t)
	a := capacityBaseline(t, root)
	var r replay
	r.p.Source.At = time.Date(1998, 4, 23, 0, 0, 0, 0, time.UTC)
	r.p.Source.Domain, r.p.Source.Entity, r.p.Execution.Buckets = "course", "subject", 4
	for key, s := range a.targets {
		s.bucket = r.p.Bucket(key)
	}
	data := movieOutput(t, root, "prepare", &r)
	fit := movieOutput(t, root, "fit", &r)
	pred := movieOutput(t, root, "predict", &r)
	if data.result.Counts["targets"] != 50000 || data.result.Counts["facts"] != a.events || data.result.Counts["duplicates"] != 0 ||
		data.result.Counts["features.item"] != 3000 || fit.result.Counts["neighbors"] != 0 || fit.job.hashes["plan"] != pred.job.hashes["plan"] {
		t.Fatal("容量回放训练或输入不符")
	}
	for key, want := range map[string]int64{"processed": 50000, "empty": a.empty, "short": a.short, "nonempty": 50000 - a.empty, "cold": a.cold, "results": a.results, "candidates": a.candidates} {
		if got, ok := pred.result.Counts[key]; !ok || got != want {
			t.Fatal("容量汇总不符", key, got, want)
		}
	}
	type candidate struct {
		ID    string `parquet:"sample_id"`
		Item  string `parquet:"item_id"`
		Route string `parquet:"route"`
		Pos   int32  `parquet:"pos"`
	}
	type coverage struct {
		ID     string `parquet:"sample_id"`
		Count  int64  `parquet:"n"`
		Scene  string `parquet:"scene"`
		Cold   bool   `parquet:"cold"`
		Reason string `parquet:"empty_reason"`
	}
	for _, part := range pred.result.Parts {
		var err error
		switch part.Role {
		case "candidates":
			err = scan(t.Context(), pred.root, part, func(v candidate) error {
				s := a.targets[v.ID]
				if s == nil || part.Bucket != s.bucket || v.Route != "popular" || s.routed >= len(s.candidates) ||
					int(v.Pos) != s.routed+1 || s.candidates[s.routed] != v.Item {
					return invalidEvidence
				}
				s.routed++
				return nil
			})
		case "coverage":
			err = scan(t.Context(), pred.root, part, func(v coverage) error {
				s := a.targets[v.ID]
				if s == nil || part.Bucket != s.bucket || s.covered || v.Scene != "home" || v.Cold != (len(s.seen) == 0) ||
					int(v.Count) != len(s.results) || (v.Reason != "") != (v.Count == 0) {
					return invalidEvidence
				}
				s.covered = true
				return nil
			})
		case "results":
			err = scan(t.Context(), pred.root, part, func(v itemRow) error {
				s := a.targets[v.ID]
				if s == nil || part.Bucket != s.bucket || v.Scene != "home" || v.Reason != "POPULAR" || s.ranked >= len(s.results) ||
					int(v.Rank) != s.ranked+1 || s.results[s.ranked] != v.Item {
					return invalidEvidence
				}
				s.ranked++
				return nil
			})
		default:
			t.Fatal("多余角色")
		}
		if err != nil {
			t.Fatal("容量逐行核对失败", part.Role, part.Bucket, err)
		}
	}
	for _, s := range a.targets {
		if !s.covered || s.ranked != len(s.results) || s.routed != len(s.candidates) {
			t.Fatal("主体覆盖不全")
		}
	}
}
