package course

import (
	"cmp"
	"errors"
	"maps"
	"math"
	"slices"

	"readyrec/internal/dataset/history"
)

type scores map[string]float64
type set map[string]bool

// ordered 原始分值并列按 ID 字节序。融合后额外比较最佳单路名次。
func ordered(v scores, best map[string]int, limit int) []string {
	ids := slices.Collect(maps.Keys(v))
	slices.SortFunc(ids, func(a, b string) int {
		if d := cmp.Compare(v[b], v[a]); d != 0 {
			return d
		}
		if d := cmp.Compare(best[a], best[b]); d != 0 {
			return d
		}
		return cmp.Compare(a, b)
	})
	return ids[:min(limit, len(ids))]
}

// Trainer 只累计训练正向关系。计数阶段尚未见到验证或测试答案。
type Trainer struct {
	bySubject bool
	cf        bool
	units     map[string]int
	pairs     map[string]map[string]int
	popular   scores
	nPairs    int
	stats     map[string]float64
}

// NewTrainer 为单个场景生成独立共现表。
func NewTrainer(scene Scene) *Trainer {
	t := &Trainer{units: map[string]int{}, pairs: map[string]map[string]int{}, popular: scores{}, stats: map[string]float64{}}
	for _, r := range scene.Recall {
		if r.Name == "item_cf" {
			t.cf = true
			t.bySubject = r.Params["unit"] == "subject"
		}
	}
	return t
}

// Add 接收一人的有序历史。热度按完整学习人数计，共现仅取每单位最近 50 门不同课程。
func (t *Trainer) Add(events []history.Event, scenes []string, items map[string]history.Version) error {
	unique := set{}
	groups := map[[2]string][]string{}
	for _, e := range events {
		if !slices.Contains(scenes, e.Scene) {
			continue
		}
		if _, ok := items[e.Item]; !ok {
			continue
		}
		t.stats["training_positives"]++
		unique[e.Item] = true
		if t.cf {
			key := [2]string{e.Scene, e.Session}
			if t.bySubject {
				key = [2]string{}
			}
			groups[key] = append(groups[key], e.Item)
		}
	}
	for id := range unique {
		t.popular[id]++
	}
	for _, seq := range groups {
		picked := set{}
		for i := len(seq) - 1; i >= 0; i-- {
			if picked[seq[i]] {
				continue
			}
			if len(picked) == 50 {
				t.stats["truncated_units"]++
				break
			}
			picked[seq[i]] = true
		}
		for a := range picked {
			t.units[a]++
			if t.pairs[a] == nil {
				t.pairs[a] = map[string]int{}
			}
			for b := range picked {
				if a == b {
					continue
				}
				if t.pairs[a][b] == 0 {
					t.nPairs++
					if t.nPairs > 12_000_000 {
						return errors.New("BUDGET_EXCEEDED")
					}
				}
				t.pairs[a][b]++
			}
		}
	}
	return nil
}

// Weight 是冻结的近邻或热度。当 Seed 为空时 Score 以不同学习人数计。
type Weight struct {
	Scene string  `parquet:"scene"`
	Seed  string  `parquet:"seed"`
	Item  string  `parquet:"item_id"`
	Score float64 `parquet:"score"`
}

// Finish 输出按种子稳定排列的余弦前 100 名和独立热榜。
func (t *Trainer) Finish(scene string) ([]Weight, map[string]float64) {
	var out []Weight
	for _, id := range ordered(t.popular, nil, len(t.popular)) {
		out = append(out, Weight{scene, "", id, t.popular[id]})
	}
	for _, a := range slices.Sorted(maps.Keys(t.pairs)) {
		v := scores{}
		for b, n := range t.pairs[a] {
			v[b] = float64(n) / math.Sqrt(float64(t.units[a])*float64(t.units[b]))
		}
		t.stats["truncated_edges"] += float64(max(0, len(v)-100))
		for _, id := range ordered(v, nil, 100) {
			out = append(out, Weight{scene, a, id, v[id]})
		}
	}
	t.stats["trained_items"] = float64(len(t.popular))
	return out, t.stats
}
