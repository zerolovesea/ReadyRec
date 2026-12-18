package spark

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"readyrec/internal/sink"
	"readyrec/internal/store"
	"readyrec/internal/warehouse"
)

// 仅测试服务重启边界，不创建提交命令或连接外部系统。
func testService(t *testing.T) *Service {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx, stop := context.WithCancel(t.Context())
	cfg := warehouse.Config{Root: t.TempDir(), Grant: "grant", Feature: "feature", FullScope: "scope"}
	profile := Profile{InputRef: "input", BudgetRef: "budget", PlanRef: "plan", Purpose: "recommendation", Date: "2026-01-02"}
	for _, name := range []string{"input", "budget", "plan", "grant", "feature", "scope"} {
		if err := os.WriteFile(filepath.Join(cfg.Root, name), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{db: db, profile: profile, ctx: ctx, stop: stop, binding: "current", until: time.Now().Add(time.Hour), now: time.Now,
		coord: &warehouse.Coordinator{Store: db, Config: cfg, Now: time.Now}}
	t.Cleanup(s.Close)
	if s.evidence, err = s.snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.restore(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCrashAfterDeliveryMarker(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j := job{ID: "delivery_" + strings.Repeat("a", 64), Kind: "delivery", Status: "staging", Binding: s.binding,
		SinkHash: "frozen", Spec: sink.Spec{Sink: "archive", By: "subject", Mode: "append", Build: "build", Generation: 3}}
	if err := s.save(j); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.db.Dir, "spark-deliveries")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	doc := sink.Batch{ID: j.ID, ConfigHash: j.SinkHash, Spec: j.Spec, Rows: 5, Digest: strings.Repeat("d", 64)}
	for _, ext := range []string{".intent", ".json"} {
		if err := os.WriteFile(filepath.Join(dir, j.ID+ext), []byte(encode(doc)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// 接收方可能已经提交。目标登记暂时不可用，既不能改号重交也不能重跑。
	if err := s.restore(ctx); err != nil {
		t.Fatal(err)
	}
	recovered, err := s.read(ctx, j.ID)
	if err != nil || recovered.Status != "unknown" || recovered.Rows != 5 || recovered.Digest != doc.Digest || s.pending(ctx) {
		t.Fatal(recovered, err)
	}
	other := j
	other.ID = "delivery_" + strings.Repeat("b", 64)
	if err := s.save(other); err == nil {
		t.Fatal("未决目标可被重复交付")
	}
	if err := s.save(job{ID: "d", Kind: "dataset", Status: "running", Binding: s.binding}); err != nil {
		t.Fatal(err)
	}
	doc.Spec.Generation++
	if err := os.WriteFile(filepath.Join(dir, j.ID+".json"), []byte(encode(doc)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.recoverDelivery(&recovered); err == nil {
		t.Fatal("接受了被替换的交付代次")
	}
}

func TestCancelledBeforeSubmitAndIdempotency(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j := job{ID: "build1", Kind: "build", Model: "m1", Dataset: "d1", Status: "running", Binding: s.binding}
	body := json.RawMessage(`{"top_k":20}`)
	err := s.db.Write(ctx, func(c *sql.Conn) error {
		if err := upsert(ctx, c, j); err != nil {
			return err
		}
		_, err := c.ExecContext(ctx, "INSERT INTO spark_api_keys VALUES('u','build','k',?,?)", hash(decode(body)), j.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Do(ctx, "cancelBuild", j.ID, "u", "", nil); err != nil {
		t.Fatal(err)
	}
	if err = s.restore(ctx); err != nil {
		t.Fatal(err)
	}
	s.workers.Wait()
	rec, err := s.Do(ctx, "createBuild", "", "u", "k", body)
	if err != nil {
		t.Fatal(err)
	}
	view := rec.(fields)
	if view["status"] != "cancelled" || view["build_id"] != "build1" || view["dataset_id"] != "d1" || view["model_id"] != "m1" {
		t.Fatal(view)
	}
	if _, err = s.Do(ctx, "createBuild", "", "u", "k", json.RawMessage(`{"top_k":1}`)); err == nil {
		t.Fatal("幂等键接受了不同请求")
	}
	var count int
	if err = s.db.Read.QueryRowContext(ctx, "SELECT count(*) FROM attempts").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	s.binding = "changed"
	if _, err = s.Do(ctx, "createBuild", "", "u", "k", body); err == nil {
		t.Fatal("跨授权重放")
	}
	if _, err = s.read(ctx, j.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("跨授权读取", err)
	}
}

func TestSnapshotDriftAndPendingDecision(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	s.live.Pending = &decision{"approve", "m1", "admin"}
	if err := s.put(ctx, s.live, nil); err != nil {
		t.Fatal(err)
	}
	s.binding = "another"
	s.profile.Date = "2026-01-03"
	if err := s.restore(ctx); err == nil {
		t.Fatal("新登记不能接管旧审批")
	}
	s.live.Pending = nil
	if err := s.put(ctx, s.live, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.restore(ctx); err != nil || s.live.Generation != 1 || s.live.Binding != "another" || s.live.Enabled {
		t.Fatal(s.live, err)
	}
	if err := os.WriteFile(filepath.Join(s.coord.Config.Root, s.coord.Config.Grant), []byte(`{"purpose":"public_replay"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if s.current(ctx) {
		t.Fatal("授权在启动后发生漂移")
	}
}
