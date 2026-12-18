// Package warehouse 验证本地与 Spark 的有序结果是否一致。
package warehouse

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"readyrec/internal/dataset"
	"readyrec/internal/engine"
	"readyrec/internal/serving"
	"readyrec/internal/source"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMovieLens 在固定的 1,682 个种子上检查前五条。空键也必须进入摘要。
func TestMovieLens(t *testing.T) {
	path := os.Getenv("RR_TEST_CATALOG")
	if path == "" {
		t.Skip("由 scripts/check_public.sh 提供已校验的公开目录")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	table, err := source.Read(t.Context(), "csv", raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(table.Rows) != 1682 {
		t.Fatal("catalog coverage")
	}
	keys := make([]string, 0, 1682)
	for _, r := range table.Rows {
		keys = append(keys, r.Values[0].Value)
	}
	lines, err := recommend(t.Context(), table, keys)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(lines)
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(lines, ","))))
	t.Logf("seeds=%d rows=%d digest=%s", len(keys), len(lines), hash)
	if len(lines) != 8402 || hash != "3d3bbf04bab3b422b841859c8d74aa61874f7a4e345c27c7ad6a71f815d8b263" {
		t.Fatal("Spark and Go disagree")
	}
}

func recommend(ctx context.Context, table *dataset.Table, keys []string) ([]string, error) {
	recipe := json.RawMessage(`{"mode":"materialize","inputs":[{"name":"movies","import_id":"public"}],
 "outputs":{"catalog":{"from":"movies","mapping":{"item_id":"id","availability":{"all_public":true},
 "features":[{"key":"tags","column":"genres","kind":"tags","separator":"|"},{"key":"votes","column":"votes","kind":"number","unit":"ratings"}]}}},
 "observed_at":"2026-12-15T01:00:00Z","valid_until":"2026-12-22T01:00:00Z"}`)
	d, err := dataset.Materialize(ctx, recipe, map[string]*dataset.Table{"movies": table}, nil)
	if err != nil {
		return nil, err
	}
	strategy := json.RawMessage(`{"recall":[{"feature":"tags"}],"rank":[{"feature":"votes","mode":"higher","min":0,"max":600,"weight":1}],"merge":"priority","max_per_group":null}`)
	pools, err := engine.Build(ctx, d, strategy, nil, nil)
	if err != nil {
		return nil, err
	}
	view := serving.View{Enabled: true, Build: pools, Policy: d.Items, Catalog: d.Items, ObservedAt: d.ObservedAt, ValidUntil: d.ObservedAt.Add(time.Hour)}
	var lines []string
	for _, id := range keys {
		r, err := serving.Resolve(view, serving.Query{SeedItemID: id, TopK: 5}, d.ObservedAt)
		if err != nil {
			return nil, err
		}
		if len(r.Items) == 0 {
			lines = append(lines, id+":0:-")
		}
		for _, it := range r.Items {
			if it.ItemID == id || it.Reason != "SHARED_TAGS" {
				return nil, fmt.Errorf("unexpected result for %s", id)
			}
			lines = append(lines, fmt.Sprintf("%s:%d:%s", id, it.Rank, it.ItemID))
		}
	}
	return lines, nil
}

// TestWorkerEvidence 由 scripts/check_worker.py 提供一次性目录，使用真实 Go 验收器校验 JVM 文件。
func TestWorkerEvidence(t *testing.T) {
	root := os.Getenv("RR_WORKER_FIXTURE")
	if root == "" {
		t.Skip("需要三阶段 JVM 产物")
	}
	cfg := Config{Root: root}
	for _, stage := range []string{"prepare", "fit", "predict"} {
		raw, err := os.ReadFile(root + "/attempt_" + stage)
		if err != nil {
			t.Fatal(err)
		}
		job, err := ParseJob(raw)
		if err != nil {
			t.Fatal(stage, err)
		}
		if _, err = cfg.VerifyResult(t.Context(), job); err != nil {
			t.Fatal(stage, err)
		}
	}
}
