package dataset

import (
	"encoding/json"
	"time"
)

// Snapshot 仅 materialize 的结果可传入构建。app 入库前须对主体键与会话键去标识化。
type Snapshot struct {
	Mapping       json.RawMessage
	Items         map[string]Item
	Subjects      map[string][]string
	Events        map[string]Event
	Report        map[string]any
	CatalogDigest string
	ObservedAt    time.Time
}

// Item 是目录中的一件物品，保留下架记录以便后续复核。
type Item struct {
	ID         string           `json:"item_id"`
	Title      string           `json:"title,omitempty"`
	CategoryID string           `json:"category_id,omitempty"`
	GroupID    string           `json:"group_id,omitempty"`
	Active     bool             `json:"is_active"`
	Features   map[string]Value `json:"features"`
}

// Value 的含义由映射中对应键的 kind 决定。缺失以 map 中无此键表示，数值零仍是有效值。
type Value struct {
	Category string    `json:"category,omitempty"`
	Tags     []string  `json:"tags,omitempty"`
	Number   float64   `json:"number,omitempty"`
	TimeUS   int64     `json:"time_us,omitempty"`
	Vector   []float64 `json:"vector,omitempty"`
}

// Event 表示一个正向动作。按事件编号去重，按会话和 UTC 微秒排序。
type Event struct {
	SessionID string `json:"session_id"`
	ItemID    string `json:"item_id"`
	TimeUS    int64  `json:"time_us"`
}

// Mapping 将目录列投影为稳定键，状态必须显式确认。
type Mapping struct {
	ItemID       string `json:"item_id"`
	Title        string `json:"title"`
	CategoryID   string `json:"category_id"`
	GroupID      string `json:"group_id"`
	Availability struct {
		AllPublic bool   `json:"all_public"`
		Column    string `json:"column"`
		Active    string `json:"active"`
		Inactive  string `json:"inactive"`
	} `json:"availability"`
	Features []Feature `json:"features"`
}

// Feature 声明列含义和转换规则。向量维度与编码器共同标识其空间。
type Feature struct {
	Key       string  `json:"key"`
	Column    string  `json:"column"`
	Kind      string  `json:"kind"`
	Unit      string  `json:"unit"`
	Encoder   string  `json:"encoder"`
	Dimension int     `json:"dimension"`
	Separator string  `json:"separator"`
	Extract   TagRule `json:"extract"`
}

// TagRule 的字典只应用一次，null 表示明确丢弃。
type TagRule struct {
	Mode       string             `json:"mode"`
	Separators []string           `json:"separators"`
	LeafAfter  string             `json:"leaf_after"`
	Dictionary map[string]*string `json:"dictionary"`
	OnUnmapped string             `json:"on_unmapped"`
}
