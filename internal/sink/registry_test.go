package sink

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"readyrec/internal/source"
)

func delivery(t *testing.T, root, id string, generation int64, mode string, empty bool) Batch {
	t.Helper()
	b := Batch{ID: id, Spec: Spec{Sink: "daily", Mode: mode, By: "item", Scene: "detail", K: 3, Date: "2026-12-15", Build: "build", Generation: generation}, Until: time.Now().Add(time.Hour).UTC()}
	err := (Local{Root: root}).Stage(t.Context(), &b, func(emit Emit) error {
		if empty {
			if err := emit("001", nil, nil); err != nil {
				return err
			}
		} else if err := emit("001", []string{"a", "b"}, []string{"SAME_CATEGORY", "TITLE_SIMILAR"}); err != nil {
			return err
		}
		return emit("1", []string{"c"}, []string{"TITLE_SIMILAR"})
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testRegistry(t *testing.T, driver string, c credentials) *Registry {
	t.Helper()
	path := t.TempDir()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "secret.json")
	if err = os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RR_SINK_DEMO_FILE", file)
	location := "table_prefix: rr"
	if driver == "http_upload" {
		location = "path: /daily"
	}
	config := fmt.Sprintf("sinks:\n  daily:\n    driver: %s\n    connection_ref: demo\n    %s\n    by: [item]\n    scenes: [detail]\n    modes: [append, replace_partition, upsert]\n    max_k: 6\n", driver, location)
	file = filepath.Join(path, "sinks.yaml")
	if err = os.WriteFile(file, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	registry, err := OpenRegistry(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	if len(registry.ConfigHash("daily")) != 64 || len(registry.List()) != 1 || registry.Allowed(Spec{Sink: "local"}) {
		t.Fatal("invalid capabilities")
	}
	if err = os.WriteFile(file, []byte(strings.Replace(config, "daily:", "local:", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = OpenRegistry(t.Context(), file); err == nil {
		t.Fatal("local target override accepted")
	}
	return registry
}

func TestHTTPCommitAndLookup(t *testing.T) {
	root := t.TempDir()
	b := delivery(t, root, "delivery_test", 1, "append", false)
	var sent, checks atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") != b.ID || r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("X-ReadyRec-Digest") != b.Digest {
			t.Error("missing delivery headers")
		}
		switch r.Method {
		case "POST":
			if r.URL.Path != "/daily" || len(r.Header.Get("X-ReadyRec-Manifest-SHA256")) != 64 {
				t.Error("invalid endpoint")
			}
			sent.Add(1)
			stream, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			got := []string{}
			for {
				part, err := stream.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Error(err)
					return
				}
				got = append(got, part.FileName())
				if _, err = io.Copy(io.Discard, part); err != nil {
					t.Error(err)
					return
				}
			}
			if !slices.Equal(got, []string{"manifest.json", "coverage.csv", "result.csv"}) {
				t.Error(got)
			}
			w.WriteHeader(http.StatusAccepted)
		case "GET":
			if r.URL.Path != "/daily/"+b.ID {
				t.Error("invalid receipt endpoint")
			}
			n := checks.Add(1)
			digest := b.Digest
			if n == 3 {
				digest = strings.Repeat("0", 64)
			}
			json.NewEncoder(w).Encode(map[string]any{"delivery_id": b.ID, "row_count": b.Rows, "digest": digest, "status": "committed", "receipt": "ack_17"})
		default:
			t.Error(r.Method)
		}
	}))
	defer server.Close()
	registry := testRegistry(t, "http_upload", credentials{Origin: server.URL, Bearer: "test"})
	registry.targets["daily"].client.Transport = server.Client().Transport
	receipt, err := registry.Commit(t.Context(), root, b)
	if err != nil || receipt != "ack_17" {
		t.Fatal(receipt, err)
	}
	if ack, err := registry.Lookup(t.Context(), b); ack != receipt || err != nil {
		t.Fatal(ack, err)
	}
	if _, err = registry.Lookup(t.Context(), b); err == nil {
		t.Fatal("wrong digest accepted")
	}
	if err = os.WriteFile(filepath.Join(root, b.ID, "coverage.csv"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = registry.Commit(t.Context(), root, b); !errors.Is(err, ErrRejected) {
		t.Fatal("tampering accepted")
	}
	if sent.Load() != 1 || checks.Load() != 3 {
		t.Fatal("duplicate submission")
	}
}

// 只连接 test_sql.sh 当次新建的本机 Unix socket。测试通过接收库再按只读来源取回投影。
func TestSQLRoundTrip(t *testing.T) {
	socket := os.Getenv("RR_TEST_DB_SOCKET")
	driver := os.Getenv("RR_TEST_DB_DRIVER")
	if socket == "" || !filepath.IsAbs(socket) || !slices.Contains([]string{"postgres", "mysql"}, driver) {
		t.Skip("运行 bash internal/sink/test_sql.sh 使用隔离本机库")
	}
	dsn := "host=" + socket + " dbname=postgres user=rrtest sslmode=disable"
	if driver == "mysql" {
		dsn = "root@unix(" + socket + ")/readyrec?charset=utf8mb4"
	}
	registry := testRegistry(t, driver, credentials{DSN: dsn})
	root := t.TempDir()
	initial := delivery(t, root, "d_first", 1, "replace_partition", false)
	partial := delivery(t, root, "d_second", 2, "upsert", true)
	for _, b := range []Batch{initial, partial, initial} {
		receipt, err := registry.Commit(t.Context(), root, b)
		if err != nil || receipt != "ack-"+b.ID {
			t.Fatalf("commit %s: %v", b.ID, err)
		}
		if lookup, err := registry.Lookup(t.Context(), b); err != nil || lookup != receipt {
			t.Fatalf("lookup %s: %v", b.ID, err)
		}
	}
	old := delivery(t, root, "d_stale", 1, "replace_partition", false)
	if _, err := registry.Commit(t.Context(), root, old); !errors.Is(err, ErrRejected) {
		t.Fatal("stale generation accepted")
	}
	cfg := filepath.Join(root, "sources.yaml")
	if err := os.WriteFile(cfg, []byte("sources:\n  readback:\n    driver: "+driver+"\n    connection_ref: result\n    relations:\n      result: {view: rr_result, columns: [query_key, item_id, delivery_id]}\n      keys: {view: rr_keys, columns: [query_key, delivery_id]}\n      coverage: {view: rr_coverage, columns: [query_key, item_count, delivery_id]}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(root, "db.json")
	raw, err := json.Marshal(map[string]string{"dsn": dsn})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(secret, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RR_SOURCE_RESULT_FILE", secret)
	reader, err := source.OpenRegistry(t.Context(), cfg, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	inputs := []source.Input{}
	for _, relation := range reader.List() {
		name := relation["relation"].(string)
		inputs = append(inputs, source.Input{SourceID: "readback", Name: name, Relation: name, Columns: relation["columns"].([]string)})
	}
	tables, err := reader.Read(t.Context(), inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables["result"].Rows) != 4 || len(tables["keys"].Rows) != 2 || len(tables["coverage"].Rows) != 4 {
		t.Fatal("duplicate records")
	}
	for _, row := range tables["keys"].Rows {
		if row.Values[1].Value != partial.ID {
			t.Fatal("stale key")
		}
	}
	found := false
	for _, row := range tables["coverage"].Rows {
		if row.Values[0].Value == "001" && row.Values[1].Value == "0" && row.Values[2].Value == partial.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("missing empty key")
	}
}
