package engine

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"readyrec/internal/dataset"
)

type pair struct {
	Seed, Target string
	At           int64
}

type samples struct {
	train, valid, test []pair
	vocab              []string
	stats, report      map[string]any
	counts             map[string][]string
}

// split 按会话首事件时间切分，等于边界的会话放入后段，跨界会话整段舍弃。
// 下架与未知项打断相邻关系，测试冷对保留在分母，验证冷对不用于选轮。
func split(d *dataset.Snapshot) (*samples, error) {
	if len(d.Events) == 0 {
		return nil, dataset.Problem("EVENTS_REQUIRED", "行为召回需要包含正向动作的事件投影")
	}
	history := map[string][]dataset.Event{}
	active, unmatched := 0, 0
	for _, item := range d.Items {
		if item.Active {
			active++
		}
	}
	seen := map[string]bool{}
	for _, event := range d.Events {
		history[event.SessionID] = append(history[event.SessionID], event)
		if d.Items[event.ItemID].Active {
			seen[event.ItemID] = true
		} else {
			unmatched++
		}
	}
	for _, events := range history {
		slices.SortFunc(events, func(a, b dataset.Event) int { return cmp.Compare(a.TimeUS, b.TimeUS) })
	}
	sessions := slices.Sorted(maps.Keys(history))
	slices.SortStableFunc(sessions, func(a, b string) int { return cmp.Compare(history[a][0].TimeUS, history[b][0].TimeUS) })
	valTime := history[sessions[len(sessions)*70/100]][0].TimeUS
	testTime := history[sessions[len(sessions)*85/100]][0].TimeUS
	portion := func(us int64) int {
		if us >= testTime {
			return 2
		}
		if us >= valTime {
			return 1
		}
		return 0
	}
	var parts [3][]pair
	excluded := 0
	for _, id := range sessions {
		events := history[id]
		segment := portion(events[0].TimeUS)
		if segment != portion(events[len(events)-1].TimeUS) {
			excluded += len(events)
			continue
		}
		last := ""
		for _, event := range events {
			if !d.Items[event.ItemID].Active {
				last = ""
				excluded++
				continue
			}
			if last == event.ItemID {
				excluded++
				continue
			}
			if last != "" {
				parts[segment] = append(parts[segment], pair{last, event.ItemID, event.TimeUS})
			}
			last = event.ItemID
		}
	}
	result := &samples{train: parts[0], test: parts[2], counts: map[string][]string{}}
	counts := map[string]map[string]int{}
	targets, vocab := map[string]bool{}, map[string]bool{}
	for _, p := range result.train {
		vocab[p.Seed], vocab[p.Target] = true, true
		targets[p.Target] = true
		if counts[p.Seed] == nil {
			counts[p.Seed] = map[string]int{}
		}
		counts[p.Seed][p.Target]++
	}
	result.vocab = slices.Sorted(maps.Keys(vocab))
	for seed, freq := range counts {
		ids := slices.Sorted(maps.Keys(freq))
		slices.SortStableFunc(ids, func(a, b string) int { return cmp.Compare(freq[b], freq[a]) })
		result.counts[seed] = ids[:min(poolSize, len(ids))]
	}
	for _, p := range parts[1] {
		if counts[p.Seed] != nil && targets[p.Target] {
			result.valid = append(result.valid, p)
		}
	}
	if valTime == testTime || len(targets) < 2 || len(result.valid) == 0 || len(result.test) == 0 {
		return nil, dataset.Problem("INSUFFICIENT_PAIRS", "请补充跨时段的有效会话，训练目标至少两种，验证和测试段都要有有效相邻对")
	}
	cold := 0
	start, end := result.test[0].At, result.test[0].At
	for _, p := range result.test {
		if counts[p.Seed] == nil || !targets[p.Target] {
			cold++
		}
		start = min(start, p.At)
		end = max(end, p.At)
	}
	result.stats = map[string]any{"pairs": len(parts[0]) + len(parts[1]) + len(parts[2]), "items_without_events": active - len(seen), "unmatched_events": unmatched}
	result.report = map[string]any{"reused": false, "train_pairs": len(result.train), "valid_pairs": len(result.valid), "excluded_valid_pairs": len(parts[1]) - len(result.valid), "test_pairs": len(result.test), "excluded_events": excluded, "cold_pairs": cold, "test_start": time.UnixMicro(start).UTC(), "test_end": time.UnixMicro(end).UTC(), "counts": metrics(result.test, result.counts)}
	return result, nil
}

func metrics(test []pair, pools map[string][]string) map[string]float64 {
	hit, rr := 0.0, 0.0
	for _, p := range test {
		place := slices.Index(pools[p.Seed], p.Target)
		if place >= 0 && place < 5 {
			hit++
			rr += 1 / float64(place+1)
		}
	}
	return map[string]float64{"hit_rate_at_5": hit / float64(len(test)), "mrr_at_5": rr / float64(len(test))}
}
