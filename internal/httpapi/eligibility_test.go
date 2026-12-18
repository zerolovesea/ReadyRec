package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"readyrec/internal/source"
)

func TestProfileAndFailedInput(t *testing.T) {
	f := newFlow(t)
	imp := f.upload(related(t, "items.csv"), 201)
	request := object{"mode": "profile", "inputs": []object{{"name": "items", "import_id": imp}}}
	id := f.call("prepareDataset", "", "profile", request, 202)["dataset_id"].(string)
	f.poll("getDataset", id, "ready")
	f.call("createBuild", "", "profile-b", json.RawMessage(strings.ReplaceAll(related(t, "build.json"), "ds_items", id)), 422)
	imp = f.upload(related(t, "items.csv")+"001,重复,户外,是,g5\n", 201)
	body := json.RawMessage(strings.ReplaceAll(related(t, "dataset.json"), "imp_items", imp))
	id = f.call("prepareDataset", "", "dupes", body, 202)["dataset_id"].(string)
	failed := f.poll("getDataset", id, "failed")
	if failed["error"] == nil || f.call("getWorkspace", "", "", nil, 200)["latest_materialized_id"] != nil {
		t.Fatal("failed inputs cannot become materialized versions")
	}
}

func TestSubjectWithdrawal(t *testing.T) {
	f := newFlow(t)
	recipe := func() object {
		plan := multiConfig(t, "multi_table/dataset.json")
		for _, v := range plan["inputs"].([]any) {
			in := v.(object)
			in["import_id"] = f.upload(string(multiAsset(t, "multi_table/"+in["name"].(string)+".csv")), 201)
		}
		return plan
	}
	build := func(spec object, key string) object {
		data := multiAwait(t, f.handler, "dataset", "d-"+key, spec)
		request := multiConfig(t, "multi_table/scenes.json")
		request["dataset_id"] = data["dataset_id"]
		return multiAwait(t, f.handler, "build", "b-"+key, request)
	}
	first := build(recipe(), "first")
	f.call("changeLive", "", "", publishBody(first, 0), 200)
	check := func(id string, count int) {
		t.Helper()
		reply := f.call("recommend", "", "", object{"subject_id": id}, 200)
		if len(reply["items"].([]any)) != count {
			t.Fatal(id, reply)
		}
	}
	check("001", 3)
	for i, block := range []bool{true, false} {
		f.call("setBlocked", "", "", object{"scope": "subject", "subject_id": "001", "blocked": block, "expected_generation": i + 1}, 200)
		f.close()
		f.open()
		check("001", 0)
		check("1", 2)
		check("unknown", 0)
	}
	stale := f.call("prepareDataset", "", "stale", recipe(), 202)
	f.poll("getDataset", stale["dataset_id"].(string), "failed")
	f.now.Add(time.Minute.Microseconds())
	fresh := recipe()
	fresh["observed_at"] = "2026-12-15T02:00:30Z"
	second := build(fresh, "fresh")
	f.call("changeLive", "", "", publishBody(second, 3), 200)
	check("001", 3)
}

func TestSourceGrantChanged(t *testing.T) {
	// 同一封存批次通过挂载目录读取。重启更换授权范围后，旧确认不能继续使用。
	f := newFlow(t)
	root := t.TempDir()
	type row struct {
		ID       string `parquet:"id"`
		Title    string `parquet:"title"`
		Category string `parquet:"category"`
	}
	var buf bytes.Buffer
	if err := parquet.Write(&buf, []row{{"001", "山林徒步", "户外"}, {"002", "山林徒步指南", "户外"}}); err != nil {
		t.Fatal(err)
	}
	save := func(name, body string) string {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	save("items.parquet", buf.String())
	t.Setenv("RR_SOURCE_FROZEN_FILE", save("secret.json", fmt.Sprintf(`{"roots":{"data":%q},"manifests":{"one":[{"path":"items.parquet","rows":2,"sha256":"%x"}]}}`, root, sha256.Sum256(buf.Bytes()))))
	config := save("source.yaml", `sources:
  lake:
    driver: hdfs
    connection_ref: frozen
    relations:
      items: {root_ref: data, format: parquet, columns: [id,title,category]}
batches:
  frozen:
    observed_at: "2026-12-15T01:00:00Z"
    valid_until: "2026-12-24T00:00:00Z"
    sources:
      lake.items: {manifest_ref: one, rows: 2}
`)
	registry, err := source.OpenRegistry(t.Context(), config, func() time.Time { return time.UnixMicro(f.now.Load()) })
	if err != nil {
		t.Fatal(err)
	}
	f.close()
	f.openWithSources(registry)
	recipe := multiConfig(t, "related/dataset.json")
	recipe["inputs"] = []object{{"name": "items", "source_id": "lake", "relation": "items", "batch_id": "frozen", "columns": []string{"id", "title", "category"}}}
	recipe["outputs"].(object)["catalog"].(object)["mapping"] = object{"item_id": "id", "title": "title", "category_id": "category", "availability": object{"all_public": true}}
	data := multiAwait(t, f.handler, "dataset", "dataset", recipe)
	request := multiConfig(t, "related/build.json")
	request["dataset_id"] = data["dataset_id"]
	b := multiAwait(t, f.handler, "build", "build", request)
	f.call("changeLive", "", "", publishBody(b, 0), 200)
	query := object{"seed_item_id": "001"}
	f.close()
	f.openWithSources(registry)
	checkItems(t, f.call("recommend", "", "", query, 200), "002")
	f.close()
	f.open()
	f.call("recommend", "", "", query, 503)
	f.call("prepareDataset", "", "dataset", recipe, 403)
	l := f.call("getWorkspace", "", "", nil, 200)["live"].(object)
	if l["enabled"] != false || l["generation"] != float64(2) {
		t.Fatal(l)
	}
	f.close()
	f.openWithSources(registry)
	f.call("recommend", "", "", query, 503)
	f.call("changeLive", "", "", object{"action": "resume", "expected_generation": 2}, 404)
}

// TestWarehouseRecipe 由本机 JDBC 脚本提供隔离的 HiveServer2 兼容实例。
// 逐个种子核对数仓与原始 CSV 两条路径的物品、名次和理由。
func TestWarehouseRecipe(t *testing.T) {
	url := os.Getenv("RR_TEST_JDBC")
	if url == "" {
		t.Skip("请用 scripts/check_jdbc.sh 启动隔离实例")
	}
	f := newFlow(t)
	root := t.TempDir()
	write := func(name string, body []byte) string {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	type item struct {
		ID       string `parquet:"item_id"`
		Category string `parquet:"category_id"`
		Active   string `parquet:"active"`
	}
	var items []item
	records, err := csv.NewReader(bytes.NewReader(multiAsset(t, "next_item/catalog.csv"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range records[1:] {
		items = append(items, item{v[0], v[1], "Y"})
	}
	var buf bytes.Buffer
	if err := parquet.Write(&buf, items); err != nil {
		t.Fatal(err)
	}
	write("items.parquet", buf.Bytes())
	content := fmt.Sprintf(`{"roots":{"published_tracks":%q},"manifests":{"tracks_14_v1":[{"path":"items.parquet","rows":16,"sha256":"%x"}]}}`, root, sha256.Sum256(buf.Bytes()))
	t.Setenv("RR_SOURCE_LAKE_READER_FILE", write("lake.json", []byte(content)))
	private := write("hs2.json", []byte(fmt.Sprintf(`{"java":%q,"classpath":%q,"url":%q,"user":"probe"}`, os.Getenv("RR_TEST_JAVA"), os.Getenv("RR_TEST_CLASSPATH"), url)))
	t.Setenv("RR_SOURCE_HS2_READER_FILE", private)
	t.Setenv("RR_SOURCE_YARN_GATEWAY_FILE", private)
	yaml, _, _ := strings.Cut(string(multiAsset(t, "warehouse/connectors.yaml")), "\nsinks:")
	yaml = strings.Replace(yaml, "    observed_at:", "    valid_until: \"2026-12-23T00:00:00Z\"\n    observed_at:", 1)
	config := write("sources.yaml", []byte(yaml))
	registry, err := source.OpenRegistry(t.Context(), config, func() time.Time { return time.UnixMicro(f.now.Load()) })
	if err != nil {
		t.Fatal(err)
	}
	f.close()
	f.openWithSources(registry)
	data := multiAwait(t, f.handler, "dataset", "warehouse-d", multiConfig(t, "warehouse/dataset.json"))
	plan := multiConfig(t, "warehouse/build.json")
	plan["dataset_id"] = data["dataset_id"]
	b := multiAwait(t, f.handler, "build", "warehouse-b", plan)
	flat := multiNextRequest(t, f.handler)
	flat["strategy"] = plan["strategy"]
	other := multiAwait(t, f.handler, "build", "local-b", flat)
	for _, item := range items {
		preview := func(build object) string {
			reply := f.call("previewBuild", "", "", object{"build_id": build["build_id"], "query": object{"seed_item_id": item.ID, "top_k": 3}}, 200)
			raw, err := json.Marshal(reply["result"].(object)["items"])
			if err != nil {
				t.Fatal(err)
			}
			return string(raw)
		}
		if got, want := preview(b), preview(other); got != want {
			t.Fatalf("%s %s != %s", item.ID, got, want)
		}
	}
}
