// Package serving 为预览、正式查询、导出和交付执行相同的最终资格和组限规则。
package serving

import (
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/engine"
)

// View 是同一代次的只读快照。回退后 Policy 仍为旧策略目录，Catalog 保持最新目录。
// 调用方负责按当前授权、撤回和采集时间确定 SubjectDenied，交付前复核代次。
type View struct {
	Interests              map[string][]string
	BuildID                string
	Enabled                bool
	Generation             int64
	ValidUntil, ObservedAt time.Time
	Policy, Catalog        map[string]dataset.Item
	Blocked                map[string]bool
	SubjectDenied          bool
	Build                  *engine.BuildResult
}

// Query 四种入口互斥。SubjectID 由调用方换成域内假名，近期物品从新到旧。
type Query struct {
	Scene         string   `json:"scene,omitempty"`
	SeedItemID    string   `json:"seed_item_id,omitempty"`
	SubjectID     string   `json:"subject_id,omitempty"`
	RecentItemIDs []string `json:"recent_item_ids,omitempty"`
	InterestTags  []string `json:"interest_tags,omitempty"`
	TopK          int      `json:"top_k,omitempty"`
}

// Result 只公开名次与首路理由。管理解释与过滤信息不能随公开结果序列化。
type Result struct {
	Items           []Entry  `json:"items"`
	ShortfallReason *string  `json:"shortfall_reason"`
	BuildID         string   `json:"build_id"`
	Scene           string   `json:"scene"`
	RequestID       string   `json:"request_id,omitempty"`
	Generation      int64    `json:"generation"`
	Details         []string `json:"-"`
	ReasonCodes     []string `json:"-"`
}

// Entry 是最终合法的一项，Rank 从一开始连续编号。
type Entry struct {
	ItemID string `json:"item_id"`
	Reason string `json:"reason"`
	Rank   int    `json:"rank"`
}
