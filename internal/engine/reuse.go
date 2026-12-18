package engine

import (
	"context"
	"encoding/json"
	"maps"

	"readyrec/internal/dataset"
)

// BehaviorRef 是已选定的原始召回池及冻结训练报告。只有封存证据完整时才允许重组。
type BehaviorRef struct {
	Digest         string
	Implementation json.RawMessage
	branch         string
	report         map[string]any
}

func mismatch() error {
	return dataset.Problem("MODEL_SIGNATURE_MISMATCH", "原训练签名与所选模型或候选不一致，请提供新训练数据")
}

// SelectBehavior 只做签名选择，不拟合。省略实现时优先继承默认场景；否则必须能唯一确定原实现。
func SelectBehavior(s Strategy, report json.RawMessage, trainer Trainer) (*BehaviorRef, error) {
	branch := ""
	for _, b := range s.Recall {
		if b.Name == "transition_count" || b.Name == "next_item_v1" {
			branch = b.Name
		}
	}
	if branch == "" {
		return nil, nil
	}
	var previous struct {
		Scenes []struct {
			Name     string         `json:"scene"`
			Digest   string         `json:"training_digest"`
			Training map[string]any `json:"training"`
		} `json:"scene_reports"`
	}
	if json.Unmarshal(report, &previous) != nil {
		return nil, mismatch()
	}
	var requested any
	if len(s.NextModel) > 0 {
		raw := s.NextModel
		if trainer != nil {
			normalized, _, err := trainer.Resolve(raw)
			if err != nil {
				return nil, err
			}
			raw = normalized
		}
		if json.Unmarshal(raw, &requested) != nil {
			return nil, mismatch()
		}
	}
	var selected *BehaviorRef
	for _, scene := range previous.Scenes {
		if scene.Training == nil {
			continue
		}
		torch, learned := scene.Training["torch"].(map[string]any)
		if (branch == "next_item_v1") != learned {
			continue
		}
		if len(scene.Digest) != 64 {
			return nil, mismatch()
		}
		candidate := &BehaviorRef{Digest: scene.Digest, branch: branch, report: scene.Training}
		if learned {
			if torch["training_digest"] != scene.Digest || torch["model"] != branch || torch["implementation"] == nil {
				return nil, mismatch()
			}
			if requested != nil && dataset.Digest(requested) != dataset.Digest(torch["implementation"]) {
				continue
			}
			raw, err := json.Marshal(torch["implementation"])
			if err != nil {
				return nil, mismatch()
			}
			candidate.Implementation = raw
		}
		if scene.Name == "default" {
			return candidate, nil
		}
		if selected != nil && selected.Digest != candidate.Digest {
			return nil, mismatch()
		}
		selected = candidate
	}
	if selected == nil {
		return nil, dataset.Problem("RETRAIN_REQUIRED", "原版本没有匹配的行为池，请保留原模型或提供新的训练数据")
	}
	return selected, nil
}

// Remix 根据经过完整性核验的原始行为池重新融合。该入口不接收 Trainer，
// 因此即使权重或种子缺失也不能回退到重新训练。
func Remix(ctx context.Context, d *dataset.Snapshot, strategy json.RawMessage, previous map[string]dataset.Item, ref *BehaviorRef, pools map[string]Pools, weights map[string][]byte) (*BuildResult, error) {
	if ref == nil {
		return nil, mismatch()
	}
	reuse := &fitted{digest: ref.Digest, report: maps.Clone(ref.report), ids: map[string][]string{}, weights: weights[ref.Digest]}
	reuse.report["reused"] = true
	reason := "OFTEN_NEXT"
	if ref.branch == "next_item_v1" {
		reason = "LEARNED_NEXT"
		if len(reuse.weights) == 0 {
			return nil, mismatch()
		}
	}
	for id, item := range d.Items {
		if !item.Active {
			continue
		}
		list, ok := pools[id][ref.Digest]
		if !ok || len(list) > poolSize {
			return nil, mismatch()
		}
		seen := map[string]bool{}
		for _, c := range list {
			if !d.Items[c.ItemID].Active || seen[c.ItemID] || c.ItemID == id || c.Reason != reason {
				return nil, mismatch()
			}
			seen[c.ItemID] = true
			reuse.ids[id] = append(reuse.ids[id], c.ItemID)
		}
	}
	return build(ctx, d, strategy, nil, previous, fits{reuse: reuse, reuseBranch: ref.branch})
}
