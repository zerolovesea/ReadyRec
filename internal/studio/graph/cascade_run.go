package graph

import (
	"errors"
	"maps"
	"slices"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/trainer"
)

// One durable attempt per node. The next attempt is persisted before submit,
// so a restart can reconcile MISSING without replaying a completed predecessor.
func (j *record) isNodePhase() bool {
	return j.Plan.Cascade != nil && (j.Phase == "train" || j.Phase == "predict")
}

func (j *record) beginNodes(retry bool) {
	if !retry {
		j.Cursor = 0
		if j.Phase == "train" {
			j.Artifacts = make([]nodeArtifact, len(j.Plan.Cascade.Nodes))
			j.NodeRuns = make([]NodeRun, len(j.Artifacts))
			for i, n := range j.Plan.Cascade.Nodes {
				j.NodeRuns[i] = NodeRun{ID: n.ID, State: "queued", Metrics: metrics{}}
			}
		} else {
			for i := range j.NodeRuns {
				j.NodeRuns[i].State = "queued"
			}
		}
	}
	run := &j.NodeRuns[j.Cursor]
	run.State, run.App, run.Error = j.State, "", ""
	if j.Phase == "train" {
		run.Torch = nil
		run.Metrics = metrics{}
	}
	j.log("节点 " + run.ID + " · " + j.Phase + " · " + j.Attempt + " · YARN default")
}

func (j *record) modelSet() string {
	parts := []string{j.Plan.Digest}
	seen := map[string]bool{}
	for i, n := range j.Plan.Cascade.Nodes {
		a := j.Artifacts[i]
		if !idRE.MatchString(a.Train) || !hashRE.MatchString(a.Model) || seen[a.Train] {
			return ""
		}
		seen[a.Train] = true
		parts = append(parts, n.ID, a.Train, a.Model)
	}
	return digest(parts)
}

func (j *record) boundNodes() bool {
	if j.Plan.Cascade == nil {
		return true
	}
	nodes := j.Plan.Cascade.Nodes
	if j.Plan.Snapshot != nil || j.Plan.sealed() != j.Plan.Digest || len(nodes) < 2 || len(nodes) != len(j.Artifacts) || len(nodes) != len(j.NodeRuns) || j.Cursor < 0 || j.Cursor >= len(nodes) {
		return false
	}
	for i, n := range nodes {
		if n.ID != j.NodeRuns[i].ID || trainer.IsTorch(n.Config.Algorithm) != (j.Plan.NodeGPUs[n.ID] != nil) {
			return false
		}
	}
	if j.Phase != "train" || j.State == "trained" || j.State == "approved" || j.State == "rejected" {
		if j.ModelDigest == "" || j.ModelDigest != j.modelSet() || j.TrainID != j.Artifacts[len(nodes)-1].Train {
			return false
		}
	}
	if j.Phase == "deliver" || j.Phase == "check" || j.State == "predicted" || j.State == "published" {
		last := j.Artifacts[len(nodes)-1]
		if j.PredictID != last.Predict || j.OutputDigest != last.Output || j.Digest != last.Output || j.Cursor != len(nodes)-1 {
			return false
		}
		seen := make(map[string]bool, 2*len(nodes))
		for i, a := range j.Artifacts {
			if j.NodeRuns[i].State != "predicted" || !idRE.MatchString(a.Predict) || !hashRE.MatchString(a.Output) || a.Predict == a.Train || seen[a.Predict] || seen[a.Train] {
				return false
			}
			seen[a.Train], seen[a.Predict] = true, true
		}
	}
	return true
}

func (j record) workerRecord() (record, error) {
	invalid := errors.New("编排与节点封存记录不一致")
	if !j.boundNodes() {
		return record{}, invalid
	}
	if !j.isNodePhase() {
		return j, nil
	}
	nodes := j.Plan.Cascade.Nodes
	n := nodes[j.Cursor]
	run := j.NodeRuns[j.Cursor]
	a := j.Artifacts[j.Cursor]
	j.Plan = j.Plan.nodePlan(n)
	artifacts := j.Artifacts
	j.NodeRuns, j.Artifacts = nil, nil
	j.TrainID, j.ModelDigest = a.Train, a.Model
	j.Metrics, j.Torch = maps.Clone(run.Metrics), run.Torch
	j.Applications = slices.Clone(j.Applications)
	j.Logs = nil
	if j.Phase == "predict" {
		step := &candidateStep{ID: n.ID, Stage: n.Stage, Limit: n.Limit, Final: j.Cursor == len(nodes)-1, Diversity: n.Diversity, Inputs: []edgeArtifact{}}
		for _, id := range n.Inputs {
			k := slices.IndexFunc(nodes[:j.Cursor], func(v CascadeNode) bool { return v.ID == id })
			if k < 0 {
				return record{}, invalid
			}
			prev := artifacts[k]
			if !idRE.MatchString(prev.Predict) || !hashRE.MatchString(prev.Output) {
				return record{}, invalid
			}
			step.Inputs = append(step.Inputs, edgeArtifact{id, prev.Predict, prev.Output, nodes[k].Weight})
		}
		j.candidates = step
	}
	return j, nil
}

func (j *record) observeNode(reply string) {
	current, err := j.workerRecord()
	if err != nil {
		j.State, j.Error = "unknown", err.Error()
		return
	}
	current.observe(reply)
	run := &j.NodeRuns[j.Cursor]
	a := &j.Artifacts[j.Cursor]
	run.Metrics, run.Torch, run.App, run.State, run.Error = current.Metrics, current.Torch, current.AttemptApp, current.State, current.Error
	j.RemoteSeen, j.AttemptApp, j.Applications = current.RemoteSeen, current.AttemptApp, current.Applications
	j.State, j.Stage, j.Error = current.State, current.Stage, current.Error
	for _, line := range current.Logs {
		j.Logs = append(j.Logs, line)
	}
	if len(j.Logs) > 100 {
		j.Logs = j.Logs[len(j.Logs)-100:]
	}
	switch current.State {
	case "trained":
		a.Train, a.Model = current.TrainID, current.ModelDigest
		run.TrainApp = run.App
	case "predicted":
		a.Predict, a.Output = current.PredictID, current.OutputDigest
	default:
		return
	}
	j.log("节点 " + run.ID + " 已完成 · " + run.App)
	if j.Cursor < len(j.NodeRuns)-1 {
		j.Cursor++
		j.Attempt = core.ID("a")
		j.AttemptApp, j.Stage = "", ""
		j.RemoteSeen = false
		j.Started = time.Now().UTC()
		j.State = map[string]string{"train": "training", "predict": "predicting"}[j.Phase]
		j.beginNodes(true)
		return
	}
	if j.Phase == "train" {
		j.TrainID = current.TrainID
		j.ModelDigest = j.modelSet()
		j.Digest = j.ModelDigest
		j.log("全部节点已训练，待审核整图版本")
	} else {
		j.PredictID, j.OutputDigest, j.Digest, j.Preview = current.PredictID, current.OutputDigest, current.OutputDigest, current.Preview
		j.log("全链推理完成，已核对最终名单")
	}
	// Aggregation deliberately excludes standalone model accuracy. A node's
	// own validation candidates are not the end-to-end evaluation population.
	m := metrics{}
	for _, key := range []string{"rows", "train_rows", "valid_rows", "test_rows", "subjects", "empty", "short", "result_rows"} {
		if value, ok := current.Metrics[key]; ok {
			m[key] = value
		}
	}
	for _, r := range j.NodeRuns {
		for _, k := range []string{"total_ms", "tasks", "fit_ms", "features_ms", "predict_ms", "retries", "executor_cpu_ms", "shuffle_read_bytes", "shuffle_write_bytes", "spill_bytes"} {
			if v, ok := r.Metrics[k]; ok {
				m[k] += v
			}
		}
	}
	j.Metrics = m
}
