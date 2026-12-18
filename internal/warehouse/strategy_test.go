package warehouse

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"testing"
)

// 默认准备计划可以服务多个配置。训练选择固化后，预测不得绕开已审批的参数。
func TestStrategyPublication(t *testing.T) {
	ctx := t.Context()
	c, g, base := harness(t)
	spec := productionSpec(t, c, base)
	s := Strategy{Algorithm: "popular", TopK: 3, MaxSessions: 2, MaxItems: 7, MaxPerGroup: 2, PoolSize: 8, FallbackLimit: 12}
	planRef, planHash := spec["plan_ref"].(string), spec["plan_digest"].(string)
	name, hash, err := c.BindStrategy(ctx, planRef, planHash, s)
	if err != nil || name != "plan_"+hash+".json" || hash == planHash {
		t.Fatal(name, err)
	}
	if second, h2, err := c.BindStrategy(ctx, planRef, planHash, s); err != nil || second != name || h2 != hash {
		t.Fatal(second, err)
	}
	if _, _, err := c.BindStrategy(ctx, planRef, "different", s); err == nil {
		t.Fatal("registration replaced")
	}
	if ref, h, err := c.BindStrategy(ctx, planRef, planHash, DefaultStrategy()); err != nil || ref != planRef || h != planHash {
		t.Fatal(ref, err)
	}
	variant := maps.Clone(spec)
	variant["plan_ref"] = name
	plan := func(phase string, task object, allowed bool) object {
		t.Helper()
		raw, err := c.Plan(ctx, encoded(t, stageRecipe(task, phase)))
		if (err == nil) != allowed {
			t.Fatal(phase, allowed, err)
		}
		if !allowed {
			return nil
		}
		var out object
		if json.Unmarshal(raw, &out) != nil {
			t.Fatal("invalid envelope")
		}
		return out
	}
	seal := func(ref parentRef) {
		if _, err := c.Seal(ctx, []string{ref.Attempt}); err != nil {
			t.Fatal(err)
		}
	}
	plan("prepare", variant, false)
	seal(runProduction(t, c, g, plan("prepare", spec, true), false))
	seal(runProduction(t, c, g, plan("fit", variant, true), false))
	if _, err := c.Review(ctx, "approve", "task_fit", "reviewer"); err != nil {
		t.Fatal(err)
	}
	plan("predict", spec, false)
	predict := plan("predict", variant, true)
	if predict["plan_digest"] != hash {
		t.Fatal("unexpected plan")
	}
	// 模拟作业仍输出被禁用的 ITEM_CF 路由，完整性检查必须阻止发布。
	bad := stage(predict, "predict", "wrong_reason")
	seal(runProduction(t, c, g, bad, false))
	if _, err := c.Review(ctx, "publish", "wrong_reason", "reviewer"); err == nil {
		t.Fatal("disabled channel accepted")
	}
	seal(runProduction(t, c, g, predict, false, func(root string, p Part) Part {
		if p.Role == "candidates" {
			return fixturePart(t, root, p.Role, []candidateRow{{"u1", "m1", "popular", 1}})
		}
		if p.Role == "results" {
			return fixturePart(t, root, p.Role, []itemRow{{"u1", 1, "m1", "POPULAR", "home"}})
		}
		return p
	}))
	if _, err := c.Preview(ctx, "task_predict", "u1", s.TopK+1); err == nil {
		t.Fatal("preview ignored K")
	}
	if _, err := c.Review(ctx, "publish", "task_predict", "reviewer"); err != nil {
		t.Fatal(err)
	}
	pub, err := c.Published(ctx)
	if err != nil || pub.Strategy != s {
		t.Fatal(pub.Strategy, err)
	}
	write(t, filepath.Join(c.Config.Root, name), []byte("{}"))
	if _, err = c.Published(ctx); err == nil {
		t.Fatal("plan substitution")
	}
	if _, _, err = c.BindStrategy(ctx, planRef, planHash, s); err == nil {
		t.Fatal("modified plan overwritten")
	}
}

func TestStrategyValidation(t *testing.T) {
	s := DefaultStrategy()
	var doc object
	if err := json.Unmarshal(encoded(t, s), &doc); err != nil {
		t.Fatal(err)
	}
	if !strategyFields(doc) {
		t.Fatal("default fields")
	}
	for name, bad := range (object{"algorithm": "popular", "top_k": 21, "max_sessions": 0, "max_items": 21, "pool_size": 19,
		"max_per_group": 0, "cf_limit": 0, "content_limit": 51, "fallback_limit": 0, "extra": nil}) {
		copy := maps.Clone(doc)
		copy[name] = bad
		if strategyFields(copy) {
			t.Fatal(name)
		}
		delete(copy, name)
		if name != "extra" && strategyFields(copy) {
			t.Fatal("missing", name)
		}
	}
}
