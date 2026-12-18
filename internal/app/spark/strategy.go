package spark

import (
	"context"
	"encoding/json"

	"readyrec/internal/warehouse"
)

// 除策略参数和本次数据集编号外，所有请求字段均须与已登记模板逐项一致。
func (p Profile) fitStrategy(plan fields, id string, k any) (warehouse.Strategy, error) {
	var in struct {
		History struct {
			Sessions int `json:"max_sessions"`
			Items    int `json:"max_items"`
		} `json:"history"`
		Scenes struct {
			Home struct {
				Recall   []any `json:"recall"`
				Limits   []int `json:"recall_limits"`
				Fallback int   `json:"fallback_limit"`
				Group    int   `json:"max_per_group"`
				Pool     int   `json:"pool_size"`
			} `json:"home"`
		} `json:"scenes"`
	}
	var strategy warehouse.Strategy
	if json.Unmarshal([]byte(encode(plan)), &in) != nil {
		return strategy, invalid()
	}
	home := in.Scenes.Home
	if len(home.Recall) != len(home.Limits) || len(home.Limits) < 1 || len(home.Limits) > 2 {
		return strategy, invalid()
	}
	strategy.TopK = 20
	if k != nil && json.Unmarshal([]byte(encode(k)), &strategy.TopK) != nil {
		return strategy, invalid()
	}
	strategy.MaxSessions, strategy.MaxItems = in.History.Sessions, in.History.Items
	strategy.PoolSize, strategy.MaxPerGroup, strategy.FallbackLimit = home.Pool, home.Group, home.Fallback
	want := decode(p.Plan)
	want["dataset_id"] = id
	history := want["history"].(fields)
	history["max_sessions"], history["max_items"] = strategy.MaxSessions, strategy.MaxItems
	scene := want["scenes"].(fields)["home"].(fields)
	base := scene["recall"].([]any)
	scene["pool_size"], scene["max_per_group"], scene["fallback_limit"] = strategy.PoolSize, strategy.MaxPerGroup, strategy.FallbackLimit
	scene["recall_limits"] = home.Limits
	switch {
	case len(home.Recall) == 2:
		strategy.Algorithm, strategy.CFLimit, strategy.ContentLimit = "hybrid", home.Limits[0], home.Limits[1]
	case home.Recall[0] == "content":
		scene["recall"] = base[1:]
		strategy.Algorithm, strategy.ContentLimit = "content", home.Limits[0]
	case home.Recall[0] == "popular":
		scene["recall"] = []string{"popular"}
		scene["recall_limits"] = []int{strategy.FallbackLimit}
		strategy.Algorithm = "popular"
	default:
		scene["recall"] = base[:1]
		strategy.Algorithm, strategy.CFLimit = "item_cf", home.Limits[0]
	}
	if !strategy.Valid() || hash(want) != hash(plan) {
		return strategy, invalid()
	}
	return strategy, nil
}

func (j job) strategy() warehouse.Strategy {
	if j.Strategy == nil {
		return warehouse.DefaultStrategy()
	}
	return *j.Strategy
}

func (s *Service) compile(ctx context.Context, j *job) (json.RawMessage, error) {
	recipe := decode(j.Recipe)
	if recipe == nil {
		return nil, invalid()
	}
	planDigest := s.evidence["plan_digest"]
	if j.Kind == "model" || j.Kind == "build" {
		ref, digest, err := s.coord.BindStrategy(ctx, s.profile.PlanRef, planDigest, j.strategy())
		if err != nil {
			return nil, err
		}
		recipe["plan_ref"], planDigest = ref, digest
	}
	raw, err := s.coord.Plan(ctx, []byte(encode(recipe)))
	if err != nil {
		return nil, err
	}
	envelope := decode(raw)
	for name, digest := range s.evidence {
		if name == "input_digest" && j.Kind != "dataset" {
			continue
		}
		if name == "plan_digest" {
			digest = planDigest
		}
		if envelope[name] != digest {
			return nil, stateError()
		}
	}
	return raw, nil
}
