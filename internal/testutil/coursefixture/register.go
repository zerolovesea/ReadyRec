// Package coursefixture 为服务与 HTTP 验收生成隔离的历史测试批次。
package coursefixture

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"readyrec/internal/dataset/history"
	"readyrec/internal/source/local"
	"strings"
	"testing"
)

// Register 仅在隔离测试中构造带版本、水位和可知时间的合成源。
func Register(t *testing.T, demo string, d *history.Prepare) string {
	t.Helper()
	dir := t.TempDir()
	d.Source.Batch = "historical-test"
	d.Source.Evidence = "historical"
	d.Source.Roles["interactions"]["available_at"] = "arrival"
	d.Source.Roles["subject_history"] = map[string]string{"table": "user_versions", "subject": "user_id", "start": "start", "stop": "stop", "known": "known", "revision": "rev", "tags": "interest_tags"}
	d.Source.Roles["catalog_history"] = map[string]string{"table": "item_versions", "item": "course_id", "start": "start", "stop": "stop", "known": "known", "revision": "rev", "tags": "tags", "state": "status", "group": "category"}
	b := local.Batch{Source: d.Source, Scenes: []string{"home"}, Budget: d.Execution.Budget, Files: map[string]local.File{}}
	for role := range d.Source.Roles {
		base := role
		if role == "subject_history" {
			base = "subjects"
		}
		if role == "catalog_history" {
			base = "catalog"
		}
		raw, err := os.ReadFile(filepath.Join(demo, d.Source.Roles[base]["table"]+".csv"))
		if err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(strings.NewReader(string(raw))).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		if base != role {
			rows[0] = append(rows[0], "start", "stop", "known", "rev")
			for i := 1; i < len(rows); i++ {
				rows[i] = append(rows[i], "2025-01-01T00:00:00Z", "", "2025-01-01T00:00:00Z", "1")
			}
		}
		if role == "interactions" {
			rows[0] = append(rows[0], "arrival")
			for i := 1; i < len(rows); i++ {
				rows[i] = append(rows[i], rows[i][4])
			}
		}
		var data strings.Builder
		if err := csv.NewWriter(&data).WriteAll(rows); err != nil {
			t.Fatal(err)
		}
		file := role + ".csv"
		body := []byte(data.String())
		if err := os.WriteFile(filepath.Join(dir, file), body, 0600); err != nil {
			t.Fatal(err)
		}
		b.Files[role] = local.File{Path: file, SHA: fmt.Sprintf("%x", sha256.Sum256(body)), Start: d.Source.At.AddDate(0, 0, -120), Complete: d.Source.At, Received: d.Source.At}
	}
	path := filepath.Join(dir, "config.json")
	raw, err := json.Marshal(map[string]any{"batches": []local.Batch{b}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
