package data

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestComposeTables(t *testing.T) {
	st, h := testService(t, "")
	ctx := t.Context()
	events, err := seal(ctx, st, "p", "events", "file", matrix{[]string{"user_id", "score"}, [][]string{{"001", "5"}}})
	if err != nil {
		t.Fatal(err)
	}
	events.Sheet = "评分"
	users, err := seal(ctx, st, "p", "users", "object", matrix{[]string{"user_id", "region"}, [][]string{{"001", "华东"}}})
	if err != nil {
		t.Fatal(err)
	}
	users.Origin = "oss"
	extra := events
	extra.Name = "extra"
	first := Snapshot{ID: "snap_first", Base: events.Name, Tables: []Table{events, extra}, Joins: []Join{{"events", "extra", "user_id", "user_id", "left"}}}
	second := Snapshot{ID: "snap_next", ParentID: first.ID, Base: users.Name, Tables: []Table{users}}
	for _, s := range []Snapshot{first, second} {
		if _, created, err := commitSnapshot(ctx, st, "p", s); err != nil || !created {
			t.Fatal("fixture", err)
		}
	}
	req := composeRequest{second.ID, []tableRef{{first.ID, events.Name}, {second.ID, users.Name}}}
	var out Snapshot
	post(t, h, "snapshots/compose", req, 201, &out)
	if out.ID == "" || out.ID == first.ID || out.ID == second.ID || out.ParentID != second.ID || out.Base != events.Name ||
		out.Joins == nil || len(out.Joins) != 0 || !reflect.DeepEqual(out.Tables, []Table{events, users}) {
		t.Fatal("composition must only reuse requested table metadata in order", out)
	}
	post(t, h, "snapshots/compose", req, 409, nil)
	req.Parent = out.ID
	var same Snapshot
	post(t, h, "snapshots/compose", req, 200, &same)
	if !reflect.DeepEqual(out, same) {
		t.Fatal("repeat selection should reuse the current snapshot")
	}
	var sample preview
	post(t, h, "previews", Flow{out.ID, "events", []Join{{"events", "users", "user_id", "user_id", "left"}}}, 200, &sample)
	if sample.Total != 1 || sample.Rows[0][len(sample.Columns)-1] != "华东" {
		t.Fatal("joined values changed", sample)
	}
	var history []Snapshot
	if err := st.List(ctx, "p", "snapshot", &history); err != nil || !reflect.DeepEqual(history, []Snapshot{out, second, first}) {
		t.Fatal("selection must not mutate or drop historical snapshots", err)
	}
	if err := os.WriteFile(filepath.Join(st.Dir("p"), "relation-"+events.Digest+".json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	post(t, h, "snapshots/compose", req, 422, nil)
	// An unavailable table must not prevent selection of a different one.
	post(t, h, "snapshots/compose", composeRequest{out.ID, []tableRef{{out.ID, users.Name}}}, 201, nil)
}

func TestComposeValidation(t *testing.T) {
	st, h := testService(t, "")
	ctx := t.Context()
	one, err := seal(ctx, st, "p", "events", "file", matrix{[]string{"id"}, [][]string{{"001"}}})
	if err != nil {
		t.Fatal(err)
	}
	other := one
	other.Name = "EVENTS"
	current := Snapshot{ID: "current", Base: one.Name, Tables: []Table{one, other}}
	if err := st.Create(ctx, "p", "snapshot", current.ID, current); err != nil {
		t.Fatal(err)
	}
	if err := st.Create(ctx, "other", "snapshot", "private", Snapshot{ID: "private", Base: one.Name, Tables: []Table{one}}); err != nil {
		t.Fatal(err)
	}
	ref := tableRef{current.ID, one.Name}
	post(t, h, "snapshots/compose", composeRequest{current.ID, []tableRef{{"private", one.Name}}}, 404, nil)
	for _, bad := range []composeRequest{
		{"", []tableRef{ref}},
		{current.ID, nil},
		{current.ID, []tableRef{{"", one.Name}}},
		{current.ID, []tableRef{{current.ID, "unknown"}}},
		{current.ID, []tableRef{ref, ref}},
		{current.ID, []tableRef{ref, {current.ID, other.Name}}},
		{current.ID, make([]tableRef, 13)},
	} {
		post(t, h, "snapshots/compose", bad, 422, nil)
	}
	for _, field := range []string{"columns", "path", "digest", "grant", "hive", "source"} {
		post(t, h, "snapshots/compose", map[string]any{
			"parent_id": current.ID,
			"tables":    []any{map[string]any{"snapshot_id": current.ID, "name": one.Name, field: nil}},
		}, 422, nil)
	}
	// Use synthetic metadata so the combined budget must be checked before
	// opening any (intentionally absent) data files.
	a := Table{Name: "a", Rows: rowLimit, Columns: make([]string, 10), Kinds: make([]string, 10)}
	b := a
	b.Name = "b"
	large := Snapshot{ID: "large", Tables: []Table{a, b}}
	if err := st.Create(ctx, "p", "snapshot", large.ID, large); err != nil {
		t.Fatal(err)
	}
	var result struct{ Message string }
	post(t, h, "snapshots/compose", composeRequest{large.ID, []tableRef{{large.ID, "a"}, {large.ID, "b"}}}, 422, &result)
	if !strings.Contains(result.Message, "180 万") {
		t.Fatal("did not enforce combined cell limit", result.Message)
	}
	var history []Snapshot
	if err := st.List(ctx, "p", "snapshot", &history); err != nil || len(history) != 2 {
		t.Fatal("a rejected request published a snapshot", err)
	}
}

func TestComposeHiveBatch(t *testing.T) {
	st, h := testService(t, "")
	ctx := t.Context()
	allowed := true
	t.Cleanup(RegisterHiveAuthorizer(st, func(_ context.Context, p string, v HiveTable, _ []string) error {
		if p != "p" || !allowed || v.Grant != hiveGrant {
			return errors.New("denied")
		}
		return nil
	}))
	inputs := hiveFixture(t)
	frozen, err := PublishHive(ctx, st, "p", "", inputs)
	if err != nil {
		t.Fatal(err)
	}
	var local plan
	fileUpload(t, h, []byte("user_id,name\nu001,示例\n"), "users.csv", "", frozen.ID, "replace", 201, &local)
	post(t, h, "snapshots", map[string]string{"plan_id": local.ID, "digest": local.Digest}, 201, nil)
	base := local.Snapshot.ID
	a, b, c := tableRef{frozen.ID, "events"}, tableRef{frozen.ID, "items"}, tableRef{frozen.ID, "more"}
	d := tableRef{base, "users"}
	for _, bad := range [][]tableRef{{a}, {a, b}, {b, a, c}, {a, b, d}, {d, a}, {a, b, c, d}} {
		post(t, h, "snapshots/compose", composeRequest{base, bad}, 422, nil)
	}
	req := composeRequest{base, []tableRef{a, b, c}}
	var active Snapshot
	post(t, h, "snapshots/compose", req, 201, &active)
	if active.Name != "Hive" || active.ParentID != base || active.Base != "events" || !reflect.DeepEqual(active.Tables, frozen.Tables) {
		t.Fatal("Hive metadata changed or private fields escaped")
	}
	var stored Snapshot
	if err := st.Get(ctx, "p", "snapshot", active.ID, &stored); err != nil || validateHiveSet(stored) != nil {
		t.Fatal("private Hive binding lost", err)
	}
	// Even two snapshots referencing the same Hive paths cannot be spliced.
	post(t, h, "snapshots/compose", composeRequest{active.ID, []tableRef{a, {active.ID, "items"}, c}}, 422, nil)
	req.Parent = active.ID
	allowed = false
	post(t, h, "snapshots/compose", req, 422, nil)
	post(t, h, "snapshots/compose", composeRequest{active.ID, []tableRef{d}}, 201, nil)
}
