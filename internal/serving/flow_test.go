package serving_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/engine"
	"readyrec/internal/serving"
	"readyrec/internal/source"
)

func example(t *testing.T, file string) []byte {
	t.Helper()
	b, err := os.ReadFile("../../docs/reference/examples/" + file)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func read(t *testing.T, file string) *dataset.Table {
	t.Helper()
	table, err := source.Read(t.Context(), "csv", example(t, file+".csv"))
	if err != nil {
		t.Fatal(err)
	}
	return table
}

func build(t *testing.T, d *dataset.Snapshot, strategy, scenes []byte) serving.View {
	t.Helper()
	b, err := engine.Build(t.Context(), d, strategy, scenes, nil)
	if err != nil {
		t.Fatal(err)
	}
	return serving.View{Enabled: true, ValidUntil: d.ObservedAt.Add(time.Hour), ObservedAt: d.ObservedAt, Build: b, Policy: d.Items, Catalog: d.Items, Interests: d.Subjects, Blocked: map[string]bool{}}
}

func query(t *testing.T, v serving.View, q serving.Query, expected ...string) serving.Result {
	t.Helper()
	got, err := serving.Resolve(v, q, v.ObservedAt)
	if err != nil {
		t.Fatal(err)
	}
	var actual []string
	for _, item := range got.Items {
		actual = append(actual, item.ItemID)
	}
	if !slices.Equal(expected, actual) {
		t.Fatalf("want %v got %+v", expected, got)
	}
	return got
}

func TestRelated(t *testing.T) {
	d, err := dataset.Materialize(t.Context(), example(t, "related/dataset.json"), map[string]*dataset.Table{"items": read(t, "related/items")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := build(t, d, []byte(`{"recall":["title","category"],"merge":"priority","max_per_group":null}`), nil)
	q := serving.Query{SeedItemID: "001", TopK: 3}
	result := query(t, v, q, "002", "003")
	if result.Items[0].Reason != "TITLE_SIMILAR" || result.Items[1].Reason != "SAME_CATEGORY" || !strings.Contains(result.Details[0], "标题有 3 个相同词，共 5 个不同词，相似度 0.6000") || *result.ShortfallReason != "POOL_EXHAUSTED" {
		t.Fatal(result)
	}
	query(t, v, serving.Query{RecentItemIDs: []string{"001", "002"}}, "003")
	v.Blocked["002"] = true
	query(t, v, q, "003")
	unavailable := query(t, v, serving.Query{SeedItemID: "1"})
	if *unavailable.ShortfallReason != "SEED_UNAVAILABLE" {
		t.Fatal(unavailable)
	}
	v.Catalog = map[string]dataset.Item{"001": v.Policy["001"]}
	query(t, v, q)
	if _, err := serving.Resolve(v, q, v.ValidUntil); err == nil {
		t.Fatal("expired view accepted")
	}
}

func TestFourTables(t *testing.T) {
	tables := map[string]*dataset.Table{}
	for _, name := range []string{"catalog", "links", "topics", "people"} {
		tables[name] = read(t, "multi_table/"+name)
	}
	spec := example(t, "multi_table/dataset.json")
	d, err := dataset.Materialize(t.Context(), spec, tables, nil)
	if err != nil {
		t.Fatal(err)
	}
	var options struct{ Strategy, Scenes json.RawMessage }
	if err = json.Unmarshal(example(t, "multi_table/scenes.json"), &options); err != nil {
		t.Fatal(err)
	}
	v := build(t, d, options.Strategy, options.Scenes)
	var expected map[string][]string
	if err = json.Unmarshal(example(t, "multi_table/expected.json"), &expected); err != nil {
		t.Fatal(err)
	}
	for id, items := range expected {
		result := query(t, v, serving.Query{SubjectID: id}, items...)
		if slices.Contains(result.ReasonCodes, "EMPTY_INTEREST") != (id == "004") {
			t.Fatalf("id %q: %+v", id, result)
		}
	}
	query(t, v, serving.Query{SeedItemID: "A", Scene: "detail"}, "B", "C")
	query(t, v, serving.Query{InterestTags: []string{"钢琴"}}, "C", "A")
	if v.Build.Report["matched_subjects"] != 2 || v.Build.Report["nonempty_subjects"] != 3 || v.Build.Report["subject_count"] != 4 {
		t.Fatal(v.Build.Report)
	}
	tables["topics"].Rows = append(tables["topics"].Rows, tables["topics"].Rows[0])
	if _, err = dataset.Materialize(t.Context(), spec, tables, nil); err == nil || !strings.HasPrefix(err.Error(), "JOIN_NOT_UNIQUE") {
		t.Fatalf("duplicate lookup: %v", err)
	}
}

func shortcut(t *testing.T, name string) (*dataset.Snapshot, []byte) {
	t.Helper()
	var config struct{ Mapping, Strategy json.RawMessage }
	if err := json.Unmarshal(example(t, "related/"+name+".json"), &config); err != nil {
		t.Fatal(err)
	}
	spec := `{"mode":"materialize","observed_at":"2026-12-15T01:00:00Z","inputs":[{"name":"items"}],"outputs":{"catalog":{"from":"items","mapping":` + string(config.Mapping) + `}}}`
	d, err := dataset.Materialize(t.Context(), []byte(spec), map[string]*dataset.Table{"items": read(t, "related/"+name)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d, config.Strategy
}

func TestRankAndTags(t *testing.T) {
	d, s := shortcut(t, "with_features")
	v := build(t, d, s, nil)
	r := query(t, v, serving.Query{SeedItemID: "A01"}, "A03", "A02", "A07")
	if !slices.Contains(r.ReasonCodes, "GROUP_LIMIT") || !strings.Contains(r.Details[0], "0.7250") {
		t.Fatal(r)
	}
	v = build(t, d, []byte(`{"recall":[{"feature":"audio"}],"merge":"priority","max_per_group":null}`), nil)
	query(t, v, serving.Query{SeedItemID: "A01"}, "A03", "A02")
	d, s = shortcut(t, "raw_tags")
	v = build(t, d, s, nil)
	query(t, v, serving.Query{SeedItemID: "R01"}, "R02", "R03", "R04")
}

func TestCounts(t *testing.T) {
	spec := `{"mode":"materialize","observed_at":"2026-12-15T01:00:00Z","inputs":[{"name":"catalog"},{"name":"events"}],"outputs":{"catalog":{"from":"catalog","mapping":{"item_id":"内容编号","category_id":"栏目","availability":{"all_public":true}}},"events":{"from":"events","mapping":{"event_id":"事件编号","session_id":"匿名会话","item_id":"内容编号","event_time":"发生时间"}}}}`
	d, err := dataset.Materialize(t.Context(), []byte(spec), map[string]*dataset.Table{"catalog": read(t, "next_item/catalog"), "events": read(t, "next_item/events")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := build(t, d, []byte(`{"recall":["transition_count","category"],"merge":"round_robin","max_per_group":null}`), nil)
	report := v.Build.Report["training"].(map[string]any)
	if report["train_pairs"] != 224 || report["valid_pairs"] != 48 || report["test_pairs"] != 48 {
		t.Fatal(report)
	}
	r := query(t, v, serving.Query{SeedItemID: "T00", TopK: 1}, "T03")
	if r.Items[0].Reason != "OFTEN_NEXT" || r.ShortfallReason != nil {
		t.Fatal(r)
	}
}
