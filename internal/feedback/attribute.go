// Package feedback 校验真实展示事件，按实际位置归因。返回候选本身不是展示。
package feedback

import (
	"slices"
	"time"
)

// Event 同一决策下的实际展示或后续动作，时间使用客户端声明的带时区时点。
type Event struct {
	ID       string    `json:"event_id"`
	Item     string    `json:"item_id"`
	Position int       `json:"position"`
	Action   string    `json:"action"`
	Time     time.Time `json:"event_time"`
}

// Allowed 展示顺序可变化，但位置不能超过返回长度，物品必须确实在当次结果中。
func (e Event) Allowed(items []string, start, end time.Time) bool {
	return e.Position >= 1 && e.Position <= len(items) && slices.Contains(items, e.Item) && !e.Time.Before(start) && !e.Time.After(end)
}
