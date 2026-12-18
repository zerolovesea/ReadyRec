package warehouse

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
)

// Strategy 只开放课程模板已经实现的召回参数。未启用的召回路上限必须为零。
type Strategy struct {
	Algorithm     string `json:"algorithm"`
	TopK          int    `json:"top_k"`
	MaxSessions   int    `json:"max_sessions"`
	MaxItems      int    `json:"max_items"`
	MaxPerGroup   int    `json:"max_per_group"`
	PoolSize      int    `json:"pool_size"`
	CFLimit       int    `json:"cf_limit"`
	ContentLimit  int    `json:"content_limit"`
	FallbackLimit int    `json:"fallback_limit"`
}

// DefaultStrategy 对应未带 strategy 的既有 course_home_v1 封套。
func DefaultStrategy() Strategy {
	return Strategy{Algorithm: "hybrid", TopK: 20, MaxSessions: 5, MaxItems: 20, MaxPerGroup: 5,
		PoolSize: 100, CFLimit: 100, ContentLimit: 50, FallbackLimit: 30}
}

// Valid 在签名计划编译和生产封套核验两个入口共用。
func (s Strategy) Valid() bool {
	if s.TopK < 1 || s.TopK > 20 || s.MaxSessions < 1 || s.MaxSessions > 5 || s.MaxItems < 1 || s.MaxItems > 20 ||
		s.MaxPerGroup < 1 || s.MaxPerGroup > 20 || s.PoolSize < s.TopK || s.PoolSize > 100 ||
		s.FallbackLimit < 1 || s.FallbackLimit > 30 || s.CFLimit < 0 || s.CFLimit > 100 || s.ContentLimit < 0 || s.ContentLimit > 50 {
		return false
	}
	switch s.Algorithm {
	case "hybrid":
		return s.CFLimit > 0 && s.ContentLimit > 0
	case "item_cf":
		return s.CFLimit > 0 && s.ContentLimit == 0
	case "content":
		return s.CFLimit == 0 && s.ContentLimit > 0
	case "popular":
		return s.CFLimit == 0 && s.ContentLimit == 0
	default:
		return false
	}
}

func (s Strategy) accepts(reason string) bool {
	return reason == "ITEM_CF" && s.CFLimit > 0 || reason == "INTEREST_MATCH" && s.ContentLimit > 0 || reason == "POPULAR"
}

func (p planning) strategy() Strategy {
	if p.Strategy == nil {
		return DefaultStrategy()
	}
	return *p.Strategy
}

func strategyFields(v any) bool {
	if !exactFields(v, "algorithm", "top_k", "max_sessions", "max_items", "max_per_group", "pool_size", "cf_limit", "content_limit", "fallback_limit") {
		return false
	}
	raw, err := json.Marshal(v)
	var strategy Strategy
	return err == nil && json.Unmarshal(raw, &strategy) == nil && strategy.Valid()
}

// BindStrategy 从当前登记的七字段母版派生按内容寻址的计划。原始授权、业务时点和输入范围均不可修改。
// 恢复时重新计算相同文件名，已有文件必须逐字节相同。
func (c *Coordinator) BindStrategy(ctx context.Context, base, expected string, strategy Strategy) (ref, hash string, err error) {
	if !validID.MatchString(base) || !strategy.Valid() {
		return "", "", invalidJob
	}
	data, err := metadata(ctx, c.Config.Root, base, 16<<20)
	if err != nil || digest(data) != expected {
		return "", "", invalidEvidence
	}
	value, err := decode(data)
	if err != nil || !documentFields("plan", "prepare", value) {
		return "", "", invalidEvidence
	}
	if strategy == DefaultStrategy() {
		return base, expected, nil
	}
	plan := value.(map[string]any)
	plan["strategy"] = strategy
	raw, err := json.Marshal(plan)
	if err != nil {
		return "", "", err
	}
	ref = "plan_" + digest(raw) + ".json"
	hash, err = immutable(ctx, filepath.Join(c.Config.Root, ref), func(w io.Writer) error { _, err := w.Write(raw); return err })
	return ref, hash, err
}
