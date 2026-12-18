package data

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestMaturityAndCutoffs(t *testing.T) {
	// Decisions 1..12, at 1-hour intervals. A=7, B=10 and W=13.
	hour := func(i int) string { return strconv.Itoa(i * 3600) }
	m := matrix{Columns: []string{"user_id", "event", "arrival", "complete", "y"}}
	for i := 1; i <= 13; i++ {
		m.Rows = append(m.Rows, []string{"001", hour(i), hour(i), hour(i), strconv.Itoa(i)})
	}
	m.Rows[0][3] = hour(5) // positive, still unknown at hours 2-4
	m.Rows[1][3] = ""      // never declared complete
	m.Rows[2][4] = ""      // no label: cannot become a negative
	m.Rows[3][2] = hour(6) // event at 4 arrives at 6
	m.Rows[7][3] = hour(11)
	m.Rows[12][4] = "outside cutoff"
	r := Recipe{Time: "event", Available: "arrival", LabelReady: "complete", LabelWindowHours: 2, AsOf: hour(13), User: "user_id", LabelKind: "binary", Label: "y", Threshold: 1, TrainPercent: 50, ValidPercent: 25, Nodes: []Node{{Name: "prior", Op: "count", Days: 7}, {Name: "past_label", Op: "sum", Column: "y", Days: 7}}}
	d, err := transform(t.Context(), m, Snapshot{}, r)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, s := range d.Rows {
		got = append(got, s.ID)
	}
	if !slices.Equal(got, []string{"1", "4", "5", "7", "10", "11"}) {
		t.Fatal(got, d.Excluded)
	}
	if d.Rows[0].Known != 5*3600e6 || !slices.Equal(d.Rows[1].X, []float64{3, 0}) || !slices.Equal(d.Rows[2].X, []float64{3, 1}) || !slices.Equal(d.Rows[3].X, []float64{6, 10}) {
		t.Fatal(d.Rows)
	}
	for _, reason := range []string{"outside_cutoff", "missing_label", "missing_ready", "immature_train", "immature_valid", "immature_test"} {
		want := 1
		if reason == "immature_valid" {
			want = 2
		}
		if d.Excluded[reason] != want {
			t.Fatal(reason, d.Excluded)
		}
	}
	summary := summarize(d)
	if summary.Counts["train"] != 3 || summary.Positive != 3 || summary.Stats[1].Max != 1 || len(summary.Values) != 3 || summary.Cutoffs["test"] != "1970-01-01T13:00:00Z" {
		t.Fatal(summary)
	}
	r.Nodes[1].Column = "complete"
	if _, err = transform(t.Context(), m, Snapshot{}, r); err == nil {
		t.Fatal("readiness leakage")
	}
	r.Nodes = r.Nodes[:1]
	r.AsOf = ""
	if _, err = transform(t.Context(), m, Snapshot{}, r); err == nil {
		t.Fatal("missing watermark")
	}
}

func TestDelayedCurrentPayloadAndExactWindow(t *testing.T) {
	m := matrix{Columns: []string{"u", "ts", "arrived", "value", "label"}}
	for i := 0; i < 20; i++ {
		at := strconv.Itoa(i * 86400)
		m.Rows = append(m.Rows, []string{"x", at, at, "2", "1"})
	}
	m.Rows[2][2] = strconv.Itoa(4 * 86400)
	m.Rows[3][2] = ""
	r := Recipe{User: "u", Time: "ts", Available: "arrived", Label: "label", LabelKind: "binary", Threshold: 1, Nodes: []Node{{Name: "current", Column: "value", Op: "number"}, {Name: "history", Op: "count", Days: 7}}}
	d, e := transform(t.Context(), m, Snapshot{}, r)
	if e != nil {
		t.Fatal(e)
	}
	if d.Excluded["late_payload"] != 1 || d.Excluded["missing_arrival"] != 1 || len(d.Rows) != 18 {
		t.Fatal(d.Excluded)
	}
	for _, row := range d.Rows {
		if row.ID == "3" || row.ID == "4" {
			t.Fatal("late row exposed", row)
		}
		if row.ID == "5" && row.X[1] != 3 || row.ID == "8" && row.X[1] != 6 || row.ID == "12" && row.X[1] != 7 {
			t.Fatal(row)
		}
	}
	if _, ok := timestamp("2026-01-01T00:00:00.0000001Z"); ok {
		t.Fatal("silently rounded sub-microsecond arrival")
	}
}

func TestJoinCountsAgainstSQL(t *testing.T) {
	db, _ := testService(t, "")
	events := matrix{[]string{"key"}, [][]string{{"x"}, {"z"}, {"x"}, {""}, {"w"}}}
	dims := matrix{[]string{"key", "v"}, [][]string{{"x", "X"}, {"w", "W"}, {"", "none"}}}
	left, err := seal(t.Context(), db, "p", "events", "file", events)
	if err != nil {
		t.Fatal(err)
	}
	right, err := seal(t.Context(), db, "p", "dims", "file", dims)
	if err != nil {
		t.Fatal(err)
	}
	snap := Snapshot{Tables: []Table{left, right}}
	for _, kind := range []string{"left", "inner"} {
		flow := Flow{Base: "events", Joins: []Join{{"events", "dims", "key", "key", kind}}}
		joined, checks, err := assemble(t.Context(), db, "p", snap, flow)
		if err != nil {
			t.Fatal(err)
		}
		var total, matched, nulls int
		q := `WITH e(k) AS (VALUES ('x'),('z'),('x'),(NULL),('w')), d(k,v) AS (VALUES ('x','X'),('w','W'),(NULL,'none'))
             SELECT count(*), count(d.k), (SELECT count(*) FROM e WHERE k IS NULL) FROM e ` + kind + ` JOIN d ON e.k=d.k`
		if err := db.DB.QueryRowContext(t.Context(), q).Scan(&total, &matched, &nulls); err != nil {
			t.Fatal(err)
		}
		c := checks[0]
		if total != len(joined.Rows) || total != c.Output || c.Input != 5 || c.Matched != matched || c.NullKeys != nulls || c.LeftDuplicates != 1 || c.RightNullKeys != 1 {
			t.Fatal(c)
		}
		altered := snap
		altered.Tables = slices.Clone(snap.Tables)
		altered.Tables[1].Kinds = []string{"number", "text"}
		if _, _, e := assemble(t.Context(), db, "p", altered, flow); e == nil || !strings.Contains(e.Error(), "dims.key") || !strings.Contains(e.Error(), "events.key") {
			t.Fatal("unlocated type conflict", e)
		}
	}
}
