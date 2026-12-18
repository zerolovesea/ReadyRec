package httpapi

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"readyrec/internal/app"
	"readyrec/internal/sink"
	"readyrec/internal/store"
)

// 目标签收后丢失应答。配置漂移不能向新地址查询旧交付，恢复原配置后只能补回执。
func TestMultiReceiptRecovery(t *testing.T) {
	var sent, checks atomic.Int32
	var visible atomic.Bool
	var manifests sync.Map
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("Idempotency-Key")
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("token mismatch")
		}
		if r.Method == "POST" {
			if r.URL.Path != "/daily" {
				t.Error("changed path")
			}
			sent.Add(1)
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Error(err)
					return
				}
				if part.FileName() == "manifest.json" {
					var batch sink.Batch
					if err = json.NewDecoder(part).Decode(&batch); err != nil {
						t.Error(err)
						return
					}
					if batch.ID != id || len(batch.ConfigHash) != 64 || batch.CatalogID != batch.Spec.Build || batch.Digest != r.Header.Get("X-ReadyRec-Digest") {
						t.Error("invalid manifest")
					}
					manifests.Store(id, batch)
				} else {
					io.Copy(io.Discard, part)
				}
			}
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		checks.Add(1)
		if r.Method != "GET" || r.URL.Path != "/daily/"+id {
			t.Error("changed receipt endpoint")
		}
		if !visible.Load() {
			w.WriteHeader(202)
			return
		}
		entry, ok := manifests.Load(id)
		if !ok {
			t.Error("unknown delivery")
			return
		}
		b := entry.(sink.Batch)
		json.NewEncoder(w).Encode(multiObject{"delivery_id": id, "row_count": b.Rows, "digest": b.Digest, "status": "committed", "receipt": "ack_1"})
	}))
	defer receiver.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: receiver.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "http.json")
	raw, err := json.Marshal(multiObject{"origin": receiver.URL, "bearer": "test", "ca_file": ca})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(secret, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RR_SINK_MOCK_FILE", secret)
	db, err := store.Open(filepath.Join(dir, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	open := func(path string) (http.Handler, func()) {
		t.Helper()
		cfg := filepath.Join(dir, "targets.yaml")
		registration := fmt.Sprintf("sinks:\n  partner:\n    driver: http_upload\n    path: %s\n    connection_ref: mock\n    by: [item, subject]\n    scenes: [default]\n    modes: [append]\n    max_k: 4\n", path)
		if err := os.WriteFile(cfg, []byte(registration), 0600); err != nil {
			t.Fatal(err)
		}
		registry, err := sink.OpenRegistry(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		service, err := app.New(t.Context(), db, app.Config{Sinks: registry})
		if err != nil {
			t.Fatal(err)
		}
		handler, err := New(service, Tokens{Admin: "admin"})
		if err != nil {
			service.Close()
			t.Fatal(err)
		}
		return handler, service.Close
	}
	h, closeFirst := open("/daily")
	defer closeFirst()
	data := multiConfig(t, "related/dataset.json")
	now := time.Now().UTC()
	data["observed_at"] = now.Add(-time.Minute)
	data["valid_until"] = now.Add(time.Hour)
	data["inputs"].([]any)[0].(multiObject)["import_id"] = multiUpload(t, h, "table", "related/items.csv")
	prepared := multiAwait(t, h, "dataset", "delivery-data", data)
	request := multiConfig(t, "related/build.json")
	request["dataset_id"] = prepared["dataset_id"]
	build := multiAwait(t, h, "build", "delivery-build", request)
	live := multiCall(t, h, "PUT", "live", "", multiObject{"action": "publish", "build_id": build["build_id"], "expected_generation": 0, "confirmed_catalog_digest": build["report"].(multiObject)["catalog_digest"]}, 200)
	payload := multiObject{"sink_id": "partner", "mode": "append", "by": "item", "scene": "default", "business_date": now.Format(time.DateOnly), "build_id": build["build_id"], "expected_generation": live["generation"], "top_k": 5}
	multiCall(t, h, "POST", "deliveries", "too-many", payload, 403)
	payload["top_k"] = 3
	id := multiCall(t, h, "POST", "deliveries", "daily-1", payload, 202)["delivery_id"].(string)
	path := "deliveries/" + id
	deadline := time.Now().Add(5 * time.Second)
	for {
		status := multiCall(t, h, "GET", path, "", nil, 200)["status"]
		if status == "unknown" {
			break
		}
		if status == "failed" || time.Now().After(deadline) {
			t.Fatalf("expected unknown, got %v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	multiCall(t, h, "POST", "deliveries", "daily-2", payload, 409)
	closeFirst()
	before := checks.Load()
	visible.Store(true)
	h, closeDrifted := open("/different")
	defer closeDrifted()
	if got := multiCall(t, h, "GET", path, "", nil, 200); got["status"] != "unknown" || checks.Load() != before {
		t.Fatal("configuration drift resolved a different target")
	}
	multiCall(t, h, "POST", "deliveries", "daily-1", payload, 409)
	closeDrifted()
	h, closeRestored := open("/daily")
	defer closeRestored()
	if got := multiCall(t, h, "GET", path, "", nil, 200); got["status"] != "committed" || got["receipt"] != "ack_1" {
		t.Fatalf("receipt not recovered: %v", got)
	}
	if replay := multiCall(t, h, "POST", "deliveries", "daily-1", payload, 202); replay["delivery_id"] != id || sent.Load() != 1 {
		t.Fatal("delivery retransmitted")
	}
}
