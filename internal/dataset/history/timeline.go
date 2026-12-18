package history

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"time"
)

// Version 保存上游假名实体的一次属性、绑定或观测修订，时间均为 UTC 微秒。
type Version struct {
	Key      string `parquet:"entity_key"`
	Start    int64  `parquet:"start_us"`
	Stop     int64  `parquet:"stop_us"`
	Known    int64  `parquet:"available_us"`
	Revision int64  `parquet:"revision"`
	Tags     string `parquet:"tags"`
	Group    string `parquet:"group_id"`
	Active   bool   `parquet:"active"`
	Value    string `parquet:"value"`
	Feature  string `parquet:"feature"`
}

// Select 先按决策时刻 known 还原每个起点的最高修订，再判断业务时刻 at。
// latest 保留最新显式空值，禁止回退到更早非空值。
func Select(rows []Version, at, known int64, mode string, ttlSeconds int64) (Version, bool, error) {
	latest := map[int64]Version{}
	for _, v := range rows {
		if v.Start > at || v.Known > known {
			continue
		}
		if prev, ok := latest[v.Start]; !ok || prev.Revision < v.Revision {
			latest[v.Start] = v
		} else if prev.Revision == v.Revision && prev != v {
			return Version{}, false, errors.New("DUPLICATE_REVISION")
		}
	}
	var out Version
	var found bool
	for start, v := range latest {
		if mode == "state" && v.Stop != 0 && at >= v.Stop || mode == "exact" && at != start || ttlSeconds > 0 && at-start >= ttlSeconds*1e6 {
			continue
		}
		if found && mode == "state" {
			return Version{}, false, errors.New("IDENTITY_OVERLAP")
		}
		if !found || start > out.Start {
			out = v
			found = true
		}
	}
	return out, found, nil
}

// Event 表示全局去重后的事件。首次正向归并须等到回放时点。
type Event struct {
	ID       string `parquet:"event_id"`
	Subject  string `parquet:"subject_key"`
	Item     string `parquet:"item_id"`
	Action   string `parquet:"action"`
	At       int64  `parquet:"event_us"`
	Known    int64  `parquet:"available_us"`
	Replaced int64  `parquet:"replaced_us"`
	Session  string `parquet:"session_id"`
	Scene    string `parquet:"scene"`
}

// Order 按发生时刻排序。同刻事件以稳定编号消除读片顺序影响，不互作历史。
func Order(events []Event) {
	slices.SortFunc(events, func(a, b Event) int {
		if d := cmp.Compare(a.At, b.At); d != 0 {
			return d
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

// Positive 读取同一主体按发生时间升序的事件。会话穿过午夜，排除不受截断影响。
func (p Prepare) Positive(events []Event, at, known int64, gap int) []Event {
	start := at - int64(p.Source.Days)*24*3600*1e6
	return p.PositiveBetween(events, start, at, known, gap)
}

// PositiveBetween 按显式左闭右开窗口归并正向行为。评估答案窗独立于历史回看天数。
func (p Prepare) PositiveBetween(events []Event, start, at, known int64, gap int) []Event {
	var out []Event
	seen := map[[3]string]bool{}
	last := map[string]int64{}
	session := map[string]string{}
	for _, e := range events {
		if e.At < start || e.At >= at || e.Known > known || e.Replaced != 0 && known >= e.Replaced || !slices.Contains(p.Samples.Positive, e.Action) {
			continue
		}
		if e.Session == "" {
			if session[e.Scene] == "" || e.At-last[e.Scene] >= int64(gap)*time.Minute.Microseconds() {
				session[e.Scene] = strconv.FormatInt(e.At, 10)
			}
			e.Session = session[e.Scene]
			last[e.Scene] = e.At
		}
		key := [3]string{e.Scene, e.Session, e.Item}
		if !seen[key] {
			seen[key] = true
			out = append(out, e)
		}
	}
	return out
}

// Assign 按号码在事件发生时的有效区间和每次修订的可知时点，还原归属。
// 相邻相同主体合并，缺口不延续，重叠拒绝。返回行只含获知的主体假名。
func Assign(event Event, bindings []Version, through int64) ([]Event, error) {
	if event.Known > through {
		return nil, nil
	}
	changes := []int64{event.Known}
	for _, b := range bindings {
		if b.Start <= event.At && b.Known > event.Known && b.Known <= through {
			changes = append(changes, b.Known)
		}
	}
	slices.Sort(changes)
	changes = slices.Compact(changes)
	if len(changes) > 256 {
		return nil, errors.New("BUDGET_EXCEEDED")
	}
	var rows []Event
	for _, at := range changes {
		v, ok, err := Select(bindings, event.At, at, "state", 0)
		if err != nil {
			return nil, err
		}
		if n := len(rows); n > 0 && rows[n-1].Replaced == 0 {
			if ok && rows[n-1].Subject == v.Value {
				continue
			}
			rows[n-1].Replaced = at
		}
		if ok {
			e := event
			e.Subject, e.Known = v.Value, at
			rows = append(rows, e)
		}
	}
	return rows, nil
}
