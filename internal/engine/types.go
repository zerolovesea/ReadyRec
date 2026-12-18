// Package engine 根据冻结的小表快照构建有界、可重放的候选池。
package engine

import (
	"encoding/json"
	"sync"

	"readyrec/internal/dataset"
)

// BuildResult 以业务键索引场景池。完成后视为只读，可供并发查询。
type BuildResult struct {
	Report          map[string]any
	EventStats      map[string]any
	Items           map[string]Pools
	Subjects        map[string]Pools
	Strategies      map[string]Strategy
	Behavior        map[string]Pools
	Weights         map[string][]byte
	interestIndexes sync.Map
}

// Pools 以场景名为键，条目按融合后名次排列，每个场景最多五十条。
type Pools map[string][]Candidate

// Candidate 的 Branch 是策略中从零开始的首个贡献路。
type Candidate struct {
	ItemID string `json:"item_id"`
	Reason string `json:"reason"`
	Branch int    `json:"branch"`
}

// Strategy 固定某一场景的召回、排序和组限规则。MaxPerGroup 零值表示不限制。
type Strategy struct {
	Recall          []Branch        `json:"recall"`
	InterestFeature string          `json:"interest_feature"`
	Rank            []RankRule      `json:"rank"`
	Merge           string          `json:"merge"`
	MaxPerGroup     int             `json:"max_per_group"`
	NextModel       json.RawMessage `json:"next_model"`
}

// Branch 引用内置算法或已确认特征键。
type Branch struct {
	Name    string
	Feature string `json:"feature"`
}

// UnmarshalJSON 区分内置名称和同名自定义特征。
func (b *Branch) UnmarshalJSON(raw []byte) error {
	if json.Unmarshal(raw, &b.Name) == nil && b.Name != "" {
		return nil
	}
	var ref struct {
		Feature string `json:"feature"`
	}
	if json.Unmarshal(raw, &ref) != nil || ref.Feature == "" {
		return dataset.Problem("INVALID_RECIPE", "请指定召回方式或特征")
	}
	b.Feature = ref.Feature
	return nil
}

// MarshalJSON 保留策略原有的字符串和特征对象两种写法。
func (b Branch) MarshalJSON() ([]byte, error) {
	if b.Feature != "" {
		return json.Marshal(map[string]string{"feature": b.Feature})
	}
	return json.Marshal(b.Name)
}

// RankRule 表示最多三项业务分中的一项。数值沿用原列单位，新鲜度单位为天。
type RankRule struct {
	Feature string  `json:"feature"`
	Mode    string  `json:"mode"`
	Weight  float64 `json:"weight"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
	Span    float64 `json:"span"`
	Days    int     `json:"days"`
}

// ParseStrategies 解析主策略和额外场景，拒绝覆盖 default。
func ParseStrategies(strategy, scenes json.RawMessage) (map[string]Strategy, error) {
	var primary Strategy
	all := map[string]Strategy{}
	if json.Unmarshal(strategy, &primary) != nil || (len(scenes) > 0 && json.Unmarshal(scenes, &all) != nil) || len(all) > 3 {
		return nil, dataset.Problem("INVALID_RECIPE", "请检查主策略和不超过三个附加场景")
	}
	if all == nil {
		all = map[string]Strategy{}
	}
	if _, exists := all["default"]; exists {
		return nil, dataset.Problem("INVALID_RECIPE", "附加场景不能与默认场景重名")
	}
	all["default"] = primary
	return all, nil
}
