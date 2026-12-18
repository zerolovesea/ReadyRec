package graph

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"readyrec/internal/studio/data"
	"readyrec/internal/studio/trainer"
	"strings"
	"testing"
)

func gpuJob() record {
	p := testPlan()
	p.Config.Algorithm = "torch_two_tower"
	p.Config.Params.Torch = &trainer.TorchOptions{BatchSize: 128}
	p.Config.Params.Epochs = 3
	p.Rows = 100000
	p.GPU = &GPUInfo{Device: "Fixture", Version: "2", Site: hash([]byte("gpu")), Code: torchCode, Memory: 1024}
	p.Digest = p.sealed()
	return newJob(p, testSite, false)
}
func TestGPUExchangeAndPlanBinding(t *testing.T) {
	j := gpuJob()
	j.Decision = "restricted"
	j.Plan.Columns = []string{"buyer_secret"}
	raw, err := gpuPacket(j)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	ar := tar.NewReader(gz)
	src := torchSources()
	n := 0
	for {
		h, e := ar.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		body, e := io.ReadAll(ar)
		if e != nil || h.Mode != 0600 {
			t.Fatal(h.Name)
		}
		if h.Name == "request.json" {
			str := string(body)
			for _, v := range []string{j.Decision, "private-name", "private-version", "buyer_secret", "database", "target", "Fixture"} {
				if strings.Contains(str, v) {
					t.Fatal("GPU packet leaked", v)
				}
			}
			if !strings.Contains(str, "torch_two_tower") {
				t.Fatal(str)
			}
		} else if !bytes.Equal(src[h.Name], body) || len(body) == 0 {
			t.Fatal(h.Name)
		}
		n++
	}
	if n != len(src)+1 || !hashRE.MatchString(torchCode) {
		t.Fatal(n)
	}
	j = gpuJob()
	j.Plan.GPU.Device = "changed"
	if j.Plan.sealed() == j.Digest {
		t.Fatal("plan does not bind GPU")
	}
}
func TestGPUMonitorHistory(t *testing.T) {
	j := gpuJob()
	r := trainEvent(j)
	r.Metrics["rows"], r.Metrics["train_rows"], r.Metrics["valid_rows"], r.Metrics["test_rows"] = 100000, 80000, 10000, 10000
	if j.accept(r) == nil {
		t.Fatal("missing GPU result accepted")
	}
	m := metrics{"epoch": 1, "train/loss": 1, "valid/loss": 0.6, "lr": 0.01, "elapsed_ms": 25, "gpu_memory_mb": 32}
	p := TorchProgress{[]metrics{m}, 1, "Fixture", "2"}
	b, _ := json.Marshal(p)
	j.observe("STEP gpu\nTORCH " + string(b))
	if j.Torch == nil || len(j.Torch.Epochs) != 1 {
		t.Fatal("no progress")
	}
	r.Torch = &p
	r.Metrics["epochs"], r.Metrics["best_epoch"] = 1, 1
	m["train/loss"] = 0.3
	if j.accept(r) == nil {
		t.Fatal("rewrote epoch")
	}
	m["train/loss"] = 1
	p.Device = "cpu-test"
	if j.accept(r) == nil {
		t.Fatal("wrong device")
	}
	p.Device = "Fixture"
	if err := j.accept(r); err != nil {
		t.Fatal(err)
	}
	step(t, &j, "approve")
	step(t, &j, "predict")
	if j.Torch == nil || j.Torch.Best != 1 {
		t.Fatal("lost epoch history")
	}
}
func TestGPUSecondary(t *testing.T) {
	a, b := data.Recipe{Label: "clicked"}, data.Recipe{Label: "paid"}
	d := &data.Dataset{Rows: []data.Sample{{ID: "1", Weight: 1, Y: 1, Split: "train"}, {ID: "2", Weight: 1, Y: 1, Split: "train"}}}
	other := &data.Dataset{Rows: []data.Sample{{ID: "1", Weight: 1, Y: 0, Split: "train"}, {ID: "2", Weight: 1, Y: 1, Split: "train"}}}
	if err := pairedTargets(a, b, d, other, true); err != nil {
		t.Fatal(err)
	}
	if pairedTargets(b, a, other, d, true) == nil {
		t.Fatal("conversion without click")
	}
	a.Nodes = []data.Node{{Column: b.Label}}
	if pairedTargets(a, b, d, other, false) == nil {
		t.Fatal("leaked auxiliary outcome")
	}
	other.Rows[0].Time = 1
	if pairedTargets(b, a, other, d, false) == nil {
		t.Fatal("misaligned rows")
	}
}

func TestProjectionBlocksRawKeys(t *testing.T) {
	r := data.Recipe{User: "buyer", Item: "product", Group: "segment", Time: "time", Nodes: []data.Node{{Op: "hash", Column: "segment"}, {Op: "count"}, {Op: "number", Column: "price"}}}
	if err := checkProjection(r); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"buyer", "product", "segment", "new_ID", "id"} {
		r.Nodes[2].Column = key
		if checkProjection(r) == nil {
			t.Fatal("raw identifier", key)
		}
	}
	r.Nodes = nil
	r.Weight = r.User
	if checkProjection(r) == nil {
		t.Fatal("weight as identifier")
	}
}
