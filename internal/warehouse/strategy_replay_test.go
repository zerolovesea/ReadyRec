package warehouse

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// TestStrategyReplay 按 HTTP 请求的原始参数独立重算，再与封存的策略及十三类 JVM 输出逐行对账。
func TestStrategyReplay(t *testing.T) {
	value := os.Getenv("RR_MOVIE_STRATEGY")
	if value == "" {
		t.Skip("使用 scripts/check_spark_strategies.py 运行")
	}
	var s Strategy
	if err := json.Unmarshal([]byte(value), &s); err != nil || !s.Valid() || s.CFLimit == 0 {
		t.Fatal("invalid strategy", err)
	}
	root := movieWork(t)
	r := readReplay(t, root)
	r.fit.K = s.TopK
	r.fit.Plan.History.Sessions = s.MaxSessions
	r.fit.Plan.History.Items = s.MaxItems
	scene := r.fit.Plan.Scenes["home"]
	scene.Pool, scene.MaxGroup, scene.FallbackLimit = s.PoolSize, s.MaxPerGroup, s.FallbackLimit
	scene.Limits = []int{s.CFLimit}
	if s.Algorithm == "item_cf" {
		scene.Recall = scene.Recall[:1]
	} else {
		scene.Limits = append(scene.Limits, s.ContentLimit)
	}
	r.fit.Plan.Scenes["home"] = scene
	if err := r.fit.Validate(r.p); err != nil {
		t.Fatal(err)
	}
	expected := r.score(t, r.p.Source.At)
	c := &Coordinator{Config: Config{Root: root}}
	var planHash string
	for _, phase := range []string{"prepare", "fit", "predict"} {
		stage := movieOutput(t, root, phase, r)
		var plan planning
		if err := c.document(context.Background(), stage.job, "plan", &plan); err != nil {
			t.Fatal(err)
		}
		if phase == "prepare" {
			if plan.Strategy != nil {
				t.Fatal("prepare strategy")
			}
			verifyMovieData(t, stage)
			continue
		}
		if plan.Strategy == nil || *plan.Strategy != s {
			t.Fatal("different strategy", phase)
		}
		if phase == "fit" {
			planHash = stage.job.hashes["plan"]
			verifyMovieModel(t, stage, expected)
		} else {
			if planHash != stage.job.hashes["plan"] {
				t.Fatal("plan changed")
			}
			verifyMovieRanks(t, stage, expected)
		}
	}
	var summary strings.Builder
	for _, id := range slices.Sorted(maps.Keys(expected.results)) {
		row := expected.results[id]
		for i, item := range row.Items {
			fmt.Fprintf(&summary, "%s,%d,%s,%s\n", id, i+1, item, row.Reasons[i])
		}
	}
	t.Logf("%s top_k=%d sha256=%s", s.Algorithm, s.TopK, digest([]byte(summary.String())))
}
