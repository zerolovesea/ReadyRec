package archive

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"readyrec/internal/studio/core"
)

func TestHiveSnapshotsUseOnlyProjectSummaries(t *testing.T) {
	ctx := t.Context()
	src, dest, out := graphSource(t)
	db, err := core.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	private := []byte("private-hive-row")
	d := checksum(private)
	path := "relation-" + d + ".json"
	must(os.WriteFile(filepath.Join(db.Dir("p_a"), path), private, 0600))
	must(db.Create(ctx, "p_a", "snapshot", "frozen", map[string]any{
		"tables": []map[string]any{{"source": "hive", "digest": d, "hive": map[string]string{"path": "private-path", "grant": "private-grant", "table": "private-table"}}},
	}))
	// Even without a feature version or spark job this raw snapshot is
	// sufficient to quarantine the project. Derived files need not exist.
	must(db.Create(ctx, "p_a", "report", "report", map[string]any{"rows": []string{"private-sample"}}))
	must(db.Create(ctx, "p_a", "run", "r1", map[string]any{"state": "succeeded", "name": "classification", "digest": d, "logs": []string{"private-label"}}))
	must(db.Create(ctx, "p_a", "release", "r2", map[string]any{"state": "published", "rows": 432, "data_digest": d, "prediction": "private-id"}))
	must(db.Create(ctx, "p_a", "delivery", "d1", map[string]any{"state": "complete", "digest": d, "path": "private-location"}))
	must(db.Create(ctx, "p_c", "feature_version", "f1", map[string]any{"name": "features", "hive": true, "rows": 10, "recipe": "private-recipe"}))
	must(db.Create(ctx, "p_c", "consumer", "e1", map[string]any{"secret": "private-event"}))
	public := []byte("public dataset")
	pd := checksum(public)
	other := "relation-" + pd + ".json"
	must(os.WriteFile(filepath.Join(db.Dir("p_b"), other), public, 0600))
	must(db.Create(ctx, "p_b", "snapshot", "frozen", map[string]any{"tables": []map[string]string{{"source": "csv", "digest": pd}}}))
	must(db.Close())
	hash, err := Transfer(ctx, "snapshot", src, dest, "")
	must(err)
	_, err = Transfer(ctx, "restore", dest, out, hash)
	must(err)
	for _, dir := range []string{dest, out} {
		if _, err = os.Stat(filepath.Join(dir, "artifacts", "p_a")); !os.IsNotExist(err) {
			t.Fatal("private artifacts retained", err)
		}
		names := []string{"studio.db"}
		if dir == dest {
			names = append(names, "manifest.json")
		}
		for _, name := range names {
			b, e := os.ReadFile(filepath.Join(dir, name))
			must(e)
			if bytes.Contains(b, []byte("private-")) || bytes.Contains(b, []byte(d)) {
				t.Fatal("private bytes in", name)
			}
		}
		b, e := os.ReadFile(filepath.Join(dir, "artifacts", "p_b", other))
		must(e)
		if !bytes.Equal(b, public) {
			t.Fatal("lost independent project")
		}
	}
	restored, err := core.Open(out)
	must(err)
	defer restored.Close()
	var run hiveSummary
	must(restored.Get(ctx, "p_a", "run", "r1", &run))
	if run.Name != "classification" || run.State != "succeeded" {
		t.Fatal(run)
	}
	must(restored.Get(ctx, "p_c", "feature_version", "f1", &run))
	if run.Name != "features" || run.Rows != 10 {
		t.Fatal(run)
	}
	if items, err := SparkEvidence(ctx, restored.DB, "p_a"); err != nil || len(items) != 1 {
		t.Fatal("lost spark evidence", err)
	}
	raw, err := os.ReadFile(filepath.Join(src, "artifacts", "p_a", path))
	must(err)
	if !bytes.Equal(raw, private) {
		t.Fatal("source changed")
	}
}

func TestHiveArchiveRejectsReintroducedRawInput(t *testing.T) {
	ctx := t.Context()
	db, err := core.Open(filepath.Join(t.TempDir(), "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, kind := range []string{"snapshot", "update_plan"} {
		m := map[string]any{"tables": []map[string]any{{"source": "hive", "hive": map[string]string{"path": "private-location"}}}}
		if kind == "update_plan" {
			m = map[string]any{"snapshot": m}
		}
		if err = db.Create(ctx, "p", kind, "s", m); err != nil {
			t.Fatal(err)
		}
		if checkHiveHistory(ctx, db.DB) == nil {
			t.Fatal("accepted unmarked input", kind)
		}
		if err = db.Delete(ctx, "p", kind, "s"); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Create(ctx, "p", "hive_history", "restricted", true); err != nil {
		t.Fatal(err)
	}
	if err = db.Create(ctx, "p", "run", "run", json.RawMessage(`{"id":"run","state":"succeeded","logs":["private-location"]}`)); err != nil {
		t.Fatal(err)
	}
	if checkHiveHistory(ctx, db.DB) == nil {
		t.Fatal("accepted raw logs in projected state")
	}
}
