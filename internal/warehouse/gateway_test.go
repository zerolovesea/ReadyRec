package warehouse

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// 变更引用后重算摘要。仅凭摘要匹配不能让 Go 和 JVM 对同一授权作出不同解释。
func TestProductionExactFieldNames(t *testing.T) {
	c, g, base := harness(t)
	spec := stage(productionSpec(t, c, base), "prepare", "exact-fields")
	job, err := ParseJob(encoded(t, spec))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.authorize(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ key, ref, before, after string }{
		{"grant", c.Config.Grant, `"purpose":"public_replay"`, `"purpose":"public_replay","Purpose":"recommendation"`},
		{"grant", c.Config.Grant, `"purpose"`, `"purpo\u017fe"`},
		{"grant", c.Config.Grant, `"purpose":"public_replay"`, `"purpose":"public_replay","purpose":"recommendation"`},
		{"scope", c.Config.FullScope, `"rows"`, `"Rows"`},
		{"plan", job.refs["plan"], `"training_cutoff"`, `"Training_Cutoff"`},
		{"budget", job.refs["budget"], `"max_buckets"`, `"MAX_BUCKETS"`},
		{"input", job.refs["input"], `"sha256"`, `"SHA256"`},
		{"input", job.refs["input"], `"received_at"`, `"Received_at"`},
	} {
		t.Run(test.key+"-"+test.after, func(t *testing.T) {
			path := filepath.Join(c.Config.Root, test.ref)
			old := readBytes(t, path)
			bad := bytes.Replace(old, []byte(test.before), []byte(test.after), 1)
			if bytes.Equal(bad, old) {
				t.Fatal("替换目标不存在")
			}
			write(t, path, bad)
			defer write(t, path, old)
			spec[test.key+"_digest"] = digest(bad)
			_, err := c.Submit(t.Context(), encoded(t, spec))
			spec[test.key+"_digest"] = digest(old)
			if !errors.Is(err, invalidEvidence) || g.launches != 0 {
				t.Fatal("歧义证据未在注册前拒绝", err)
			}
		})
	}
	model := parentRef{Attempt: "a", Envelope: "e", Output: "out", Digest: "d", Fingerprint: "f", Approval: "approved", Approved: "d"}
	data := encoded(t, model)
	job.refs["model"] = "approved"
	for _, raw := range [][]byte{data, bytes.Replace(data, []byte(`"approval"`), []byte(`"Approval"`), 1)} {
		write(t, filepath.Join(c.Config.Root, "approved"), raw)
		job.hashes["model"] = digest(raw)
		err := c.document(t.Context(), job, "model", &parentRef{})
		if (err == nil) != bytes.Equal(data, raw) {
			t.Fatal("模型证明字段校验失败", err)
		}
	}
}

func TestOpenCommandsRejectsAmbiguousSite(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "site.json")
	for _, raw := range []string{
		`{"root":"a","root":"b"}`,
		`{"worker_root":"one","Worker_root":"two"}`,
		`{"worker_root":null}`,
		`{"root":"a","unexpected":0}`,
		`{"queue":"a"}{"queue":"b"}`,
	} {
		write(t, cfg, []byte(raw))
		if _, err := OpenCommands(cfg); !errors.Is(err, invalidConfig) {
			t.Fatal("接受了歧义配置", raw, err)
		}
	}
}

func TestCommandsBindSiteAndEnvelope(t *testing.T) {
	c, _, base := harness(t)
	ctx := t.Context()
	raw := encoded(t, base)
	job, err := ParseJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	config := filepath.Join(dir, "site.json")
	program := filepath.Join(dir, "fake-gateway")
	write(t, program, []byte(`#!/bin/sh
set -eu
[ "$RR_SPARK_CONFIG" = "$TEST_CONFIG" ]
[ "$RR_SPARK_CONFIG_SHA256" = "$TEST_CONFIG_DIGEST" ]
[ "$RR_SPARK_JOB_SHA256" = "$TEST_JOB_DIGEST" ]
[ "$RR_FETCH_BYTES" = "8192" ]
[ -z "${RR_ADMIN_TOKEN+x}${RR_SINK_REPLAY_FILE+x}${RR_SUBJECT_EXPORT+x}" ]
echo "$1" >> "$TEST_LOG"
case "$1" in
--master) echo application_1234_56 ;;
lookup) printf '{"attempt_id":"%s","remote_id":"application_1234_56","state":"running"}\n' "$2" ;;
kill) exit 0 ;;
*) exit 1 ;;
esac
`))
	if err := os.Chmod(program, 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "calls")
	c.Config.Submit, c.Config.Gateway, c.Config.WorkerRoot = program, program, "private-a"
	data := encoded(t, c.Config)
	write(t, config, data)
	t.Setenv("TEST_LOG", log)
	t.Setenv("TEST_CONFIG", config)
	t.Setenv("TEST_CONFIG_DIGEST", digest(data))
	t.Setenv("TEST_JOB_DIGEST", job.EnvelopeDigest)
	t.Setenv("RR_SPARK_CONFIG", "/wrong/config.json")
	t.Setenv("RR_ADMIN_TOKEN", "private")
	t.Setenv("RR_FETCH_BYTES", "8192")
	t.Setenv("RR_SINK_REPLAY_FILE", "private")
	t.Setenv("RR_SUBJECT_EXPORT", "true")
	t.Setenv("RR_SPARK_CONFIG_SHA256", "wrong")
	t.Setenv("RR_SPARK_JOB_SHA256", "wrong")
	open := func() Commands {
		g, err := OpenCommands(config)
		if err != nil {
			t.Fatal(err)
		}
		g.Ledger = c.Store.Dir
		return g
	}
	g := open()
	c.Gateway = g
	a, err := c.Submit(ctx, raw)
	if err != nil || a.State != "submitted" {
		t.Fatal(a, err)
	}
	if saved := readBytes(t, filepath.Join(c.Store.Dir, "spark-attempts", a.ID+".config")); string(saved) != digest(data) {
		t.Fatal("账本未冻结原始配置摘要")
	}
	if _, err := g.Lookup(ctx, a.ID, a.RemoteID); err != nil {
		t.Fatal(err)
	}
	if err := g.Kill(ctx, a.ID, a.RemoteID); err != nil {
		t.Fatal(err)
	}
	reject := func(g Commands) {
		t.Helper()
		if _, err := g.Lookup(ctx, a.ID, a.RemoteID); err == nil || g.Kill(ctx, a.ID, a.RemoteID) == nil {
			t.Fatal("允许在配置或封套改变后查询或停止应用")
		}
	}
	write(t, config, bytes.Replace(data, []byte("private-a"), []byte("private-b"), 1))
	reject(g)
	reject(open())
	write(t, config, data)
	write(t, filepath.Join(c.Config.Root, a.ID), []byte("{}"))
	reject(g)
	if string(readBytes(t, log)) != "--master\nlookup\nkill\n" {
		t.Fatal("错误请求已触达网关")
	}
}
