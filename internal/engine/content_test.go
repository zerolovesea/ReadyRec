package engine

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"readyrec/internal/dataset"
)

func TestNormalizationAndRanking(t *testing.T) {
	got := titleTerms("ＡＢＣ 123，山林徒步 / abc 月")
	if !slices.Equal(got, []string{"123", "abc", "山林", "徒步", "月", "林徒"}) {
		t.Fatal(got)
	}
	candidates := []scored{}
	var heap top
	for i := 0; i < 829; i++ {
		c := scored{fmt.Sprintf("id-%d", i), float64(i % 13), float64(i % 23)}
		candidates = append(candidates, c)
		heap.add(c)
	}
	slices.SortFunc(candidates, compare)
	ranked := heap.ordered("SHARED_TAGS", 1)
	for i, c := range ranked {
		if c.ItemID != candidates[i].id {
			t.Fatalf("rank %d: %+v", i, c)
		}
	}
}

func TestVectorBound(t *testing.T) {
	items := make([]dataset.Item, 560)
	for i := range items {
		items[i] = dataset.Item{ID: fmt.Sprint(i), Features: map[string]dataset.Value{"v": {Vector: []float64{1}}}}
	}
	f := dataset.Feature{Key: "v", Dimension: 128}
	if _, err := vectors(t.Context(), items, f, nil, time.Time{}); err == nil {
		t.Fatal("excessive vector budget accepted")
	}
	if _, err := vectors(t.Context(), items[:559], f, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func TestMergeSkipsRepeats(t *testing.T) {
	a := []Candidate{{ItemID: "a"}, {ItemID: "b"}, {ItemID: "d"}}
	b := []Candidate{{ItemID: "a", Branch: 1}, {ItemID: "c", Branch: 1}, {ItemID: "d", Branch: 1}}
	got := merge([][]Candidate{a, b}, "round_robin")
	if !slices.Equal(got, []Candidate{a[0], b[1], a[1], b[2]}) {
		t.Fatal(got)
	}
}

func TestSplitHistory(t *testing.T) {
	d := &dataset.Snapshot{Items: map[string]dataset.Item{"a": {Active: true}, "b": {Active: true}, "c": {Active: true}}, Events: map[string]dataset.Event{}}
	add := func(session int, at int64, item string) {
		d.Events[fmt.Sprint(len(d.Events))] = dataset.Event{SessionID: fmt.Sprint(session), TimeUS: at, ItemID: item}
	}
	for i := 0; i < 20; i++ {
		at := int64(i * 10)
		add(i, at, "a")
		switch i {
		case 1:
			add(i, at+1, "unknown")
			add(i, at+2, "b")
		case 2:
			add(i, at+1, "a")
			add(i, at+2, "c")
		case 13:
			add(i, at+10, "b")
		case 15, 18:
			add(i, at+1, "c")
			add(i, at+2, "a")
		default:
			add(i, at+1, "b")
		}
	}
	got, err := split(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.train) != 12 || len(got.valid) != 3 || len(got.test) != 4 || got.report["cold_pairs"] != 1 || got.report["excluded_valid_pairs"] != 1 || len(got.counts) != 1 || got.stats["unmatched_events"] != 1 {
		t.Fatal(got.report, got.stats)
	}
}

// 典型小表构建，四场景含完全相同的词项和分组，便于比较复用与限额成本。
func BenchmarkRelated(b *testing.B) {
	for _, n := range []int{1000, 5000, 10000} {
		for _, sceneCount := range []int{1, 4} {
			b.Run(fmt.Sprintf("%d-items-%d-scenes", n, sceneCount), func(b *testing.B) {
				items := map[string]dataset.Item{}
				for i := 0; i < n; i++ {
					id := fmt.Sprintf("%05d", i)
					items[id] = dataset.Item{ID: id, Title: fmt.Sprintf("主题%d 课程%d", i%50, i), CategoryID: fmt.Sprintf("C%d", i%20), Active: true}
				}
				data := dataset.Snapshot{Items: items, Mapping: []byte(`{"item_id":"id","title":"标题","category_id":"类别","availability":{"all_public":true}}`)}
				const strategy = `{"recall":["title","category"],"merge":"priority","max_per_group":null}`
				var scenes []byte
				if sceneCount == 4 {
					scenes = []byte(`{"detail":` + strategy + `,"daily":` + strategy + `,"related":` + strategy + `}`)
				}
				b.ResetTimer()
				for b.Loop() {
					out, err := Build(b.Context(), &data, []byte(strategy), scenes, nil)
					if err != nil || out.Report["covered_count"] != n {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
