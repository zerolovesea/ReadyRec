package spark

import (
	"encoding/json"
	"maps"
	"testing"

	"readyrec/internal/warehouse"
)

func TestLimitedModelPlan(t *testing.T) {
	task, err := warehouse.ReadObject("../../../docs/reference/examples/course_home/warehouse-task.json")
	if err != nil {
		t.Fatal(err)
	}
	p := Profile{Plan: json.RawMessage(encode(task["model_plan"]))}
	base := decode(p.Plan)
	base["dataset_id"] = "ready"
	if got, err := p.fitStrategy(base, "ready", nil); err != nil || got != warehouse.DefaultStrategy() {
		t.Fatal(got, err)
	}
	for _, algorithm := range []string{"hybrid", "item_cf", "content", "popular"} {
		t.Run(algorithm, func(t *testing.T) {
			plan := decode(p.Plan)
			plan["dataset_id"] = "ready"
			history := plan["history"].(fields)
			history["max_sessions"], history["max_items"] = 2, 6
			scene := plan["scenes"].(fields)["home"].(fields)
			baseRecall := scene["recall"].([]any)
			scene["pool_size"], scene["max_per_group"], scene["fallback_limit"] = 7, 2, 25
			want := warehouse.Strategy{Algorithm: algorithm, TopK: 7, MaxSessions: 2, MaxItems: 6, MaxPerGroup: 2, PoolSize: 7, FallbackLimit: 25}
			switch algorithm {
			case "hybrid":
				want.CFLimit, want.ContentLimit = 17, 13
				scene["recall_limits"] = []int{17, 13}
			case "item_cf":
				want.CFLimit = 17
				scene["recall"], scene["recall_limits"] = baseRecall[:1], []int{17}
			case "content":
				want.ContentLimit = 13
				scene["recall"], scene["recall_limits"] = baseRecall[1:], []int{13}
			case "popular":
				scene["recall"], scene["recall_limits"] = []string{"popular"}, []int{25}
			}
			got, err := p.fitStrategy(plan, "ready", 7)
			if err != nil || got != want {
				t.Fatal(got, err)
			}
			record := job{Kind: "model", Strategy: &got}
			var replay job
			if err := json.Unmarshal([]byte(encode(record)), &replay); err != nil || replay.response()["strategy"] != want {
				t.Fatal(replay, err)
			}
			for key, bad := range (fields{"pool_size": 6, "ranker": "lr", "max_per_group": 0, "fallback_limit": 31, "exclude_seen": false, "recall_limits": []int{101}, "unknown": 1}) {
				sceneCopy := maps.Clone(scene)
				sceneCopy[key] = bad
				plan["scenes"] = fields{"home": sceneCopy}
				if _, err := p.fitStrategy(plan, "ready", 7); err == nil {
					t.Fatal("unexpected field accepted", key)
				}
			}
			plan["scenes"] = fields{"home": scene}
			for key, bad := range (fields{"max_sessions": 6, "max_items": 1.1, "gap_minutes": 60}) {
				historyCopy := maps.Clone(history)
				historyCopy[key] = bad
				plan["history"] = historyCopy
				if _, err := p.fitStrategy(plan, "ready", 7); err == nil {
					t.Fatal("unexpected history accepted", key)
				}
			}
		})
	}
}
