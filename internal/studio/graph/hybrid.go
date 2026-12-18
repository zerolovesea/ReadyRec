package graph

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// The local process is a bounded, diskless relay. SSH identities and grants
// remain independent. Neither remote machine can initiate access to the other.
type endpoint struct {
	alias, path string
	gpu         bool
}

func (e endpoint) cmd(ctx context.Context, script string) *exec.Cmd {
	return secureShell(ctx, e.alias, `set -eu; umask 077; cd "$HOME"/`+e.path+"; "+script, e.gpu)
}
func (e endpoint) write(ctx context.Context, script string, data []byte) error {
	c := e.cmd(ctx, script)
	c.Stdin = bytes.NewReader(data)
	return c.Run()
}
func relay(ctx context.Context, from, to endpoint, file, expected string) error {
	if !hashRE.MatchString(expected) || (file != "features.jsonl.gz" && file != "predictions.jsonl.gz" && file != "candidates.jsonl.gz") {
		return gpuDenied
	}
	const limit = 64 << 20
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	src := from.cmd(ctx, fmt.Sprintf(`test -f %s && test ! -L %s && test "$(stat -c '%%s' %s)" -le %d && test "$(sha256sum %s | cut -d" " -f1)" = %s && cat %s`, file, file, file, limit, file, expected, file))
	stream, err := src.StdoutPipe()
	if err != nil {
		return err
	}
	if err = src.Start(); err != nil {
		return err
	}
	md := sha256.New()
	dst := to.cmd(ctx, `tmp=$(mktemp .relay.XXXXXXXX); trap 'rm -f "$tmp"' EXIT; cat > "$tmp"; test "$(sha256sum "$tmp"|cut -d" " -f1)" = `+expected+`; mv "$tmp" `+file)
	dst.Stdin = io.TeeReader(io.LimitReader(stream, limit+1), md)
	err = dst.Run()
	stream.Close()
	if err != nil {
		cancel()
	}
	if e := src.Wait(); err != nil || e != nil || hex.EncodeToString(md.Sum(nil)) != expected {
		return gpuOffline
	}
	return nil
}

func gpuFiles(j record) (map[string][]byte, error) {
	files := torchSources()
	req := map[string]any{"id": j.ID, "attempt": j.Attempt, "phase": j.Phase, "feature_digest": j.Plan.Input,
		"config": map[string]any{"algorithm": j.Plan.Config.Algorithm, "params": j.Plan.Config.Params}}
	if j.Plan.Snapshot != nil {
		if j.Phase != "train" || j.Plan.Config.Algorithm != "torch_mlp" {
			return nil, gpuDenied
		}
		req["config"].(map[string]any)["split_mode"] = "snapshot"
	}
	if step := j.candidates; step != nil {
		external := len(step.Inputs) > 0
		if j.Phase != "predict" || external != (step.Stage != "recall") || external != hashRE.MatchString(j.candidateDigest) {
			return nil, gpuDenied
		}
		req["cascade"] = map[string]any{"stage": step.Stage, "external": external}
		if external {
			req["candidate_digest"] = j.candidateDigest
		}
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	files["request.json"] = raw
	return files, nil
}

func gpuPacket(j record) ([]byte, error) {
	files, err := gpuFiles(j)
	if err != nil {
		return nil, err
	}
	return archiveFiles(files)
}

const invalidSnapshotFiles = 42

// A connection can drop between staging and launch. A STAGED directory
// alone doesn't prove the request and scripts belong to this attempt.
// Verify the same flat file names as gpuPacket under the launch lock.
func snapshotLaunchCheck(j record) (string, error) {
	if j.Plan.Snapshot == nil && j.candidates == nil {
		return "", nil
	}
	files, err := gpuFiles(j)
	if err != nil || !hashRE.MatchString(j.Plan.Input) {
		return "", gpuDenied
	}
	var checks, sums []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		checks = append(checks, "test -f "+name+" && test ! -L "+name)
		sums = append(sums, "'"+hash(files[name])+"  "+name+"'")
	}
	if j.Plan.Snapshot != nil {
		checks = append(checks, "test -f features.jsonl.gz && test ! -L features.jsonl.gz")
		sums = append(sums, "'"+j.Plan.Input+"  features.jsonl.gz'")
	} else if j.candidateDigest != "" {
		checks = append(checks, "test -f candidates.jsonl.gz && test ! -L candidates.jsonl.gz")
		sums = append(sums, "'"+j.candidateDigest+"  candidates.jsonl.gz'")
	}
	return fmt.Sprintf(`(%s && printf '%%s\n' %s | sha256sum -c - >/dev/null) || exit %d; `,
		strings.Join(checks, " && "), strings.Join(sums, " "), invalidSnapshotFiles), nil
}

type gpuReceipt struct {
	Candidates string         `json:"candidates,omitempty"`
	Attempt    string         `json:"attempt"`
	Code       string         `json:"code"`
	Device     string         `json:"device"`
	Version    string         `json:"torch_version"`
	Metrics    metrics        `json:"metrics"`
	Progress   *TorchProgress `json:"progress,omitempty"`
	Exchange   string         `json:"exchange"`
	Weights    string         `json:"weights"`
	Output     string         `json:"output,omitempty"`
}

const gpuPoll = `
if [ ! -f launcher ]; then echo STAGED
elif [ -f failed ]; then echo FAILED
elif [ -f done ]; then
 echo DONE
 cat result.json;echo
 cat weights
 if [ -s output ]; then cat output;else cat progress.json;echo;fi
elif ! kill -0 "$(cat launcher)" 2>/dev/null; then echo FAILED
elif [ -f progress.json ]; then echo PROGRESS; cat progress.json;echo
else echo RUNNING;fi`

func (s *service) invokeHybrid(ctx context.Context, project string, j record, mode string, payload []byte) (string, error) {
	var reply string
	var err error
	snap := j.Plan.Snapshot
	if snap == nil {
		reply, err = s.invoke(ctx, j, mode, payload)
	} else {
		if j.Plan.GPU == nil || j.Phase != "train" || !snapshotID.MatchString(snap.ID) || !appRE.MatchString(snap.App) || j.Plan.sealed() != j.Plan.Digest {
			return "STOP input", nil
		}
		reply = "APP " + snap.App + "\nRUNNING\nSTEP gpu"
	}
	if j.Plan.GPU == nil || j.Phase != "train" && j.Phase != "predict" {
		return reply, err
	}
	cfg, configErr := gpuConfig()
	if !idRE.MatchString(j.Attempt) || !idRE.MatchString(j.ID) {
		return "", gpuDenied
	}
	dir := "runs/" + j.ID + "/" + j.Attempt
	base := endpoint{cfg.Alias, ".readyrec-studio-torch", true}
	gpu := endpoint{cfg.Alias, base.path + "/" + dir, true}
	gate := endpoint{s.g.Alias, ".readyrec-studio-graphs/" + j.ID + "/" + j.Attempt, false}
	if snap != nil {
		gate.path = ".readyrec-studio-checks/" + snap.ID
	}
	child, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	fail := func() (string, error) {
		if snap != nil {
			return "STOP gpu", nil
		}
		return reply, gate.write(child, "touch torch-failed", nil)
	}
	if configErr != nil || digest(cfg) != j.Plan.GPU.Site {
		if snap != nil {
			if mode != "submit" || j.RemoteSeen || j.AttemptApp != "" {
				// A different SSH destination cannot confirm the previous
				// attempt has stopped. Keep its slot until reconciliation.
				return "STOP unknown", nil
			}
			return "STOP input", nil
		}
		if strings.Contains(reply, "BRIDGE ") {
			return fail()
		}
		return reply, err
	}
	if mode == "cancel" || snap != nil && j.Cancel || strings.Contains(reply, "STOP ") {
		if e := stopGPU(child, base, dir); e != nil {
			return "", gpuOffline
		}
		if snap != nil {
			return "STOP cancelled", nil
		}
		return reply, err
	}
	if snap != nil && time.Since(j.Started) > time.Duration(j.Plan.Config.Params.Timeout)*time.Second {
		if stopGPU(child, base, dir) != nil {
			return "", gpuOffline
		}
		return "STOP timeout", nil
	}
	if err != nil || (snap == nil && !strings.Contains(reply, "BRIDGE ")) {
		return reply, err
	}
	revoke := func() (string, error) {
		if e := stopGPU(child, base, dir); e != nil {
			return "", gpuOffline
		}
		if snap != nil {
			return "STOP input", nil
		}
		return fail()
	}
	if j.Plan.sealed() != j.Plan.Digest || (snap != nil && !s.verifySnapshot(project, j.Plan)) || (snap == nil && s.authorizeGPU(child, project, j.Plan) != nil) {
		return revoke()
	}
	exchange, weights := j.Plan.Input, "-"
	if snap == nil {
		_, tail, _ := strings.Cut(reply, "BRIDGE ")
		line, _, _ := strings.Cut(tail, "\n")
		exchange, weights, _ = strings.Cut(line, " ")
		if j.candidates != nil && len(j.candidates.Inputs) > 0 {
			weights, j.candidateDigest, _ = strings.Cut(weights, " ")
			if !hashRE.MatchString(j.candidateDigest) {
				return fail()
			}
		}
	}
	if !hashRE.MatchString(exchange) || j.Phase == "train" && weights != "-" || j.Phase == "predict" && (!hashRE.MatchString(weights) || !idRE.MatchString(j.TrainID)) {
		return "", gpuDenied
	}

	raw, err := base.cmd(child, "if [ ! -d "+dir+" ];then echo MISSING;else cd "+dir+";"+gpuPoll+"\nfi").Output()
	if err != nil || len(raw) > 1024*1024 {
		return "", gpuOffline
	}
	if snap != nil && !s.verifySnapshot(project, j.Plan) {
		return revoke()
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	switch lines[0] {
	case "MISSING", "STAGED":
		if snap != nil && (j.RemoteSeen || j.AttemptApp != "" || j.Torch != nil) {
			// Loss of a previously observed launcher isn't permission to
			// send the numeric projection and start the same run again.
			return "STOP unknown", nil
		}
		if lines[0] == "MISSING" {
			data, e := gpuPacket(j)
			if e != nil {
				return "", e
			}
			stage := `mkdir -p runs/` + j.ID + `; tmp=$(mktemp -d runs/.stage.XXXXXXXX); tar -xzf - -C "$tmp"; mv -T "$tmp" ` + dir
			if err = base.write(child, stage, data); err != nil {
				return "", gpuOffline
			}
		}
		if snap != nil && !s.verifySnapshot(project, j.Plan) {
			return revoke()
		}
		if j.candidateDigest != "" {
			if s.authorizeGPU(child, project, j.Plan) != nil {
				return revoke()
			}
			if err = relay(child, gate, gpu, "candidates.jsonl.gz", j.candidateDigest); err != nil {
				return "", err
			}
		}
		if j.Phase == "train" {
			if err = relay(child, gate, gpu, "features.jsonl.gz", exchange); err != nil {
				return "", err
			}
		}
		if snap != nil && !s.verifySnapshot(project, j.Plan) {
			return revoke()
		}
		budget := 600
		train := j.TrainID
		if j.Phase == "train" {
			budget = j.Plan.Config.Params.Timeout
			train = "-"
		}
		check, e := snapshotLaunchCheck(j)
		if e != nil {
			return "STOP input", nil
		}
		launch := fmt.Sprintf(`exec 9>launch.lock; flock -x 9; if [ ! -f launcher ]; then %snohup bash gpu-worker.sh %s %s %s %s %d >worker.log 2>&1 </dev/null 9>&- & echo $! >launcher; fi`, check, j.Phase, exchange, weights, train, budget)
		if err = gpu.write(child, launch, nil); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == invalidSnapshotFiles {
				if snap == nil {
					return fail()
				}
				return "STOP input", nil
			}
			return "", gpuOffline
		}
	case "RUNNING":
	case "PROGRESS":
		if len(lines) == 2 && j.Phase == "train" {
			reply += "\nTORCH " + lines[1]
		}
	case "FAILED":
		return fail()
	case "DONE":
		if len(lines) != 4 {
			return "", errors.New("GPU 回执不完整")
		}
		var r gpuReceipt
		if json.Unmarshal([]byte(lines[1]), &r) != nil || r.Device != j.Plan.GPU.Device || r.Version != j.Plan.GPU.Version || !hashRE.MatchString(lines[2]) || r.Metrics["gpu_memory_mb"] <= 0 {
			return fail()
		}
		r.Attempt, r.Code, r.Exchange, r.Weights = j.Attempt, torchCode, exchange, lines[2]
		if j.Phase == "predict" {
			if r.Candidates != j.candidateDigest || weights != r.Weights || !hashRE.MatchString(lines[3]) {
				return fail()
			}
			r.Output = lines[3]
			if err = relay(child, gpu, gate, "predictions.jsonl.gz", r.Output); err != nil {
				return "", err
			}
		} else {
			if json.Unmarshal([]byte(lines[3]), &r.Progress) != nil || !j.validProgress(r.Progress, true) {
				return fail()
			}
			reply += "\nTORCH " + lines[3]
		}
		if snap != nil {
			return snapshotResult(j, r)
		}
		body, e := json.Marshal(r)
		if e != nil {
			return "", e
		}
		if err = gate.write(child, `cat >torch-done.new && mv torch-done.new torch-done.json`, body); err != nil {
			return "", gpuOffline
		}
	default:
		return "", gpuOffline
	}
	return reply, nil
}

// A cancellation signal alone cannot release the slot. Wait for the owning
// attempt to exit or retry on the next reconciliation poll.
func stopGPU(ctx context.Context, base endpoint, dir string) error {
	return base.write(ctx, `if [ -d `+dir+` ];then cd `+dir+`
 touch cancel
 for n in 1 2 3 4 5; do
 if [ ! -f launcher ] || [ -f failed ] || [ -f done ] || ! kill -0 "$(cat launcher)" 2>/dev/null; then exit 0;fi
 sleep 1
 done
 exit 1
 fi`, nil)
}

// A single-snapshot training job references an existing Spark feature run.
// Bind its verified GPU weights and metrics without claiming a second YARN job.
func snapshotResult(j record, r gpuReceipt) (string, error) {
	g := j.Plan.GPU
	if j.Phase != "train" || g == nil || r.Code != g.Code || r.Device != g.Device || r.Version != g.Version ||
		r.Exchange != j.Plan.Input || r.Attempt != j.Attempt || !hashRE.MatchString(r.Weights) || r.Output != "" ||
		!j.snapshotSummary(r.Metrics, r.Progress) {
		return "STOP gpu", nil
	}
	m := maps.Clone(r.Metrics)
	for _, k := range []string{"train", "valid", "test"} {
		m[k+"_rows"] = float64(j.Plan.Folds[k])
	}
	m["rows"] = float64(j.Plan.Rows)
	m["total_ms"] = float64(max(1, time.Since(j.Started).Milliseconds()))
	out := result{ID: j.ID, Phase: j.Phase, Attempt: j.Attempt, App: j.Plan.Snapshot.App, Torch: r.Progress, Model: digest([]string{j.Plan.Digest, r.Weights, r.Exchange, r.Code}), Metrics: m}
	data, err := json.Marshal(out)
	return "RESULT " + string(data), err
}
