package source

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
)

func TestSealedParquet(t *testing.T) {
	root := t.TempDir()
	var b bytes.Buffer
	type item struct {
		ID    string `parquet:"item_id"`
		State string `parquet:"active"`
	}
	if err := parquet.Write(&b, []item{{"001", "Y"}, {"1", "N"}}); err != nil {
		t.Fatal(err)
	}
	put := func(name, contents string) string {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	put("tracks.parquet", b.String())
	cfg := fmt.Sprintf(`{"roots":{"published":%q},"manifests":{"first":[{"path":"tracks.parquet","rows":2,"sha256":"%x"}]}}`, root, sha256.Sum256(b.Bytes()))
	t.Setenv("RR_SOURCE_LAKE_FILE", put("private.json", cfg))
	file := put("sources.yaml", `sources:
  lake:
    driver: hdfs
    connection_ref: lake
    relations:
      tracks: {root_ref: published, format: parquet, columns: [item_id, active]}
batches:
  b1:
    observed_at: "2026-12-15T00:00:00Z"
    valid_until: "2026-12-19T00:00:00Z"
    sources:
      lake.tracks: {manifest_ref: first, rows: 2}
`)
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	r, err := OpenRegistry(t.Context(), file, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	in := Input{Name: "movies", SourceID: "lake", Relation: "tracks", Columns: []string{"active", "item_id"}}
	if err = r.CheckBatch(in); err == nil {
		t.Fatal("missing batch")
	}
	in.BatchID = "b1"
	tables, err := r.Read(t.Context(), []Input{in})
	if err != nil {
		t.Fatal(err)
	}
	if tables["movies"].Rows[0].Values[1].Value != "001" {
		t.Fatal("text key")
	}
	put("tracks.parquet", b.String()+"x")
	if _, err = r.Read(t.Context(), []Input{in}); err == nil {
		t.Fatal("file drift")
	}
	now = now.Add(5 * 24 * time.Hour)
	if err = r.CheckBatch(in); err == nil {
		t.Fatal("expired batch")
	}
}

// TestWarehouseProjection 由 scripts/check_jdbc.sh 在隔离的 Thrift Server 上执行。
func TestWarehouseProjection(t *testing.T) {
	url := os.Getenv("RR_TEST_JDBC")
	if url == "" {
		t.Skip("请用 scripts/check_jdbc.sh 启动隔离实例")
	}
	dir := t.TempDir()
	private := filepath.Join(dir, "private.json")
	body := fmt.Sprintf(`{"java":%q,"classpath":%q,"url":%q,"user":"probe"}`, os.Getenv("RR_TEST_JAVA"), os.Getenv("RR_TEST_CLASSPATH"), url)
	if err := os.WriteFile(private, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RR_SOURCE_HS2_FILE", private)
	file := filepath.Join(dir, "sources.yaml")
	if err := os.WriteFile(file, []byte(`sources:
  warehouse:
    driver: hive
    connection_ref: hs2
    relations:
      plays: {view: default.test_items, partition: dt, columns: [item_id, active]}
  compute:
    driver: spark_sql
    connection_ref: hs2
    relations:
      plays: {template: plays_v1, source: warehouse.plays, columns: [item_id]}
batches:
  b1:
    observed_at: "2026-12-15T00:00:00Z"
    valid_until: "2026-12-19T00:00:00Z"
    sources:
      warehouse.plays: {dt: "20261214", revision: 1, rows: 1}
`), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := OpenRegistry(t.Context(), file, func() time.Time {
		return time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Allowed("compute", "plays", []string{"active"}) {
		t.Fatal("template projection widened")
	}
	for _, driver := range []string{"warehouse", "compute"} {
		in := Input{Name: "items", BatchID: "b1", SourceID: driver, Relation: "plays", Columns: []string{"item_id"}}
		tables, err := r.Read(t.Context(), []Input{in})
		if err != nil {
			t.Fatal(driver, err)
		}
		if got := tables["items"].Rows; len(got) != 1 || got[0].Values[0].Value != "001" {
			t.Fatalf("%s: wrong key", driver)
		}
	}
}
