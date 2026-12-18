package graph

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/trainer"
)

func TestActivityScopeProgressAndMetrics(t *testing.T) {
	st, err := core.Open(t.TempDir() + "/store")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	save := func(p, k, id string, v any) {
		t.Helper()
		if err := st.Create(t.Context(), p, k, id, v); err != nil {
			t.Fatal(err)
		}
	}
	save("other", "run", "private", trainer.Run{State: "running"})
	series := make([]float64, 57)
	series[56] = 0.125
	save("here", "run", "running", trainer.Run{State: "running", Config: trainer.Config{Params: trainer.Params{Epochs: 100}}, Metrics: map[string][]float64{"train/loss": series, "private": {123}}})
	for i := 0; i < 10; i++ {
		save("here", "run", fmt.Sprint(i), trainer.Run{State: "succeeded", Metrics: map[string][]float64{"test/recall@10": {0.6}}})
	}
	job := Job{State: "training", Phase: "train", Torch: &TorchProgress{Epochs: []metrics{{"epoch": 2, "valid/auc": 0.82}}}, Logs: []string{"private"}, Preview: [][]string{{"private"}}, Receipt: &Receipt{SQL: "private"}}
	job.Plan.Config.Params.Epochs = 5
	save("here", kind, "gpu", job)
	req := httptest.NewRequest("GET", "/", nil)
	req.SetPathValue("project_id", "here")
	out := httptest.NewRecorder()
	(&service{st: st}).activity(out, req)
	var got struct {
		Items []activityItem `json:"items"`
	}
	if out.Code != 200 || strings.Contains(out.Body.String(), "private") || json.Unmarshal(out.Body.Bytes(), &got) != nil || len(got.Items) != 9 {
		t.Fatal(out.Body.String())
	}
	gpu, local, recent := got.Items[0], got.Items[1], got.Items[2]
	if !gpu.Active || gpu.Step != 2 || gpu.Total != 5 || gpu.Series["valid/auc"][0] != .82 || local.Step != 57 || local.Total != 100 || len(local.Series["train/loss"]) != 48 || local.Series["train/loss"][47] != 0.125 || recent.Active || recent.Series["test/recall@10"][0] != 0.6 {
		t.Fatal(got)
	}
}

func TestActivityUsesSnapshotVisibility(t *testing.T) {
	item := activityItem{Series: map[string][]float64{}}
	job := Job{Phase: "train", State: "trained"}
	job.Plan.Snapshot = &Snapshot{}
	// Valid in a regular run but outside the grant for a fixed snapshot.
	job.Metrics = metrics{"train/auc": .98, "train/loss": .25}
	job.Torch = &TorchProgress{Epochs: []metrics{{"epoch": 3, "valid/auc": 2}}}
	item.readCluster(job)
	if !item.Snapshot || len(item.Series) != 0 || item.Step != 0 {
		t.Fatalf("unexpected snapshot metrics: %+v", item)
	}
	job.Metrics = metrics{"train/loss": .25}
	job.Torch.Epochs[0]["valid/auc"] = 0
	item.readCluster(job)
	if len(item.Series["valid/auc"]) != 1 || item.Series["valid/auc"][0] != 0 || item.Step != 3 {
		t.Fatalf("zero is a reported value: %+v", item)
	}
}
