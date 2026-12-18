package data

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func param(v float64) *float64 { return &v }

func TestScalarSQLGrammarAndTypes(t *testing.T) {
	tests := []struct {
		text     string
		expected float64
	}{
		{"x + 2 * 3", 10},
		{"SELECT input.x / 2 + 5.5e-1 FROM input", 2.55},
		{"- (x - 2) * 5", -10},
		{"CASE WHEN x > 3 AND NOT x >= 5 THEN x ELSE 1/0 END", 4},
		{"CASE WHEN x <> 4 OR x IS NULL THEN -4 ELSE ABS(-2) END", 2},
		{"CASE WHEN (x >= 1 AND x < 8) THEN 1 ELSE 0 END", 1},
		{"CASE WHEN NULL IS NOT NULL THEN x ELSE x + 1 END", 5},
		{"CASE WHEN NULL > 1 OR x=4 THEN 2 ELSE 3 END", 2},
		{"CASE WHEN NULL > 1 AND x=4 THEN 2 ELSE 3 END", 3},
		{"COALESCE(NULLIF(x, 4), NULL, 17, LN(-1))", 17},
		{"LEAST(GREATEST(x,5),6)", 5},
		{"LN(EXP(x)) + POWER(SQRT(x),3)", 12},
		{"FLOOR(x/3) + CEIL(x/3) + ROUND(x/3)", 4},
		{"coalesce(x / nullif(x-x,0), :fallback)", 7},
	}
	for _, test := range tests {
		t.Run(test.text, func(t *testing.T) {
			node := Node{Op: "sql", Expression: test.text}
			if strings.Contains(test.text, ":fallback") {
				node.Parameters = map[string]*float64{"fallback": param(7)}
			}
			tree, e := compileSQL(node)
			if e != nil {
				t.Fatal(e)
			}
			got, e := tree.eval([2]scalar{{4, true}, {}})
			if e != nil || !got.valid || math.Abs(got.value-test.expected) > 1e-10 {
				t.Fatal(got, e)
			}
		})
	}
}

func TestScalarSQLRejectsUnknownOperationsAndBindings(t *testing.T) {
	for _, raw := range []string{
		"", "SELECT x", "x FROM input", "SELECT x FROM users", "SELECT x, y FROM input",
		"SELECT x FROM input JOIN accounts ON 1=1", "SELECT x FROM input LIMIT 5",
		"SELECT x FROM input; SELECT 1", "(SELECT x FROM input)", "DROP TABLE users",
		"x + load_extension(1)", "readfile(x)", "random(x)", "SUM(x)", "COUNT(*)",
		"x /*comment*/ + 1", "x -- comment", "x; DELETE FROM t", "x || 'text'",
		"x + account", "x + input.z", "x + :missing", "x + y", "x + .", "x > 1",
		"x + (x = 2)", "CASE WHEN x THEN 1 ELSE 0 END", "x + coalesce()",
		"x + abs(1,2)", "x + 1e101", strings.Repeat("(", 17) + "x" + strings.Repeat(")", 17),
		"x" + strings.Repeat("+1", 70), "x" + strings.Repeat(" ", 1024),
	} {
		if _, err := compileSQL(Node{Op: "sql", Expression: raw}); err == nil {
			t.Fatalf("unexpectedly accepted %q", raw)
		}
	}
	for _, node := range []Node{
		{Expression: "x + :p", Parameters: map[string]*float64{"p": nil}},
		{Expression: "x + :p", Parameters: map[string]*float64{"p": param(math.Inf(1))}},
		{Expression: "x", Parameters: map[string]*float64{"unused": param(0)}},
		{Expression: "x", Other: "second"},
	} {
		if _, err := compileSQL(node); err == nil {
			t.Fatal(node)
		}
	}
	if _, err := compileSQL(Node{Expression: "SELECT x +\n unavailable FROM input"}); err == nil || !strings.Contains(err.Error(), "第 2 行第 2 列") || strings.Contains(err.Error(), "unavailable") {
		t.Fatal(err)
	}
}

func TestScalarSQLEndToEndAndReplay(t *testing.T) {
	db, h := testService(t, "")
	m := matrix{Columns: []string{"subject_id", "amount", "views", "outcome"}}
	for i := 0; i < 30; i++ {
		amount := strconv.Itoa(i)
		if i == 5 {
			amount = ""
		}
		m.Rows = append(m.Rows, []string{"001", amount, strconv.Itoa(i % 4), strconv.Itoa(i % 2)})
	}
	table, err := seal(t.Context(), db, "p", "observations", "file", m)
	if err != nil {
		t.Fatal(err)
	}
	snap := Snapshot{ID: "snap_sql", Base: table.Name, Tables: []Table{table}}
	if err := db.Create(t.Context(), "p", "snapshot", snap.ID, snap); err != nil {
		t.Fatal(err)
	}
	r := Recipe{Name: "score", SnapshotID: snap.ID, User: "subject_id", LabelKind: "binary", Label: "outcome", Threshold: 1, Nodes: []Node{
		{Name: "views_num", Column: "views", Op: "number"},
		{Name: "rate", Op: "sql", Column: "amount", OtherFeature: true, Other: "views_num",
			Expression: "SELECT COALESCE(input.x / NULLIF(y, 0), :default) * :scale FROM input",
			Parameters: map[string]*float64{"scale": param(2), "default": param(-1)}},
		{Name: "log_rate", Column: "rate", FromFeature: true, Op: "log"},
	}}
	var summary featureSummary
	post(t, h, "feature-previews", r, 200, &summary)
	if len(summary.Plans) != 1 || summary.Plans[0].TreeSize < 3 || summary.Plans[0].Rows != 30 || summary.Plans[0].Dialect != "scalar-v1" {
		t.Fatal(summary.Plans)
	}
	var v FeatureVersion
	post(t, h, "feature-versions", r, 201, &v)
	d, err := Load(t.Context(), db, "p", v.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range d.Rows {
		var expected float64
		// Independent static reference. User expressions never reach this DB.
		err := db.DB.QueryRowContext(t.Context(), `SELECT COALESCE(CAST(NULLIF(?, '') AS REAL)/NULLIF(?, 0), -1)*2`, m.Rows[i][1], i%4).Scan(&expected)
		if err != nil || row.X[1] != expected || i < len(summary.Values) && !slices.Equal(summary.Values[i], row.X) {
			t.Fatal(i, expected, row.X, err)
		}
	}
	r.Name = "next"
	r.Nodes[1].Parameters["scale"] = param(3)
	var next FeatureVersion
	post(t, h, "feature-versions", r, 201, &next)
	if next.Signature == v.Signature {
		t.Fatal("parameter not bound to signature")
	}
	old, err := Load(t.Context(), db, "p", v.ID)
	if err != nil || old.Rows[1].X[1] != 2 {
		t.Fatal(err)
	}
	if _, err := Load(t.Context(), db, "other", v.ID); err == nil {
		t.Fatal("cross project replay")
	}
	r.Nodes[1].OtherFeature = false
	r.Nodes[1].Other = "outcome"
	post(t, h, "feature-versions", r, 422, nil)
}

func TestScalarSQLLeakageAndRuntimeErrors(t *testing.T) {
	m := matrix{Columns: []string{"user_id", "y", "ts", "complete", "v"}, Rows: [][]string{{"001", "1", "1", "1", "0"}}}
	r := Recipe{LabelKind: "binary", Label: "y", User: "user_id", Time: "ts", LabelReady: "complete", AsOf: "10"}
	for _, n := range []Node{
		{Column: "v", Expression: "x/0"},
		{Column: "v", Expression: "LN(x)"},
		{Column: "v", Expression: "EXP(x+1000)"},
		{Column: "v", Expression: "NULLIF(x,0)"},
		{Column: "v", Other: "y", Expression: "x+y"},
		{Column: "v", Other: "complete", Expression: "x+y"},
		{Column: "v", Other: "unknown", Expression: "x+y"},
		{Column: "y", Expression: "x"},
		{Column: "user_id", Expression: "x"},
		{Column: "v", Expression: "x", FromFeature: true},
	} {
		n.Name = "feature"
		n.Op = "sql"
		r.Nodes = []Node{n}
		if _, err := transform(t.Context(), m, Snapshot{}, r); err == nil {
			t.Fatal(n)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.Nodes = []Node{{Op: "sql", Column: "v", Expression: "x", Name: "safe"}}
	if _, err := transform(ctx, m, Snapshot{}, r); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func FuzzScalarSQL(f *testing.F) {
	for _, expr := range []string{"x", "SELECT input.x FROM input", "CASE WHEN x > 0 THEN 1 ELSE 0 END", "NULLIF(x, 4)", "x + :gain", "x + ln("} {
		f.Add(expr)
	}
	f.Fuzz(func(t *testing.T, expr string) {
		n := Node{Expression: expr}
		root, err := compileSQL(n)
		if err != nil {
			return
		}
		for _, x := range []scalar{{2, true}, {0, true}, {}} {
			result, err := root.eval([2]scalar{x, {}})
			if err == nil && result.valid && !finiteScalar(result.value) {
				t.Fatal(result)
			}
		}
	})
}

func TestLegacyFeatureSignature(t *testing.T) {
	// Frozen pre-SQL serialization. New optional fields must stay absent in
	// the signature of an older recipe.
	legacy := `{"Schema":"local-v1","Base":"scores","Joins":null,"Recipe":{"name":"","snapshot_id":"","label_kind":"none","label":"","threshold":0,"user":"","item":"","group":"","weight":"","time":"","available":"","nodes":[{"name":"value","op":"number","column":"x","other":"","days":0,"width":0}]}}`
	r := Recipe{Name: "saved", SnapshotID: "snap_one", LabelKind: "none", Nodes: []Node{{Op: "number", Column: "x", Name: "value"}}}
	d, e := transform(t.Context(), matrix{Columns: []string{"x"}, Rows: [][]string{{"2"}}}, Snapshot{Base: "scores"}, r)
	if e != nil || d.Signature != digest([]byte(legacy)) {
		t.Fatal(e, d)
	}
}
