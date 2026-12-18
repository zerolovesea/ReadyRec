package graph

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"maps"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"readyrec/internal/studio/core"
)

func TestSnapshotLaunchChecksStagedFiles(t *testing.T) {
	sum, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("sha256sum unavailable on this workstation")
	}
	_, _, j := snapshotRun(t)
	if err = os.Symlink(sum, filepath.Join(os.Getenv("PATH"), "sha256sum")); err != nil {
		t.Fatal(err)
	}
	// Unpack the actual worker archive into a local staging fixture. Never
	// execute Python or a remote shell.
	packet, err := gpuPacket(j)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(packet))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	ar := tar.NewReader(gz)
	files := map[string][]byte{"features.jsonl.gz": []byte("projection")}
	for {
		h, e := ar.Next()
		if e == io.EOF {
			break
		}
		if e != nil || filepath.Base(h.Name) != h.Name {
			t.Fatal("invalid archive", e)
		}
		files[h.Name], err = io.ReadAll(ar)
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, contents := range files {
		if err = os.WriteFile(name, contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check, err := snapshotLaunchCheck(j)
	if err != nil {
		t.Fatal(err)
	}
	run := func(want int) {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-ec", "if [ ! -f launcher ]; then "+check+"true; fi")
		output, e := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
			t.Fatalf("expected launch check %d: %s %v", want, output, e)
		}
	}
	run(0)
	for name, contents := range files {
		if err = os.WriteFile(name, []byte("stale"), 0600); err != nil {
			t.Fatal(err)
		}
		run(invalidSnapshotFiles)
		if err = os.WriteFile(name, contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	run(0)
	if err = os.Rename("request.json", "other.json"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("other.json", "request.json"); err != nil {
		t.Fatal(err)
	}
	run(invalidSnapshotFiles)
	j.Phase = "predict"
	if _, err = gpuPacket(j); err == nil {
		t.Fatal("snapshot prediction packet created")
	}
}

func snapshotRun(t *testing.T) (*service, string, record) {
	t.Helper()
	s, g, r := snapshotFixture(t)
	p := s.snapshotPlan(g.Snapshot, r, s.torch.last.GPUInfo, core.ID("p"), time.Now().UTC().Add(time.Minute))
	return s, g.Project, newJob(p, s.g.site, false)
}

// Mirror the binary, single-target worker's output. It reports labeled rows
// and unit-weight confusion counts for validation/test, not a */rows field.
func snapshotReceipt(j record) gpuReceipt {
	valid := metrics{
		"valid/labeled": 10, "valid/maturity": 1, "valid/auc": .79, "valid/loss": .45, "valid/logloss": .45,
		"valid/primary_loss": .45, "valid/tp": 2, "valid/fn": 1, "valid/fp": 2, "valid/tn": 5,
		"valid/precision": .5, "valid/recall": 2.0 / 3, "valid/accuracy": .7, "valid/f1": 4.0 / 7,
		"valid/brier": .16, "valid/ece": .09,
	}
	epoch := metrics{"train/loss": .4, "epoch": 1, "gpu_memory_mb": 12.3, "elapsed_ms": 250,
		"grad_norm": .5, "rows_per_second": 650, "lr": j.Plan.Config.Params.LearningRate}
	maps.Copy(epoch, valid)
	m := metrics{
		"train/positives": 25, "train/negatives": 55, "train/actual_ratio": 2.2, "train/loss": .4,
		"epochs": 1, "best_epoch": 1, "gpu_memory_mb": 12.3, "parameters": 2305, "test/labeled": 10,
		"test/maturity": 1, "test/loss": .51, "test/tp": 1, "test/fn": 1, "test/fp": 2, "test/tn": 6,
	}
	maps.Copy(m, valid)
	g := j.Plan.GPU
	return gpuReceipt{Attempt: j.Attempt, Code: g.Code, Device: g.Device, Version: g.Version,
		Metrics: m, Progress: &TorchProgress{Epochs: []metrics{epoch}, Best: 1, Device: g.Device, Version: g.Version},
		Exchange: j.Plan.Input, Weights: hash([]byte("weights"))}
}

func TestSnapshotTrainedIsTerminal(t *testing.T) {
	s, project, j := snapshotRun(t)
	if len(j.Targets) != 0 || strings.Contains(strings.Join(j.Logs, " "), "YARN") {
		t.Fatal("GPU-only job advertised delivery or a new YARN run")
	}
	r := snapshotReceipt(j)
	progress, _ := json.Marshal(r.Progress)
	j.observe("APP " + j.Plan.Snapshot.App + "\nSTEP gpu\nTORCH " + string(progress))
	if j.Torch == nil || len(j.Torch.Epochs) != 1 {
		t.Fatal("missing valid progress")
	}
	line, err := snapshotResult(j, r)
	if err != nil || !strings.HasPrefix(line, "RESULT ") {
		t.Fatal(err, line)
	}
	j.observe(line)
	if j.State != "trained" || !hashRE.MatchString(j.ModelDigest) || j.Digest != j.ModelDigest ||
		j.Metrics["train_rows"] != 80 || j.Metrics["valid_rows"] != 10 || j.Metrics["test_rows"] != 10 ||
		len(j.Applications) != 1 || j.Applications[0] != j.Plan.Snapshot.App {
		t.Fatalf("snapshot training failed: %s %s", j.State, j.Error)
	}
	for _, action := range []string{"predict", "publish", "approve", "deliver", "check", "benchmark", "retry"} {
		if err := j.apply(action, Action{Revision: j.Revision, Digest: j.Digest, Reason: "ok"}); err == nil {
			t.Fatalf("accepted %s after snapshot training", action)
		}
	}
	// A prior record may still have targets. Never pass them or unexpected
	// row-level data through the read path or idempotent submission response.
	j.Targets = []Target{{Table: "private_target"}}
	j.Preview = [][]string{{"private_subject"}}
	j.Receipt = &Receipt{SQL: "private_sql"}
	j.Metrics["private_subject"] = 1
	j.Torch.Epochs[0]["private_epoch"] = 1
	body, _ := json.Marshal(s.visible(t.Context(), project, j.Job))
	if bytes.Contains(body, []byte("private_")) {
		t.Fatal("unexpected row or field in historical response")
	}
}

func TestSnapshotRejectsAlteredReceipts(t *testing.T) {
	_, _, j := snapshotRun(t)
	for name, change := range map[string]func(*gpuReceipt){
		"device":               func(r *gpuReceipt) { r.Device = "cpu-test" },
		"version":              func(r *gpuReceipt) { r.Version = "different" },
		"code":                 func(r *gpuReceipt) { r.Code = hash(nil) },
		"attempt":              func(r *gpuReceipt) { r.Attempt = core.ID("a") },
		"input":                func(r *gpuReceipt) { r.Exchange = hash(nil) },
		"output":               func(r *gpuReceipt) { r.Output = hash(nil) },
		"missing test":         func(r *gpuReceipt) { delete(r.Metrics, "test/loss") },
		"fold drift":           func(r *gpuReceipt) { r.Metrics["valid/labeled"]-- },
		"partial maturity":     func(r *gpuReceipt) { r.Metrics["valid/maturity"] = .9 },
		"extra rows":           func(r *gpuReceipt) { r.Metrics["test/tn"]++ },
		"changed labels":       func(r *gpuReceipt) { r.Metrics["train/positives"]--; r.Metrics["train/negatives"]++ },
		"invalid AUC":          func(r *gpuReceipt) { r.Metrics["test/auc"] = 2 },
		"wrong epoch":          func(r *gpuReceipt) { r.Metrics["best_epoch"]++ },
		"unknown metric":       func(r *gpuReceipt) { r.Metrics["valid/private_subject"] = 1 },
		"test before reload":   func(r *gpuReceipt) { r.Progress.Epochs[0]["test/loss"] = .3 },
		"unknown epoch metric": func(r *gpuReceipt) { r.Progress.Epochs[0]["private_subject"] = 1 },
		"unmatched epoch":      func(r *gpuReceipt) { r.Progress.Epochs[0]["train/loss"] = .2 },
		"incorrect best": func(r *gpuReceipt) {
			m := maps.Clone(r.Progress.Epochs[0])
			m["epoch"], m["valid/loss"] = 2, .1
			r.Progress.Epochs = append(r.Progress.Epochs, m)
			r.Metrics["epochs"]++
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := snapshotReceipt(j)
			change(&r)
			if line, err := snapshotResult(j, r); err != nil || line != "STOP gpu" {
				t.Fatal("accepted altered result", err)
			}
		})
	}
	r := snapshotReceipt(j)
	r.Progress.Epochs[0]["private_subject"] = 1
	progress, _ := json.Marshal(r.Progress)
	j.observe("TORCH " + string(progress))
	if j.Torch != nil {
		t.Fatal("observed unsafe progress")
	}
}

func TestSnapshotPlanCannotBeReusedOutsideGrant(t *testing.T) {
	s, g, req := snapshotFixture(t)
	w := submitSnapshot(s, g.Project, g.Snapshot.ID, req)
	var j Job
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &j) != nil {
		t.Fatal(w.Code)
	}
	b, _ := json.Marshal(map[string]string{"plan_id": j.Plan.ID, "digest": j.Plan.Digest})
	r := httptest.NewRequest("POST", "/", bytes.NewReader(b))
	r.SetPathValue("project_id", g.Project)
	w = httptest.NewRecorder()
	s.submit(w, r)
	if w.Code != 409 || strings.Contains(w.Body.String(), j.ID) {
		t.Fatal("snapshot plan accepted by general submission")
	}
}

func TestSnapshotLostAttemptIsNotResent(t *testing.T) {
	s, project, j := snapshotRun(t)
	j.observe("APP " + j.Plan.Snapshot.App + "\nSTEP gpu")
	// The test-only PATH contains just this local stub. A second invocation
	// would indicate an attempted upload or launch.
	for _, status := range []string{"MISSING", "STAGED"} {
		script := "#!/bin/sh\ncase \"$*\" in *'echo MISSING'*) echo " + status + ";; *) exit 1;; esac\n"
		if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "ssh"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		reply, err := s.invokeHybrid(t.Context(), project, j, "status", nil)
		if err != nil || reply != "STOP unknown" {
			t.Fatal("lost attempt resubmitted", status, reply, err)
		}
	}
	writeSnapshotFile(t, ".rr-private/torch.json", gpuSite{Alias: "other-gpu"})
	reply, err := s.invokeHybrid(t.Context(), project, j, "status", nil)
	if err != nil || reply != "STOP unknown" {
		t.Fatal("configuration change released the slot")
	}
}

func TestSnapshotRevocationDuringRelayStopsBeforeLaunch(t *testing.T) {
	s, project, j := snapshotRun(t)
	t.Setenv("FIXTURE_GRANT", grantPath)
	// Both endpoints are local stubs. The payload "projection" has exactly
	// the fixture's digest. Revoke the grant while the relay is completing.
	script := `#!/bin/sh
case "$*" in
  *'echo MISSING'*) echo MISSING ;;
  *'tar -xzf'*) /bin/cat >/dev/null ;;
  *'.readyrec-studio-checks/'*'cat features.jsonl.gz'*) printf projection ;;
  *'mktemp .relay.'*) /bin/cat >/dev/null; /bin/rm "$FIXTURE_GRANT" ;;
  *'touch cancel'*) echo stopped > stopped ;;
  *) echo unexpected > unexpected; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	reply, err := s.invokeHybrid(t.Context(), project, j, "submit", nil)
	if err != nil || reply != "STOP input" {
		t.Fatalf("revocation ignored: %s %v", reply, err)
	}
	if _, err = os.Stat("stopped"); err != nil {
		t.Fatal("missing cancellation")
	}
	if _, err = os.Stat("unexpected"); !os.IsNotExist(err) {
		t.Fatal("attempted unexpected transfer or launch")
	}
}
