package dataset

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Column 是上传分析的公开摘要。用途未知、个人数据或未获准列永远不提供样例。
type Column struct {
	Name         string    `json:"name"`
	ValueType    string    `json:"value_type"`
	Samples      []string  `json:"samples"`
	Missing      int       `json:"missing"`
	Duplicates   int       `json:"duplicates"`
	Suggested    *string   `json:"suggested"`
	FeatureHint  *string   `json:"feature_hint"`
	HintReason   string    `json:"hint_reason"`
	NumericRange []float64 `json:"numeric_range,omitempty"`
}

var sensitive = regexp.MustCompile(`(?i)用户|个人|主体|兴趣|访客|电话|手机|证件|身份证|姓名|邮箱|地址|学号|员工|匿名|会话|账号|密码|经纬|ip地址|user|subject|email|mobile|phone|name_of|address|token|session|secret|password`)
var publicTags = regexp.MustCompile(`(?i)标签|分类|主题|分组|栏目|类别|tag|category|topic`)

var columnRole = map[string]string{
	"编号": "item_id", "item_id": "item_id", "内容编号": "item_id", "资源号": "item_id", "音频编号": "item_id", "资源编号": "item_id", "课程编号": "item_id",
	"名称": "title", "标题": "title", "title": "title", "栏目": "category_id", "category_id": "category_id", "分类": "category_id", "类别": "category_id",
	"group_id": "group_id", "创作者编号": "group_id", "展示组": "group_id", "上架": "is_active", "上线": "is_active", "在播": "is_active", "is_active": "is_active",
	"事件编号": "event_id", "event_id": "event_id", "session_id": "session_id", "匿名会话": "session_id", "发生时间": "event_time", "event_time": "event_time",
}

// Profile 检查传入的全部行。候选依据只使用聚合统计，关键字段仍须人工确认。
func (t *Table) Profile(kind string) []Column {
	columns := make([]Column, len(t.Columns))
	for i, name := range t.Columns {
		c := Column{Name: name, Samples: []string{}, ValueType: "empty"}
		seen := map[string]bool{}
		var low, high float64
		var nums, dates, arrays, booleans, tags int
		for _, r := range t.Rows {
			cell := r.Values[i]
			v := cell.Value
			if cell.Null || v == "" {
				c.Missing++
				continue
			}
			if seen[v] {
				c.Duplicates++
			}
			seen[v] = true
			if x, ok := number(v); ok {
				if nums == 0 || x < low {
					low = x
				}
				if nums == 0 || x > high {
					high = x
				}
				nums++
			} else if _, err := time.Parse(time.RFC3339Nano, v); err == nil {
				dates++
			} else if strings.EqualFold(v, "true") || strings.EqualFold(v, "false") {
				booleans++
			} else if strings.HasPrefix(v, "[") {
				var a []float64
				if json.Unmarshal([]byte(v), &a) == nil && len(a) > 0 {
					arrays++
				} else {
					tags++
				}
			} else if strings.ContainsAny(v, "|,，;；｜") {
				tags++
			}
		}
		count := len(t.Rows) - c.Missing
		switch {
		case count == 0:
		case nums == count:
			c.ValueType = "number"
		case dates == count:
			c.ValueType = "date"
		case booleans == count:
			c.ValueType = "boolean"
		case nums+dates+booleans > 0:
			c.ValueType = "mixed"
		default:
			c.ValueType = "text"
		}
		c.HintReason = fmt.Sprintf("非空 %d/%d，去重后 %d 个值", count, len(t.Rows), len(seen))
		role := columnRole[strings.ToLower(name)]
		if count >= 3 && len(seen) > 1 && !sensitive.MatchString(name) {
			if role != "" {
				c.Suggested = &role
			} else {
				hint := ""
				good := 0
				switch {
				case arrays*10 >= count*9:
					hint, good = "vector", arrays
				case dates*10 >= count*9:
					hint, good = "time", dates
				case nums*10 >= count*9:
					hint, good = "number", nums
					c.NumericRange = []float64{low, high}
				case tags*10 >= count*9 || publicTags.MatchString(name):
					hint, good = "tags", max(tags, count)
				case c.Duplicates > 0:
					hint, good = "category", count
				}
				if hint != "" {
					c.FeatureHint = &hint
					c.HintReason += fmt.Sprintf("，候选类型匹配 %d/%d", good, count)
				}
			}
			if kind == "catalog" && arrays == 0 && role != "" && role != "event_id" && role != "event_time" {
				for _, r := range t.Rows {
					v := r.Values[i].Value
					if v != "" && utf8.RuneCountInString(v) <= 128 {
						c.Samples = append(c.Samples, v)
					}
					if len(c.Samples) == 3 {
						break
					}
				}
			}
		}
		columns[i] = c
	}
	return columns
}
