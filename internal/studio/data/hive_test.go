package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const hiveGrant = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func testHiveTable(t *testing.T, name string, i int, cols []string, rows [][]string) HiveProjection {
	t.Helper()
	sum, err := hiveDigest(t.Context(), len(cols), rows)
	if err != nil {
		t.Fatal(err)
	}
	return HiveProjection{Name: name, Columns: cols, Rows: rows, Hive: HiveTable{Database: "internal", Table: "src_" + name, Partition: map[string]string{"biz_date": "2026-01-02"}, Path: fmt.Sprintf("readyrec-hive/s_0123456789abcdef0123456789abcdef/%d", i), Digest: sum, Grant: hiveGrant}}
}

func hiveFixture(t *testing.T) []HiveProjection {
	rows := [][]string{}
	for i := 0; i < 60; i++ {
		stamp := 1700000000 + (i/2)*7200
		known, ready := stamp, stamp+1800
		if i%13 == 0 {
			known += 300
		}
		if i%9 == 0 {
			ready += 18000
		}
		val := fmt.Sprintf("%.1f", float64(i)/2)
		if i%6 == 0 {
			val = ""
		}
		rows = append(rows, []string{fmt.Sprintf("u%03d", i%4), fmt.Sprintf("m%d", i%5), strconv.Itoa(i%5 + 1), strconv.Itoa(stamp), strconv.Itoa(known), strconv.Itoa(ready), "1.25", val, "历史"})
	}
	return []HiveProjection{
		testHiveTable(t, "events", 0, []string{"user_id", "item_id", "rating", "time", "available", "ready", "weight", "value", "genre"}, rows),
		testHiveTable(t, "items", 1, []string{"item_id", "category", "genre"}, [][]string{{"m0", "a", "类型甲"}, {"m1", "b", "类型乙"}, {"m2", "c", "类型丙"}, {"m3", "d", "类型丁"}}),
		testHiveTable(t, "more", 2, []string{"item_id", "extra"}, [][]string{{"m0", "1.5"}, {"m1", "-2"}, {"m2", "3"}, {"m3", "4"}, {"m4", "5"}}),
	}
}

func TestHiveFrozenFeatures(t *testing.T) {
	st, h := testService(t, "")
	ctx := t.Context()
	inputs := hiveFixture(t)
	allowed := true
	stop := RegisterHiveAuthorizer(st, func(_ context.Context, p string, v HiveTable, cols []string) error {
		if p != "p" || !allowed || v.Grant != hiveGrant {
			return errors.New("denied")
		}
		return nil
	})
	defer stop()
	first, err := PublishHive(ctx, st, "p", "", inputs)
	if err != nil {
		t.Fatal(err)
	}
	if first.Tables[0].Hive.Path != "" || first.Tables[0].Hive.Grant != "" {
		t.Fatal("private binding escaped")
	}
	flow := Flow{SnapshotID: first.ID, Base: "events", Joins: []Join{{"events", "items", "item_id", "item_id", "left"}, {"items", "more", "item_id", "item_id", "inner"}}}
	var snap Snapshot
	post(t, h, "flows", flow, 201, &snap)
	if snap.Tables[0].Hive.Path != "" || snap.Tables[0].Hive.Grant != "" {
		t.Fatal("flow leaked binding")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v3/projects/p/snapshots", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), hiveGrant) || strings.Contains(w.Body.String(), "readyrec-hive/") {
		t.Fatal("snapshot list exposed private binding")
	}
	r := Recipe{Name: "private-hive-recipe", SnapshotID: snap.ID, User: "user_id", Item: "item_id", Time: "time", Available: "available", LabelKind: "binary", Label: "rating", Threshold: 3, Weight: "weight", Group: "items.genre", LabelReady: "ready", LabelWindowHours: 1, AsOf: "1700216000", TrainPercent: 65, ValidPercent: 20, Nodes: []Node{
		{Name: "window_count", Op: "count", Days: 1},
		{Name: "history", Op: "mean", Column: "rating", Days: 1},
		{Name: "acc", Op: "sum", Column: "rating", Days: 2},
		{Name: "group_enc", Op: "hash", Column: "items.genre"},
		{Name: "combination", Op: "cross", Column: "genre", Other: "category"},
		{Name: "bucket", Op: "bucket", Column: "window_count", FromFeature: true, Width: 3},
		{Name: "logged", Op: "log", Column: "extra"},
		{Name: "num", Op: "number", Column: "extra"},
		{Name: "na", Op: "missing", Column: "value"},
		{Name: "private-op", Op: "sql", Column: "value", Other: "history", OtherFeature: true, Expression: "COALESCE(X, :fallback) + Y", Parameters: map[string]*float64{"fallback": param(0.5)}},
	}}
	var v FeatureVersion
	post(t, h, "feature-versions", r, 201, &v)
	if !v.Hive || !v.Recommendation || v.Rows >= 48 {
		t.Fatal(v.Rows)
	}
	root := filepath.Join(t.TempDir(), "input")
	info, err := ExportHive(ctx, st, "p", v.ID, root)
	if err != nil {
		t.Fatal(err)
	}
	check, err := InspectHive(ctx, st, "p", v.ID)
	if err != nil || !reflect.DeepEqual(info, check) {
		t.Fatal("incorrect plan binding", err)
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 1 || files[0].Name() != "feature.json" {
		t.Fatal(err, files)
	}
	b, err := os.ReadFile(filepath.Join(root, "feature.json"))
	if err != nil || digest(b) != info.Digest {
		t.Fatal(err)
	}
	for _, text := range []string{hiveGrant, "u001", "类型甲", "历史", "src_events", "biz_date", "private-op", "fallback", "COALESCE(X", r.Name, v.ID, snap.ID} {
		if bytes.Contains(b, []byte(text)) {
			t.Fatal("leaked content", text)
		}
	}
	var m hiveManifest
	if err := json.Unmarshal(b, &m); err != nil || m.Format != 2 || len(m.References) < 3 || len(m.Tables) != 3 {
		t.Fatal(err, m)
	}
	d, err := Load(ctx, st, "p", v.ID)
	if err != nil {
		t.Fatal(err)
	}
	dst := os.Getenv("RR_STUDIO_HIVE_FIXTURE")
	local := os.Getenv("RR_STUDIO_HIVE_LOCAL") == "1"
	if local && dst == "" {
		dst = filepath.Join(t.TempDir(), "fixtures")
	}
	if dst != "" {
		if err := os.Mkdir(dst, 0700); err != nil {
			t.Fatal(err)
		}
		refs := []sparkReference{}
		for _, r := range d.Rows {
			refs = append(refs, sparkReference{r.ID, r.User, r.Item, r.Group, r.Split, r.Time, r.Known, r.Weight, r.Y, r.X})
		}
		for name, content := range map[string]any{"tables.json": inputs, "samples.json": refs, "feature.json": json.RawMessage(b)} {
			raw, err := json.Marshal(content)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dst, name), raw, 0600); err != nil {
				t.Fatal(err)
			}
		}
		t.Log(info.Digest, info.Counts)
		if local {
			src, err := filepath.Abs("../../../warehouse/spark/src")
			if err != nil {
				t.Fatal(err)
			}
			main := filepath.Join(src, "main/scala/org/readyrec/batch")
			input, err := filepath.Abs(dst)
			if err != nil {
				t.Fatal(err)
			}
			runFeatureProbe(t, "HiveFeaturesSpec", []string{
				filepath.Join(main, "StudioFeatures.scala"),
				filepath.Join(main, "HiveFeatureOps.scala"),
				filepath.Join(main, "HiveFeatures.scala"),
				filepath.Join(src, "test/scala/org/readyrec/batch/HiveFeaturesSpec.scala"),
			}, input, t.TempDir(), info.Digest)
		}
	}
	if _, err := InspectSpark(ctx, st, "p", v.ID, "missing"); err == nil {
		t.Fatal("Hive feature accepted as MovieLens")
	}
	allowed = false
	post(t, h, "previews", Flow{snap.ID, snap.Base, snap.Joins}, 422, nil)
	post(t, h, "feature-previews", r, 422, nil)
	if _, err := InspectHive(ctx, st, "p", v.ID); err == nil {
		t.Fatal("read revoked version")
	}
	if _, _, err := Relation(ctx, st, "p", first.ID, "events"); err == nil {
		t.Fatal("read revoked relation")
	}
}

func TestHiveInvalidBatch(t *testing.T) {
	st, _ := testService(t, "")
	defer RegisterHiveAuthorizer(st, func(context.Context, string, HiveTable, []string) error { return nil })()
	for name, change := range map[string]func([]HiveProjection){
		"path":             func(p []HiveProjection) { p[1].Hive.Path = "../../events" },
		"cross batch":      func(p []HiveProjection) { p[2].Hive.Path = "readyrec-hive/s_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/2" },
		"duplicate path":   func(p []HiveProjection) { p[1].Hive.Path = p[0].Hive.Path },
		"duplicate table":  func(p []HiveProjection) { p[1].Name = "EVENTS" },
		"duplicate column": func(p []HiveProjection) { p[1].Columns[1] = "ITEM_ID" },
		"reserved column":  func(p []HiveProjection) { p[1].Columns[1] = "__RR_ID" },
		"unsafe name":      func(p []HiveProjection) { p[1].Name = "events;" },
		"unsafe column":    func(p []HiveProjection) { p[1].Columns[0] = "@0" },
		"invalid grant":    func(p []HiveProjection) { p[1].Hive.Grant = "" },
		"changed value":    func(p []HiveProjection) { p[2].Rows[1][1] = "new" },
		"changed order":    func(p []HiveProjection) { p[2].Rows[0], p[2].Rows[1] = p[2].Rows[1], p[2].Rows[0] },
		"ragged":           func(p []HiveProjection) { p[2].Rows[1] = p[2].Rows[1][:1] },
		"unsafe bytes":     func(p []HiveProjection) { p[2].Rows[1][1] = string([]byte{255}) },
		"too long":         func(p []HiveProjection) { p[2].Rows[1][1] = strings.Repeat("字", 1366) },
		"empty":            func(p []HiveProjection) { p[1].Rows = nil },
		"too many rows":    func(p []HiveProjection) { p[1].Rows = make([][]string, rowLimit+1) },
	} {
		t.Run(name, func(t *testing.T) {
			inputs := hiveFixture(t)
			change(inputs)
			if _, err := PublishHive(t.Context(), st, "p", "", inputs); err == nil {
				t.Fatal("accepted invalid Hive batch")
			}
		})
	}
	if _, err := PublishHive(t.Context(), st, "../other", "", hiveFixture(t)); err == nil {
		t.Fatal("invalid project accepted")
	}
	if files, err := os.ReadDir(st.Dir("p")); err != nil || len(files) > 0 {
		t.Fatal("partial projection written", err)
	}
}

func TestHiveBindingAndDomainIsolation(t *testing.T) {
	st, h := testService(t, "")
	other, _ := testService(t, "")
	ctx := t.Context()
	inputs := hiveFixture(t)
	if _, err := PublishHive(ctx, st, "p", "", inputs); err == nil {
		t.Fatal("no policy")
	}
	old := RegisterHiveAuthorizer(st, nil)
	closePolicy := RegisterHiveAuthorizer(st, func(_ context.Context, project string, table HiveTable, columns []string) error {
		if project != "p" || table.Partition["biz_date"] != "2026-01-02" {
			return errors.New("secret SQL")
		}
		table.Partition["biz_date"] = "mutate"
		columns[0] = "mutate"
		return nil
	})
	defer closePolicy()
	old()
	if _, err := PublishHive(ctx, other, "p", "", inputs); err == nil {
		t.Fatal("policy shared between stores")
	}
	if _, err := PublishHive(ctx, st, "other", "", inputs); err == nil || strings.Contains(err.Error(), "secret SQL") {
		t.Fatal("cross-project denial not isolated", err)
	}
	snap, err := PublishHive(ctx, st, "p", "", inputs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PublishHive(ctx, st, "p", "", inputs); !errors.Is(err, ErrStaleSnapshot) {
		t.Fatal("stale update", err)
	}
	var frozen Snapshot
	if err := st.Get(ctx, "p", "snapshot", snap.ID, &frozen); err != nil {
		t.Fatal(err)
	}
	if frozen.Tables[0].Hive.Path != inputs[0].Hive.Path || frozen.Tables[0].Hive.Grant != hiveGrant {
		t.Fatal("lost immutable binding")
	}
	if _, rows, err := Relation(ctx, st, "p", snap.ID, "events"); err != nil || !reflect.DeepEqual(rows, inputs[0].Rows) {
		t.Fatal("ordered values changed", err)
	}
	var local plan
	fileUpload(t, h, []byte("user_id,a,b\n1,1,1\n2,0,1\n3,1,1\n4,0,1\n5,1,1\n"), "users.csv", "", snap.ID, "replace", 201, &local)
	if len(local.Snapshot.Tables) != 1 || hasHive(local.Snapshot) || local.Snapshot.ParentID != snap.ID {
		t.Fatal("mixed projections")
	}
	post(t, h, "snapshots", map[string]string{"plan_id": local.ID, "digest": local.Digest}, 201, nil)
	var v FeatureVersion
	post(t, h, "feature-versions", Recipe{Name: "local", SnapshotID: local.Snapshot.ID, LabelKind: "binary", Label: "a", Threshold: 1, Nodes: []Node{{Name: "x", Column: "b", Op: "number"}}}, 201, &v)
	if _, err := InspectHive(ctx, st, "p", v.ID); err == nil {
		t.Fatal("local version accepted for Hive")
	}
	v.Hive = true
	if err := st.Put(ctx, "p", "feature_version", v.ID, v); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectHive(ctx, st, "p", v.ID); err == nil {
		t.Fatal("forged version accepted")
	}
	bad := frozen
	bad.Tables = append(bad.Tables, local.Snapshot.Tables...)
	if _, _, err := commitSnapshot(ctx, st, "p", bad); err == nil {
		t.Fatal("mixed-domain snapshot accepted")
	}
	next, err := PublishHive(ctx, st, "p", local.Snapshot.ID, inputs)
	if err != nil || len(next.Tables) != 3 {
		t.Fatal("local values retained on Hive switch", err)
	}
	artifact := filepath.Join(st.Dir("p"), "relation-"+frozen.Tables[0].Digest+".json")
	if err := os.WriteFile(artifact, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Relation(ctx, st, "p", snap.ID, "events"); err == nil {
		t.Fatal("corrupted table read")
	}
	closePolicy()
	if _, _, err := Relation(ctx, st, "p", snap.ID, "items"); err == nil {
		t.Fatal("stale grant after unregister")
	}
}
