package graph

import (
	"math"
	"strings"
)

// Only the fixed MLP's aggregate metrics may be persisted or sent to Studio.
// In particular, a GPU response must not turn a subject key into a metric name.
func snapshotMetrics(m metrics, epoch bool) bool {
	for k, v := range m {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return false
		}
		switch k {
		case "train/loss", "gpu_memory_mb":
		case "epoch", "lr", "elapsed_ms", "rows_per_second", "grad_norm":
			if !epoch {
				return false
			}
		case "epochs", "best_epoch", "train/positives", "train/negatives", "train/actual_ratio", "parameters",
			"rows", "train_rows", "valid_rows", "test_rows", "total_ms":
			if epoch {
				return false
			}
		default:
			split, name, ok := strings.Cut(k, "/")
			if !ok || split != "valid" && (epoch || split != "test") {
				return false
			}
			switch name {
			case "labeled", "tp", "fp", "tn", "fn":
				if math.Trunc(v) != v {
					return false
				}
			case "maturity", "accuracy", "precision", "recall", "f1", "brier", "ece", "auc":
				if v > 1 {
					return false
				}
			case "loss", "logloss", "primary_loss":
			default:
				return false
			}
		}
	}
	return true
}

// All registered snapshot rows have a mature binary target and unit weight.
// AUC may be absent when only one class is present in a holdout.
func snapshotFold(m metrics, prefix string, count int) bool {
	for _, field := range []string{"loss", "tp", "fn", "tn", "fp"} {
		if _, ok := m[prefix+field]; !ok {
			return false
		}
	}
	return count > 0 && m[prefix+"labeled"] == float64(count) && m[prefix+"maturity"] == 1 &&
		m[prefix+"tp"]+m[prefix+"fn"]+m[prefix+"tn"]+m[prefix+"fp"] == float64(count)
}

func (j *record) snapshotProgress(p *TorchProgress) bool {
	best := 0
	for i, m := range p.Epochs {
		if !snapshotMetrics(m, true) || !snapshotFold(m, "valid/", j.Plan.Folds["valid"]) ||
			m["lr"] != j.Plan.Config.Params.LearningRate || i > 0 && m["elapsed_ms"] < p.Epochs[i-1]["elapsed_ms"] {
			return false
		}
		// Match runner.fit's minimum improvement rule, including ties.
		if best == 0 || m["valid/loss"] < p.Epochs[best-1]["valid/loss"]-j.Plan.Config.Params.Tolerance {
			best = i + 1
		}
	}
	return p.Best == best
}

func (j *record) snapshotSummary(m metrics, p *TorchProgress) bool {
	v := j.Plan.Snapshot
	if v == nil || !j.validProgress(p, true) || !snapshotMetrics(m, false) ||
		!snapshotFold(m, "valid/", v.Folds["valid"]) || !snapshotFold(m, "test/", v.Folds["test"]) {
		return false
	}
	pos, neg := m["train/positives"], m["train/negatives"]
	loss, ok := m["train/loss"]
	return ok && loss == p.Epochs[p.Best-1]["train/loss"] &&
		m["gpu_memory_mb"] > 0 && m["epochs"] == float64(len(p.Epochs)) && m["best_epoch"] == float64(p.Best) &&
		pos > 0 && neg > 0 && pos+neg == float64(v.Folds["train"]) &&
		pos+m["valid/tp"]+m["valid/fn"]+m["test/tp"]+m["test/fn"] == float64(v.Positive) &&
		neg+m["valid/tn"]+m["valid/fp"]+m["test/tn"]+m["test/fp"] == float64(v.Negative)
}
