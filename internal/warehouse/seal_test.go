package warehouse

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func complete(t *testing.T, c *Coordinator, g *fakeGateway, spec object, id string, buckets any) Job {
	t.Helper()
	spec = maps.Clone(spec)
	spec["attempt_id"], spec["output_ref"], spec["buckets"] = id, "out_"+id, buckets
	raw := encoded(t, spec)
	j, err := ParseJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	g.remote = Status{fmt.Sprintf("application_1234_%d", g.launches+1), "running"}
	if _, err := c.Submit(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	produce(t, c, j)
	g.remote.State = "succeeded"
	if a, err := c.Poll(t.Context(), j.AttemptID); err != nil || a.State != "succeeded" {
		t.Fatal(a, err)
	}
	return j
}

func readBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSealBucketRetries(t *testing.T) {
	c, g, spec := harness(t)
	spec["bucket_count"] = 3
	first := complete(t, c, g, spec, "first", []int{0, 2})
	for _, ids := range [][]string{nil, {"first"}, {"first", "first"}, {"a", "b", "c", "d"}} {
		if _, err := c.Seal(t.Context(), ids); !errors.Is(err, ErrCoverage) {
			t.Fatal("coverage", ids, err)
		}
	}
	if _, err := os.Stat(filepath.Join(c.Store.Dir, "spark-manifests")); !os.IsNotExist(err) {
		t.Fatal("partial manifest")
	}
	complete(t, c, g, spec, "retry", []int{1})
	complete(t, c, g, spec, "overlap", []int{0, 1})
	if _, err := c.Seal(t.Context(), []string{"first", "overlap"}); !errors.Is(err, ErrCoverage) {
		t.Fatal("overlap", err)
	}
	got, err := c.Seal(t.Context(), []string{"retry", "first"})
	if err != nil || got.Fingerprint != first.Fingerprint || got.Buckets != 3 || got.Attempts != 2 ||
		!maps.Equal(got.Rows, map[string]int64{"results": 1, "coverage": 1, "candidates": 1}) {
		t.Fatal(got, err)
	}
	path := filepath.Join(c.Store.Dir, got.Manifest)
	data := readBytes(t, path)
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 || digest(data) != got.Digest {
		t.Fatal("invalid manifest", err)
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	var header manifestHeader
	if len(lines) != 10 || json.Unmarshal(lines[0], &header) != nil || len(header.Attempts) != 2 ||
		header.Attempts[0].ID != first.AttemptID || header.Attempts[0].EnvelopeDigest != first.EnvelopeDigest ||
		header.OwnerID != first.OwnerID || header.Phase != first.Phase {
		t.Fatal("invalid header", header)
	}
	for i, line := range lines[1:] {
		var p bucketPart
		if json.Unmarshal(line, &p) != nil || p.Bucket != i/3 ||
			p.AttemptID != []string{"first", "retry", "first"}[i/3] ||
			p.Role != []string{"candidates", "coverage", "results"}[i%3] {
			t.Fatal("ordering", i, p)
		}
	}
	again, err := c.Seal(t.Context(), []string{"first", "retry"})
	if err != nil || !reflect.DeepEqual(got, again) || g.launches != 3 {
		t.Fatal("replay", again, err)
	}
	var enabled bool
	var generation int64
	if err := c.Store.Read.QueryRowContext(t.Context(), "SELECT enabled,generation FROM workspace").Scan(&enabled, &generation); err != nil || enabled || generation != 0 {
		t.Fatal("changed workspace", err)
	}
	write(t, path, []byte("conflict"))
	if _, err := c.Seal(t.Context(), []string{"first", "retry"}); !errors.Is(err, invalidEvidence) || string(readBytes(t, path)) != "conflict" {
		t.Fatal("manifest overwritten", err)
	}
}

func TestSealRejectsIncompatibleRetries(t *testing.T) {
	c, g, spec := harness(t)
	spec["bucket_count"] = 2
	complete(t, c, g, spec, "first", []int{0})
	write(t, filepath.Join(c.Config.Root, "alias"), readBytes(t, filepath.Join(c.Config.Root, spec["input_ref"].(string))))
	for id, patch := range map[string]object{
		"owner":         {"owner_id": "new_build"},
		"cutoff":        {"as_of": "2026-12-01T00:01:00+08:00"},
		"alias_attempt": {"input_ref": "alias"},
	} {
		edited := maps.Clone(spec)
		maps.Copy(edited, patch)
		complete(t, c, g, edited, id, []int{1})
		if _, err := c.Seal(t.Context(), []string{"first", id}); !errors.Is(err, ErrCoverage) {
			t.Fatal(id, err)
		}
	}
	spec["buckets"] = []int{1}
	g.remote = Status{"application_1234_777", "running"}
	raw := encoded(t, spec)
	a, err := c.Submit(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	j, err := ParseJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	produce(t, c, j)
	if _, err := c.Seal(t.Context(), []string{"first", a.ID}); !errors.Is(err, ErrReconcile) {
		t.Fatal("unconfirmed", err)
	}
}

func TestSealRechecksReconciledEvidence(t *testing.T) {
	c, g, spec := harness(t)
	spec["bucket_count"] = 2
	first := complete(t, c, g, spec, "first", []int{0})
	complete(t, c, g, spec, "retry", []int{1})
	output := filepath.Join(c.Config.Root, first.Output)
	ids := []string{"first", "retry"}
	for path, replacement := range map[string][]byte{
		filepath.Join(output, "result.json"):             append(readBytes(t, filepath.Join(output, "result.json")), '\n'),
		filepath.Join(output, "stats"):                   []byte(`{"processed":42}`),
		filepath.Join(output, "coverage", "0.json"):      []byte("[]"),
		filepath.Join(output, "results", "part.parquet"): []byte("late rewrite"),
		filepath.Join(c.Config.Root, "first"):            []byte("{}"),
		filepath.Join(c.Config.Root, c.Config.Grant):     []byte("{}"),
		filepath.Join(c.Store.Dir, proofPath("first")):   []byte("lost"),
	} {
		before := readBytes(t, path)
		write(t, path, replacement)
		if _, err := c.Seal(t.Context(), ids); err == nil {
			t.Fatal("accepted modified evidence", path)
		}
		if _, err := c.Result(t.Context(), first.AttemptID); err == nil {
			t.Fatal("result changed since poll", path)
		}
		write(t, path, before)
	}
	if _, err := c.Seal(t.Context(), ids); err != nil {
		t.Fatal(err)
	}
	c.Config.Expires = c.Now()
	if _, err := c.Seal(t.Context(), ids); !errors.Is(err, invalidConfig) {
		t.Fatal("stale authorization", err)
	}
}

func TestSealFitRequiresFullRun(t *testing.T) {
	c, g, spec := harness(t)
	spec["bucket_count"], spec["owner"], spec["phase"] = 2, "model", "fit"
	delete(spec, "model_digest")
	delete(spec, "model_ref")
	spec["buckets"] = []int{0}
	if _, err := c.Submit(t.Context(), encoded(t, spec)); !errors.Is(err, invalidJob) {
		t.Fatal("partial fit", err)
	}
	complete(t, c, g, spec, "one", "all")
	complete(t, c, g, spec, "two", "all")
	if _, err := c.Seal(t.Context(), []string{"one", "two"}); !errors.Is(err, ErrCoverage) {
		t.Fatal("merged fit", err)
	}
	if _, err := c.Seal(t.Context(), []string{"one"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Seal(t.Context(), []string{"two"}); !errors.Is(err, invalidEvidence) {
		t.Fatal("replaced sealed fit", err)
	}
}
