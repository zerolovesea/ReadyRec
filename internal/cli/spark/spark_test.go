package spark

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"readyrec/internal/cli"
	"readyrec/internal/store"
	"readyrec/internal/warehouse"
)

// TestSealCommand 每一步重新打开账本。用本地脚本代替提交节点上的两个外部程序。
func TestSealCommand(t *testing.T) {
	dir, ledger := t.TempDir(), t.TempDir()
	write := func(name string, data []byte, perm os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, perm); err != nil {
			t.Fatal(err)
		}
		return path
	}
	save := func(name string, obj any) string {
		t.Helper()
		raw, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		write(name, raw, 0600)
		return fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	deadline := time.Now().UTC().AddDate(2, 0, 0)
	cfg := warehouse.Config{
		Root: dir, Queue: "trial", Grant: "grant", Feature: "feature", FullScope: "scope", Expires: deadline,
		Jar:     filepath.Join(dir, "code"),
		Submit:  write("submit", []byte("#!/bin/sh\necho application_1234_01\n"), 0700),
		Gateway: write("gateway", []byte("#!/bin/sh\n[ \"$1:$2:$3\" = lookup:a:application_1234_01 ] || exit 1\necho '{\"attempt_id\":\"a\",\"remote_id\":\"application_1234_01\",\"state\":\"succeeded\"}'\n"), 0700),
	}
	save("config", cfg)
	spec := map[string]any{
		"format": 1, "attempt_id": "a", "owner": "build", "owner_id": "b", "phase": "predict", "goal": "next_unseen_study",
		"mode": "experiment", "scope": "full", "as_of": time.Now().UTC().Truncate(time.Second), "bucket_count": 1, "buckets": "all", "output_ref": "out",
		"plan_ref": "plan", "input_ref": "input", "model_ref": "model", "budget_ref": "budget",
		"plan_digest":   save("plan", map[string]string{"grant_ref": cfg.Grant, "feature_ref": cfg.Feature, "scope_ref": cfg.FullScope}),
		"budget_digest": save("budget", map[string]int{"max_buckets": 1, "max_rows": 1}),
	}
	for _, key := range []string{"grant", "scope", "input", "model", "feature", "code"} {
		spec[key+"_digest"] = save(key, map[string]string{"role": key})
	}
	save("job", spec)
	common := []string{"-config", filepath.Join(dir, "config"), "-data", ledger}
	run := func(op string, args ...string) ([]byte, error) {
		var out bytes.Buffer
		err := execute(t.Context(), cli.New("spark", &out, io.Discard), append(append([]string{op}, common...), args...))
		return out.Bytes(), err
	}
	data, err := run("submit", "-job", filepath.Join(dir, "job"))
	var a warehouse.Attempt
	if err != nil || json.Unmarshal(data, &a) != nil || a.State != "submitted" {
		t.Fatal(err, string(data))
	}
	if _, err := run("seal", "-attempts", "a"); !errors.Is(err, warehouse.ErrReconcile) {
		t.Fatal("premature seal", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "out"), 0700); err != nil {
		t.Fatal(err)
	}
	var roles []warehouse.Part
	for _, role := range []string{"candidates", "coverage", "results"} {
		hash := save("out/"+role, []string{})
		roles = append(roles, warehouse.Part{Role: role, Path: role, Digest: hash})
	}
	save("out/stats", map[string]int{})
	save("out/result.json", map[string]any{
		"format": 1, "attempt_id": "a", "phase": "predict", "fingerprint": a.Fingerprint, "roles": roles, "counts": map[string]int{}, "metrics_ref": "stats",
	})
	if _, err := run("poll", "-attempt", "a"); err != nil {
		t.Fatal(err)
	}
	data, err = run("seal", "-attempts", "a")
	var report warehouse.SealReport
	if err != nil || json.Unmarshal(data, &report) != nil || report.Buckets != 1 || report.Fingerprint != a.Fingerprint {
		t.Fatal(err, string(data))
	}
	manifest, err := os.ReadFile(filepath.Join(ledger, report.Manifest))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(manifest)) != report.Digest {
		t.Fatal(err, string(data))
	}
	if err := os.WriteFile(filepath.Join(ledger, "engine"), []byte("spark"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"publish", "rollback", "resume", "disable", "approve", "revoke", "seal"} {
		if _, err := run(op, "-attempt", "a"); !errors.Is(err, store.ErrConflict) {
			t.Fatal("控制台工作区接受了离线变更", op, err)
		}
	}
	if _, err := run("result", "-attempt", "a"); err != nil {
		t.Fatal("控制台离线对账失败", err)
	}
}

func TestPreviewInput(t *testing.T) {
	for _, s := range []string{"user", "user\n", "user\r\n"} {
		if id, err := subjectFromInput(bytes.NewBufferString(s)); err != nil || id != "user" {
			t.Fatal("invalid single key")
		}
	}
	for _, s := range []string{"", "user\nuser", "user\n\n", string(bytes.Repeat([]byte{'a'}, 515))} {
		if _, err := subjectFromInput(bytes.NewBufferString(s)); err == nil {
			t.Fatal("accepted invalid preview input")
		}
	}
	var out bytes.Buffer
	for _, args := range [][]string{
		{"preview", "-attempt", "a", "-top-k", "2", "-subject", "raw"},
		{"preview", "-attempt", "a", "-top-k", "2", "raw"},
		{"preview", "-attempt", "a", "-top-k", "21"},
	} {
		if err := execute(t.Context(), cli.New("spark", &out, &out), args); err == nil || out.Len() > 0 {
			t.Fatal("command accepted unsafe arguments")
		}
	}
}
