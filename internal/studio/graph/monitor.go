package graph

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

type result struct {
	Torch      *TorchProgress `json:"torch,omitempty"`
	ID         string         `json:"id"`
	Phase      string         `json:"phase"`
	Attempt    string         `json:"attempt"`
	App        string         `json:"app"`
	Metrics    metrics        `json:"metrics"`
	Model      string         `json:"model_digest"`
	Output     string         `json:"output_digest"`
	SQL        string         `json:"sql"`
	Rows       [][]string     `json:"rows"`
	Benchmarks []metrics      `json:"benchmarks"`
	Delivery   string         `json:"delivery_id"`
}

// Progress and final receipts use the same constraints. A later snapshot
// may append samples, but cannot revise one already observed.
func (j *record) samplesValid(results []metrics) bool {
	if len(results) > 27 || len(results) < len(j.Benchmarks) {
		return false
	}
	seen := map[[3]int]bool{}
	for i, b := range results {
		if i < len(j.Benchmarks) && !maps.Equal(j.Benchmarks[i], b) {
			return false
		}
		for _, field := range []string{"rows", "algorithm", "round", "subjects", "result_rows", "empty", "short", "total_ms", "features_ms", "fit_ms", "predict_ms", "tasks"} {
			v, ok := b[field]
			if !ok || v < 0 || math.Trunc(v) != v {
				return false
			}
		}
		key := [3]int{int(b["rows"]), int(b["algorithm"]), int(b["round"])}
		if !slices.Contains([]int{100000, 1000000, 1800000}, key[0]) || key[1] > 2 || key[2] < 1 || key[2] > 3 || seen[key] ||
			!j.coverageValid(b) || b["total_ms"] <= 0 || b["tasks"] <= 0 {
			return false
		}
		seen[key] = true
	}
	return true
}

func (j *record) predictionLimit() int {
	if j.candidates != nil && !j.candidates.Final {
		return j.candidates.Limit
	}
	return max(1, j.Plan.Config.Params.TopK)
}

func (j *record) coverageValid(m metrics) bool {
	n, empty, short, count := m["subjects"], m["empty"], m["short"], m["result_rows"]
	k := float64(j.predictionLimit())
	intermediate := j.candidates != nil && !j.candidates.Final
	return n >= 1 && empty >= 0 && (empty < n || intermediate && empty == n) && short >= empty && short <= n &&
		count >= n-empty && count <= (n-empty)*k &&
		math.Trunc(n) == n && math.Trunc(count) == count && math.Trunc(empty) == empty && math.Trunc(short) == short
}

func (j *record) validPrediction(row []string) bool {
	if len(row) != 5 || row[0] == "" || row[4] == "" {
		return false
	}
	rank, err := strconv.Atoi(row[2])
	if err != nil || rank < 1 || rank > j.predictionLimit() {
		return false
	}
	if (j.Plan.Config.Params.TopK > 0) != (row[1] != "") {
		return false
	}
	score, err := strconv.ParseFloat(row[3], 64)
	return err == nil && !math.IsNaN(score) && !math.IsInf(score, 0)
}

func (j *record) validApp(id string) bool {
	if snap := j.Plan.Snapshot; snap != nil {
		return appRE.MatchString(id) && id == snap.App && (j.AttemptApp == "" || j.AttemptApp == id)
	}
	return appRE.MatchString(id) && (j.AttemptApp == id || (j.AttemptApp == "" && !slices.Contains(j.Applications, id)))
}
func (j *record) app(id string) {
	if j.AttemptApp == "" {
		j.AttemptApp = id
		j.RemoteSeen = true
		if j.Plan.Snapshot != nil {
			j.Applications = []string{id}
			j.log("特征快照来源 · " + id)
			return
		}
		j.Applications = append(j.Applications, id)
		j.log("已分配 " + id)
	}
}
func (j *record) accept(out result) error {
	invalid := errors.New("集群凭证或封存结果不匹配")
	if !j.active() || out.ID != j.ID || out.Attempt != j.Attempt || out.Phase != j.Phase || !j.validApp(out.App) || out.Metrics["total_ms"] <= 0 {
		return invalid
	}
	m := out.Metrics
	if j.Plan.Snapshot != nil && (j.Phase != "train" || out.Output != "" || out.Delivery != "" || out.SQL != "" ||
		len(out.Rows) > 0 || len(out.Benchmarks) > 0 || !j.snapshotSummary(m, out.Torch)) {
		return invalid
	}
	for k, v := range m {
		if math.IsNaN(v) || math.IsInf(v, 0) || len(k) > 120 {
			return invalid
		}
	}
	switch j.Phase {
	case "train":
		if !hashRE.MatchString(out.Model) || m["train_rows"] == 0 || m["rows"] != m["train_rows"]+m["valid_rows"]+m["test_rows"] || m["rows"] > float64(j.Plan.Rows) {
			return invalid
		}
		for _, name := range []string{"train", "valid", "test"} {
			v, exists := m[name+"_rows"]
			if !exists || v < 0 || math.Trunc(v) != v || (j.Plan.Folds != nil && float64(j.Plan.Folds[name]) != v) {
				return invalid
			}
		}
		if j.Plan.selection() {
			count := 0
			width := len(j.Plan.Columns)
			for idx := range j.Plan.Columns {
				selected, ok := m["train/selected_"+strconv.Itoa(idx)]
				if !ok || (selected != 0 && selected != 1) {
					return invalid
				}
				count += int(selected)
			}
			if count == 0 || float64(count) != m["train/selected"] || m["train/retention"] != float64(count)/float64(width) {
				return invalid
			}
		}
		if j.Plan.GPU != nil {
			if !j.validProgress(out.Torch, true) || m["epochs"] != float64(len(out.Torch.Epochs)) || m["best_epoch"] != float64(out.Torch.Best) {
				return invalid
			}
			j.Torch = out.Torch
		}
		j.TrainID = j.Attempt
		j.ModelDigest = out.Model
		j.Digest = out.Model
		j.State = "trained"
	case "predict":
		if out.Model != j.ModelDigest || !hashRE.MatchString(out.Output) || !j.coverageValid(m) || m["subjects"] > j.Metrics["rows"] || len(out.Rows) != int(min(10, m["result_rows"])) {
			return invalid
		}
		for _, row := range out.Rows {
			if !j.validPrediction(row) {
				return invalid
			}
		}
		j.PredictID = j.Attempt
		j.OutputDigest = out.Output
		j.Digest = out.Output
		j.State = "predicted"
		j.Preview = out.Rows
	case "deliver", "check":
		if out.Output != j.OutputDigest || out.Delivery != j.DeliveryID || m["result_rows"] != j.Metrics["result_rows"] || m["subjects"] != j.Metrics["subjects"]-j.Metrics["empty"] || len(out.Rows) != int(min(10, m["result_rows"])) || out.SQL == "" || out.SQL != j.previewSQL() {
			return invalid
		}
		for i, row := range out.Rows {
			if len(row) != 8 || i >= len(j.Preview) || !slices.Equal(j.Preview[i], row[:5]) || row[5] != j.TrainID || row[6] != j.PredictID || row[7] != strconv.Itoa(j.Generation) {
				return invalid
			}
		}
		j.Receipt = &Receipt{j.Destination, j.DeliveryID, out.SQL, int64(m["result_rows"]), int64(m["subjects"]), out.Rows, time.Now().UTC()}
		j.State = "delivered"
	case "benchmark":
		if len(out.Benchmarks) != 27 {
			return invalid
		}
		if !j.samplesValid(out.Benchmarks) {
			return invalid
		}
		j.Benchmarks = out.Benchmarks
		j.State = "benchmarked"
	default:
		return invalid
	}
	j.app(out.App)
	if j.Phase == "predict" && m["tasks"] > 0 {
		n := j.Metrics["tasks"]
		m["mean_task_ms"] = (j.Metrics["mean_task_ms"]*n + m["mean_task_ms"]*m["tasks"]) / (n + m["tasks"])
	}
	for k, v := range m {
		if j.Phase == "deliver" || j.Phase == "check" {
			j.Metrics[j.Phase+"_"+k] = v
			continue
		}
		if j.Phase == "predict" && slices.Contains([]string{"total_ms", "spill_bytes", "retries", "tasks", "shuffle_read_bytes", "shuffle_write_bytes", "executor_cpu_ms"}, k) {
			j.Metrics[k] += v
			continue
		}
		if j.Phase == "predict" && (strings.HasPrefix(k, "peak_") || k == "max_task_ms") {
			j.Metrics[k] = max(v, j.Metrics[k])
			continue
		}
		j.Metrics[k] = v
	}
	j.Error = ""
	j.log("已核实 " + j.Phase + " · " + out.App)
	return nil
}
func (j *record) observe(response string) {
	if !j.active() {
		return
	}
	if j.isNodePhase() {
		j.observeNode(response)
		return
	}
	j.RemoteSeen = true
	for _, line := range strings.Split(response, "\n") {
		tag, arg, _ := strings.Cut(line, " ")
		switch tag {
		case "APP":
			if !j.validApp(arg) {
				j.State, j.Error = "unknown", "应用编号与本次登记不一致"
				return
			}
			j.app(arg)
		case "TORCH":
			var p TorchProgress
			if j.Phase == "train" && json.Unmarshal([]byte(arg), &p) == nil && j.validProgress(&p, false) {
				j.Torch = &p
			}
		case "STEP":
			if arg == "gpu" && j.Plan.GPU != nil {
				text := "PyTorch · GPU 训练与验证"
				if j.Phase == "predict" {
					text = "PyTorch · GPU 重载权重并推理"
				}
				if j.Stage != text {
					j.Stage = text
					j.log(text)
				}
				continue
			}

			// Only show known stages. Driver logs can contain private paths.
			text := map[string]string{"features": "构建特征并核对时间切分", "fit": "拟合模型并评估", "predict": "重载模型并校验名单", "check": "核对原始分区", "deliver": "校验并登记 Hive 分区", "benchmark": "串行测量三组负载"}[arg]
			if text != "" && j.Stage != text && (arg == j.Phase || (j.Phase == "train" && (arg == "features" || arg == "fit"))) {
				j.Stage = text
				j.log(text)
			}
		case "RESULT":
			if j.Cancel {
				j.State, j.Error = "cancelled", "已取消，未采纳迟到的结果"
				j.log(j.Error)
				return
			}
			var out result
			if json.Unmarshal([]byte(arg), &out) != nil || j.accept(out) != nil {
				j.State = "unknown"
				j.Error = "回执与本次提交不一致，保留原号对账"
			}
			return
		case "PROGRESS":
			var results []metrics
			if j.Phase == "benchmark" && json.Unmarshal([]byte(arg), &results) == nil && len(results) > len(j.Benchmarks) && j.samplesValid(results) {
				j.Benchmarks = results
				j.log("已完成容量采样 " + strconv.Itoa(len(results)) + " / 27")
			}
		case "STOP":
			if arg == "unknown" {
				j.State = "unknown"
				j.Error = "等待确认原应用终态"
				return
			}
			j.State = "failed"
			j.Error = map[string]string{"gpu": "GPU 执行或交换校验失败，请检查设备、样本及模型绑定", "input": "快照或执行环境已改变，无法下发", "compile": "提交端编译失败", "features": "特征执行或跨引擎对照失败", "fit": "训练失败，请核对输入与参数", "predict": "模型重载或名单校验失败", "deliver": "请按原交付号核实授权表与分区", "check": "未能完成独立分区回查", "timeout": "已超过本次执行时限", "cancelled": "作业已取消", "benchmark": "容量实测未完整通过"}[arg]
			if j.Error == "" {
				j.Error = "应用启动失败，请核对提交端日志"
			}
			if arg == "cancelled" {
				j.State = "cancelled"
			}
			j.log(j.Error)
		case "UNKNOWN":
			j.State = "unknown"
			j.Error = "提交端未返回终态，正在按原号核对"
		case "RUNNING":
			if j.State == "unknown" {
				j.State = map[string]string{"train": "training", "predict": "predicting", "deliver": "writing", "check": "checking", "benchmark": "benchmarking"}[j.Phase]
				j.Error = ""
			}
		}
	}
}

// watch is called with the service mutex held, or during initial registration.
// The gateway owns the process. A local restart only observes the same attempt.
func (s *service) watch(project string, j record, resuming bool) {
	s.active = j.ID
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		mode := "submit"
		if resuming {
			mode = "status"
		}
		for s.ctx.Err() == nil {
			var payload []byte
			node, err := j.workerRecord()
			if err == nil && mode == "submit" && j.Plan.Snapshot == nil {
				payload, err = s.bundle(s.ctx, project, node)
			}
			var reply string
			if err == nil {
				reply, err = s.invokeHybrid(s.ctx, project, node, mode, payload)
			} else {
				reply = "STOP input"
				err = nil
			}
			if s.ctx.Err() != nil {
				return
			}
			s.mu.Lock()
			var latest record
			if s.st.Get(s.ctx, project, kind, j.ID, &latest) == nil && latest.Attempt == j.Attempt {
				if j.AttemptApp != "" && latest.AttemptApp == "" {
					latest.AttemptApp, latest.RemoteSeen = j.AttemptApp, true
				}
				j = latest
				if j.isNodePhase() {
					// observeNode may advance the cursor. Keep the persisted
					// checkpoint intact if the transaction has to be retried.
					j.NodeRuns = slices.Clone(latest.NodeRuns)
					j.Artifacts = slices.Clone(latest.Artifacts)
				}
				before := digest(j)
				switch {
				case err != nil:
					j.State = "unknown"
					j.Error = "提交节点暂不可达，等待按原尝试号核对"
				case reply == "MISSING" && j.Cancel && !j.RemoteSeen && j.AttemptApp == "":
					j.observe("STOP cancelled")
				case reply == "MISSING":
					if mode != "submit" && !j.Cancel && !j.RemoteSeen && j.AttemptApp == "" {
						mode = "resend"
					} else {
						j.State = "unknown"
						j.Error = "未找到原任务登记，请保留现场"
					}
				default:
					j.observe(reply)
				}
				if j.isNodePhase() && j.State == "unknown" && j.boundNodes() {
					j.NodeRuns[j.Cursor].State, j.NodeRuns[j.Cursor].Error = j.State, j.Error
				}
				if before != digest(j) {
					if j.State != latest.State || j.Attempt != latest.Attempt {
						j.Revision++
					}
					j.Updated = time.Now().UTC()
					if s.st.Put(s.ctx, project, kind, j.ID, j) != nil {
						j = latest
					}
				}
				if j.Attempt != latest.Attempt {
					mode = "submit"
					s.mu.Unlock()
					continue
				}
				if !j.active() {
					s.active = ""
					s.mu.Unlock()
					return
				}
			}
			s.mu.Unlock()
			mode = map[bool]string{true: "submit", false: "status"}[mode == "resend"]
			if j.Cancel {
				mode = "cancel"
			}
			delay := 5 * time.Second
			if j.isNodePhase() || j.Plan.GPU != nil && strings.HasPrefix(j.Stage, "PyTorch") {
				delay = 2 * time.Second
			}
			if j.Phase == "benchmark" {
				delay = 10 * time.Second
			}
			if err != nil {
				delay = 15 * time.Second
			}
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(delay):
			}
		}
	}()
}

func (j *record) validProgress(p *TorchProgress, final bool) bool {
	g := j.Plan.GPU
	if g == nil || p == nil || p.Device != g.Device || p.Version != g.Version || len(p.Epochs) > j.Plan.Config.Params.Epochs || p.Best < 0 || p.Best > len(p.Epochs) || (final || len(p.Epochs) > 0) && p.Best == 0 {
		return false
	}
	if j.Torch != nil && len(j.Torch.Epochs) > len(p.Epochs) {
		return false
	}
	for i, e := range p.Epochs {
		if e["epoch"] != float64(i+1) || e["gpu_memory_mb"] <= 0 || e["lr"] < 0 || len(e) > 120 {
			return false
		}
		if j.Torch != nil && i < len(j.Torch.Epochs) && !maps.Equal(j.Torch.Epochs[i], e) {
			return false
		}
		for _, k := range []string{"train/loss", "valid/loss", "lr", "elapsed_ms"} {
			if _, ok := e[k]; !ok {
				return false
			}
		}
		for k, v := range e {
			if len(k) > 120 || math.IsNaN(v) || math.IsInf(v, 0) {
				return false
			}
		}
	}
	return j.Plan.Snapshot == nil || j.snapshotProgress(p)
}
