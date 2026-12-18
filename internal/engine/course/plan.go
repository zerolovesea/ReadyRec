// Package course 按冻结时间窗训练课程共现模型和计算主体名单。
package course

import (
	"encoding/json"
	"errors"
	"slices"
	"time"

	"readyrec/internal/dataset/history"
)

// Route 用统一结构表示内置名称或带版本参数的引用。
type Route struct {
	Name    string         `json:"name"`
	Version int            `json:"version"`
	Params  map[string]any `json:"params"`
}

// UnmarshalJSON 兼容简写，保留显式版本供能力检查。
func (r *Route) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		r.Version = 1
		r.Params = map[string]any{}
		return json.Unmarshal(raw, &r.Name)
	}
	type ref Route
	return json.Unmarshal(raw, (*ref)(r))
}

// Scene 固定召回顺序、组限与热门补位预算。
type Scene struct {
	Recall        []Route            `json:"recall"`
	Limits        []int              `json:"recall_limits,omitempty"`
	Fallback      string             `json:"fallback"`
	FallbackLimit int                `json:"fallback_limit,omitempty"`
	Exclude       bool               `json:"exclude_seen"`
	Pool          int                `json:"pool_size"`
	MaxGroup      int                `json:"max_per_group,omitempty"`
	Ranker        Route              `json:"ranker"`
	Reranker      string             `json:"reranker,omitempty"`
	Share         string             `json:"share_group,omitempty"`
	Utility       map[string]float64 `json:"utility"`
}

// Fit 分开记录实验窗和本次拟合截止。
type Fit struct {
	Kind string `json:"kind"`
	Plan struct {
		Format    int    `json:"format"`
		DatasetID string `json:"dataset_id"`
		History   struct {
			Scope    string `json:"scope"`
			Sessions int    `json:"max_sessions"`
			Items    int    `json:"max_items"`
			Gap      int    `json:"gap_minutes"`
		} `json:"history"`
		Split struct {
			Train    time.Time `json:"train_end"`
			Valid    time.Time `json:"valid_end"`
			Test     time.Time `json:"test_end"`
			Complete time.Time `json:"complete_through"`
		} `json:"split"`
		Scenes   map[string]Scene           `json:"scenes"`
		Tasks    map[string]json.RawMessage `json:"tasks"`
		Delivery string                     `json:"delivery"`
		Seed     int64                      `json:"seed"`
	} `json:"plan"`
	Cutoff   time.Time `json:"training_cutoff"`
	K        int       `json:"evaluation_k"`
	Baseline string    `json:"baseline_id,omitempty"`
}

// Validate 仅允许已安装的课程规则，不将未实现的学习模型降级为热门。
func (f Fit) Validate(p history.Prepare) error {
	plan := f.Plan
	w := plan.Split
	if !w.Train.Before(w.Valid) || !w.Valid.Before(w.Test) || w.Test.After(w.Complete) || w.Complete.After(p.Source.At) {
		return errors.New("INVALID_SPLIT")
	}
	if f.Kind == "production" && !f.Cutoff.Equal(p.Source.At) || f.Kind == "experiment" && !f.Cutoff.Equal(w.Train) {
		return errors.New("INVALID_CUTOFF")
	}
	if plan.Format != 2 || plan.Delivery != "batch" || plan.History.Scope != "subject" || len(plan.Tasks) != 0 {
		return errors.New("UNSUPPORTED_OBJECTIVE")
	}
	for name, s := range plan.Scenes {
		if !slices.Contains(p.Samples.History, name) || !slices.Contains(p.Samples.Exclude, name) {
			return errors.New("SCENE_SET_MISMATCH")
		}
		if !s.Exclude || s.Pool < f.K {
			return errors.New("INVALID_POOL")
		}
		if s.Ranker.Name != "none" || s.Ranker.Version != 1 || len(s.Ranker.Params) > 0 || s.Reranker != "" && s.Reranker != "none" || s.Share != "" || len(s.Utility) > 0 {
			return errors.New("UNSUPPORTED_OBJECTIVE")
		}
		if s.Fallback == "empty" && s.FallbackLimit > 0 {
			return errors.New("INVALID_FALLBACK")
		}
		if len(s.Limits) != 0 && len(s.Limits) != len(s.Recall) {
			return errors.New("INVALID_RECALL_LIMITS")
		}
		seen := map[string]bool{}
		for _, r := range s.Recall {
			if seen[r.Name] {
				return errors.New("DUPLICATE_RECALL")
			}
			seen[r.Name] = true
			if r.Version != 1 || !slices.Contains([]string{"item_cf", "content", "popular"}, r.Name) {
				return errors.New("MODEL_UNAVAILABLE")
			}
			if len(r.Params) != 0 && (r.Name != "item_cf" || len(r.Params) != 1 || (r.Params["unit"] != "subject" && r.Params["unit"] != "session")) {
				return errors.New("INVALID_MODEL_PARAMS")
			}
		}
		if (seen["content"] || s.Fallback == "content") && p.Separators() == nil {
			return errors.New("MISSING_FEATURE")
		}
	}
	return nil
}
