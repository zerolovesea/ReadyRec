package data

import (
	"strings"
	"testing"
)

// A blocked target can otherwise be copied by joining an arbitrary lookup on
// the target itself. Also cover a chained join where qualification matters.
func TestTargetCannotDriveJoin(t *testing.T) {
	db, h := testService(t, "")
	tables := []Table{}
	add := func(name string, columns []string, rows [][]string) {
		table, err := seal(t.Context(), db, "p", name, "file", matrix{Columns: columns, Rows: rows})
		if err != nil {
			t.Fatal(err)
		}
		tables = append(tables, table)
	}
	add("events", []string{"uid", "outcome", "event"}, [][]string{{"a", "0", "1"}, {"b", "1", "2"}})
	add("profiles", []string{"uid", "outcome"}, [][]string{{"a", "4"}, {"b", "5"}})
	add("lookup", []string{"code", "value"}, [][]string{{"0", "0"}, {"1", "1"}, {"4", "4"}, {"5", "5"}})
	for _, kind := range []string{"left", "inner"} {
		for _, base := range []string{"events", "profiles"} {
			snap := Snapshot{ID: "snap_" + base + "_" + kind, Base: "events", Tables: tables, Joins: []Join{
				{"events", "profiles", "uid", "uid", "left"},
				{base, "lookup", "outcome", "code", kind},
			}}
			if err := db.Create(t.Context(), "p", "snapshot", snap.ID, snap); err != nil {
				t.Fatal(err)
			}
			target := "outcome"
			if base == "profiles" {
				target = "profiles.outcome"
			}
			r := Recipe{Name: snap.ID, SnapshotID: snap.ID, Label: target, LabelKind: "binary", Threshold: 1, Nodes: []Node{{Name: "proxy", Column: "value", Op: "number"}}}
			if _, err := evaluate(t.Context(), db, "p", r); err == nil || !strings.Contains(err.Error(), base+".outcome") {
				t.Fatal("missing lineage error", err)
			}
			post(t, h, "feature-previews", r, 422, nil)
			post(t, h, "feature-versions", r, 422, nil)
			// Previously stored versions have to pass the same validation.
			old := FeatureVersion{ID: "old_" + snap.ID, Recipe: r}
			if err := db.Create(t.Context(), "p", "feature_version", old.ID, old); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(t.Context(), db, "p", old.ID); err == nil || !strings.Contains(err.Error(), "关联") {
				t.Fatal("unprotected replay", err)
			}
			if base == "profiles" {
				// A different source can legitimately reuse the field name.
				r.Label = "outcome"
				post(t, h, "feature-previews", r, 200, nil)
				r.LabelReady = "profiles.outcome"
				r.Time = "event"
				r.AsOf = "10"
				post(t, h, "feature-previews", r, 422, nil)
			}
		}
	}
}

func TestNoAmbiguousJoinedColumns(t *testing.T) {
	db, _ := testService(t, "")
	left, err := seal(t.Context(), db, "p", "events", "file", matrix{[]string{"uid", "score", "dims.score"}, [][]string{{"a", "1", "2"}}})
	if err != nil {
		t.Fatal(err)
	}
	right, err := seal(t.Context(), db, "p", "dims", "file", matrix{[]string{"uid", "score"}, [][]string{{"a", "3"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = assemble(t.Context(), db, "p", Snapshot{Tables: []Table{left, right}}, Flow{Base: "events", Joins: []Join{{"events", "dims", "uid", "uid", "left"}}})
	if err == nil || !strings.Contains(err.Error(), "dims.score") {
		t.Fatal(err)
	}
}

func TestMaterializedProjectionNeedsGrantEvidence(t *testing.T) {
	db, _ := testService(t, "")
	table, err := seal(t.Context(), db, "p", "accounts", "projection", matrix{[]string{"uid"}, [][]string{{"a"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, grant := range []*projection{nil, {Source: "catalog", Relation: "accounts"}} {
		table.Grant = grant
		if _, err := readTable(t.Context(), db, "p", table); err == nil || !strings.Contains(err.Error(), "授权摘要") {
			t.Fatal(err)
		}
	}
}
