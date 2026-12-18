package delivery

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"readyrec/internal/studio/data"
	"readyrec/internal/studio/trainer"
)

const (
	capacityRate     = 50
	capacityParallel = 4
	capacityWarmup   = 5
)

// This opt-in test has no URL or token parameters. Its only data input is the
// pinned public archive. Every control action targets a disposable local store.
func TestMovieLensServingCapacity(t *testing.T) {
	mode := os.Getenv("READYREC_CAPACITY_SECONDS")
	if mode == "" {
		t.Skip("set READYREC_CAPACITY_SECONDS to 30 or 900 to run the loopback benchmark")
	}
	if mode != "30" && mode != "900" {
		t.Fatal("choose 30 for a short sample or explicitly set 900 for 15 minutes")
	}
	seconds, _ := strconv.Atoi(mode)
	f := setup(t)
	x, expected := capacityFixture(t, f)
	base := access(f, x)
	// A separate API instance starts with an empty in-process snapshot cache.
	mux := http.NewServeMux()
	Register(mux, f.app.store)
	server := httptest.NewServer(mux)
	defer server.Close()
	transport := &http.Transport{Proxy: nil, MaxConnsPerHost: capacityParallel, MaxIdleConnsPerHost: capacityParallel}
	defer transport.CloseIdleConnections()
	c := &http.Client{Timeout: 2 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	keys := slices.Sorted(maps.Keys(expected))
	probe := capacityProbe{client: c, url: server.URL + base + "/predict", token: f.token, release: x, keys: keys, expected: expected}
	for _, key := range keys {
		raw, err := json.Marshal(map[string]any{"scene": x.Scene, "top_k": x.TopK, "subject_ref": key})
		if err != nil {
			t.Fatal(err)
		}
		probe.payloads = append(probe.payloads, raw)
	}
	t.Logf("env=%s/%s go=%s cpu=%d gomaxprocs=%d scenario=popular top_k=%d cap=%d pool=30 subjects=%d rows=%d payload_bytes=%d..%d timeout=2s concurrency_limit=%d", runtime.GOOS, runtime.GOARCH, runtime.Version(), runtime.NumCPU(), runtime.GOMAXPROCS(0), x.TopK, x.GroupLimit, len(keys), x.Rows, len(probe.payloads[0]), len(probe.payloads[len(keys)-1]), capacityParallel)
	if denied := probe.query(0, "unauthorized", ""); denied.issue != "http_401" {
		t.Fatal("missing credentials were not rejected")
	}
	transport.CloseIdleConnections()
	cold := probe.query(0, "cold", probe.token)
	if cold.issue != "" {
		t.Fatal("cold query failed", cold.issue)
	}
	t.Logf("cold snapshot + new connection: %.3f ms", capacityMS(cold.elapsed))
	warm := probe.run(t, "warmup", capacityWarmup)
	measured := probe.run(t, "sample", seconds)
	var committed int
	if err := f.app.store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM resources WHERE project=? AND kind='decision'", "p_test").Scan(&committed); err != nil {
		t.Fatal(err)
	}
	t.Logf("ledger rows=%d, validated outcomes=%d", committed, 1+warm+measured)
	if committed != 1+warm+measured {
		t.Error("durable decisions do not match validated responses")
	}
	// Negative checks do not enter the reported latency or error distribution.
	f.call("POST", root+"/releases/"+x.ID+"/credential", confirmation{Action: "disable", Generation: x.Generation, Digest: x.Digest}, 200, nil)
	if disabled := probe.query(0, "disabled", probe.token); disabled.issue != "http_401" {
		t.Error("revoked credential was not rejected")
	}
}

func capacityFixture(t *testing.T, f *fixture) (release, map[string][]entry) {
	t.Helper()
	archive := filepath.Join("..", "..", "..", ".rr-private", "ml-100k.zip")
	raw, err := os.ReadFile(archive)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != "50d2a982c66986937beb9ffb3aa76efe955bf3d5c6b761f4e3a7cd717c6a3229" {
		t.Fatal("local MovieLens 100K archive is missing or has a different SHA-256")
	}
	store := f.app.store
	f.app.input = readApproved
	f.app.verifySource = verifyApproved
	data.Register(f.mux, store, archive)
	trainer.Register(f.mux, store)
	var snap data.Snapshot
	f.call("POST", root+"/connections", map[string]string{"driver": "movielens"}, 201, &snap)
	var features data.FeatureVersion
	recipe := data.Recipe{Name: "容量基线", SnapshotID: snap.ID, User: "user_id", Time: "timestamp", Item: "movie_id", Group: "genre", Label: "rating", LabelKind: "binary", Threshold: 4, Nodes: []data.Node{{Name: "recent", Days: 7, Op: "count"}}}
	f.call("POST", root+"/feature-versions", recipe, 201, &features)
	var plan struct {
		ID     string `json:"plan_id"`
		Digest string `json:"plan_digest"`
	}
	cfg := trainer.Config{Name: "本机容量验证", VersionName: "v1", Algorithm: "popular", FeatureVersion: features.ID, Params: trainer.Params{TopK: 20, GroupLimit: 5, Pool: 30, Timeout: 300}}
	f.call("POST", root+"/plans", cfg, 201, &plan)
	var run trainer.Run
	f.call("POST", root+"/runs", map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) && run.State != "succeeded" && run.State != "failed" {
		time.Sleep(50 * time.Millisecond)
		f.call("GET", root+"/runs/"+run.ID, nil, 200, &run)
	}
	if run.State != "succeeded" {
		t.Fatalf("local training ended in %s", run.State)
	}
	f.call("PUT", root+"/model-versions/"+run.ID+"/approval", map[string]any{"revision": run.Revision, "decision": "approved", "reason": "隔离公开回放", "digest": run.Digest}, 200, &run)
	p := validPlan()
	p.RunIDs = []string{run.ID}
	p.TopK, p.GroupLimit, p.Diversity = 20, 5, 0
	var x release
	f.call("POST", root+"/releases", p, 201, &x)
	path := root + "/releases/" + x.ID + "/"
	f.call("POST", path+"validate", nil, 200, &x)
	c := confirmation{Digest: x.Digest, Action: "approve", Reason: "隔离容量验证"}
	f.call("POST", path+"submit", c, 200, &x)
	f.call("PUT", path+"approval", c, 200, &x)
	c.Action = "activate"
	f.call("PUT", path+"routing", c, 200, &x)
	// Independently apply rank and group limits to the approved candidates.
	// Comparing only HTTP status or self-comparing the served cache is insufficient.
	_, preds, err := trainer.Approved(t.Context(), store, "p_test", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string][]entry{}
	groups := map[[2]string]int{}
	count := 0
	for _, v := range preds {
		key := [2]string{v.Subject, v.Group}
		if v.Item == "" || len(expected[v.Subject]) >= p.TopK || v.Group != "" && groups[key] >= p.GroupLimit {
			continue
		}
		items := expected[v.Subject]
		expected[v.Subject] = append(items, entry{Item: v.Item, Rank: len(items) + 1, Score: v.Score, Reason: cfg.Algorithm})
		groups[key]++
		count++
	}
	if len(expected) != 943 || x.Subjects != len(expected) || x.Rows != count || x.Empty != 0 {
		t.Fatal("approved coverage disagrees with sealed output")
	}
	return x, expected
}

type capacityProbe struct {
	client     *http.Client
	url, token string
	release    release
	keys       []string
	payloads   [][]byte
	expected   map[string][]entry
}
type capacityOutcome struct {
	elapsed   time.Duration
	id, issue string
}

func (p *capacityProbe) query(index int, key, token string) capacityOutcome {
	req, err := http.NewRequest("POST", p.url, bytes.NewReader(p.payloads[index]))
	if err != nil {
		return capacityOutcome{issue: "build"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	start := time.Now()
	resp, err := p.client.Do(req)
	if err != nil {
		return capacityOutcome{issue: "transport", elapsed: time.Since(start)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	elapsed := time.Since(start)
	resp.Body.Close()
	if err != nil {
		return capacityOutcome{issue: "read", elapsed: elapsed}
	}
	if resp.StatusCode != 200 {
		return capacityOutcome{issue: "http_" + strconv.Itoa(resp.StatusCode), elapsed: elapsed}
	}
	var got prediction
	want := p.expected[p.keys[index]]
	short := ""
	if len(want) < p.release.TopK {
		short = "eligible_exhausted"
	}
	if json.Unmarshal(body, &got) != nil || got.ID == "" || got.Release != p.release.ID || got.Generation != p.release.Generation || got.Short != short || !slices.Equal(got.Items, want) {
		return capacityOutcome{issue: "content", elapsed: elapsed}
	}
	return capacityOutcome{id: got.ID, elapsed: elapsed}
}
func capacityMS(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func (p *capacityProbe) run(t *testing.T, phase string, seconds int) int {
	t.Helper()
	n := seconds * capacityRate
	step := time.Second / capacityRate
	slots := make(chan struct{}, capacityParallel)
	outcomes := make([]capacityOutcome, n)
	var wg sync.WaitGroup
	start := time.Now()
	for i := range n {
		due := start.Add(time.Duration(i) * step)
		time.Sleep(time.Until(due))
		// Open loop. Count missed arrivals as failures and avoid catch-up bursts.
		if time.Since(due) >= step {
			outcomes[i].issue = "missed"
			continue
		}
		select {
		case slots <- struct{}{}:
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				outcomes[i] = p.query(i%len(p.keys), phase+"-"+strconv.Itoa(i), p.token)
			}()
		default:
			outcomes[i].issue = "saturated"
		}
	}
	wg.Wait()
	time.Sleep(time.Until(start.Add(time.Duration(seconds) * time.Second)))
	elapsed := time.Since(start)
	errors := map[string]int{}
	ids := map[string]bool{}
	var times []time.Duration
	offered := 0
	for _, v := range outcomes {
		if v.elapsed > 0 {
			offered++
		}
		if v.issue != "" {
			errors[v.issue]++
			continue
		}
		if ids[v.id] {
			errors["duplicate"]++
			continue
		}
		ids[v.id] = true
		times = append(times, v.elapsed)
	}
	slices.Sort(times)
	if len(times) == 0 {
		t.Fatal("no valid responses", errors)
	}
	percentile := func(q float64) float64 { return capacityMS(times[int(math.Ceil(q*float64(len(times))))-1]) }
	rate := 100 * float64(n-len(times)) / float64(n)
	t.Logf("%s target_rps=%d scheduled=%d sent=%d valid=%d seconds=%.3f valid_rps=%.3f errors=%v error_rate=%.4f%% p50_ms=%.3f p95_ms=%.3f p99_ms=%.3f max_ms=%.3f", phase, capacityRate, n, offered, len(times), elapsed.Seconds(), float64(len(times))/elapsed.Seconds(), errors, rate, percentile(.50), percentile(.95), percentile(.99), percentile(1))
	if errors["content"]+errors["duplicate"] > 0 {
		t.Error("prediction validation failed")
	}
	if phase == "sample" && (rate >= .5 || percentile(.95) >= 200) {
		t.Error("sample exceeded the proposed online budget")
	}
	return len(times)
}
