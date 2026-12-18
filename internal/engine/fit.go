package engine

import (
	"context"
	"encoding/json"
	"maps"

	"readyrec/internal/dataset"
)

// Trainer 只接收训练和验证索引，不得获取原始编号或测试答案。使用前通过 Resolve 确认环境和完整参数。
type Trainer interface {
	Resolve(raw json.RawMessage) (implementation json.RawMessage, runtime string, err error)
	Fit(ctx context.Context, input TrainingInput) (Trained, error)
}

// TrainingInput 的整数对形状为 [行数,2]，词表按业务编号字节序排列，索引从零开始。
type TrainingInput struct {
	Format         int             `json:"format"`
	Model          string          `json:"model"`
	Implementation json.RawMessage `json:"implementation"`
	Digest         string          `json:"training_digest"`
	Count          int             `json:"n_items"`
	Train          [][2]int        `json:"train"`
	Valid          [][2]int        `json:"valid"`
}

// Trained 包含已重载验证的权重、训练轮次及每个已知种子的有序目标索引。
type Trained struct {
	Weights   []byte
	Epoch     int
	Loss      float64
	Neighbors map[int][]int
}

func (s *samples) indices(pairs []pair) [][2]int {
	idx := map[string]int{}
	for i, id := range s.vocab {
		idx[id] = i
	}
	result := make([][2]int, len(pairs))
	for i, p := range pairs {
		result[i] = [2]int{idx[p.Seed], idx[p.Target]}
	}
	return result
}

type fitted struct {
	report  map[string]any
	digest  string
	ids     map[string][]string
	weights []byte
}

type fits struct {
	reuse       *fitted
	reuseBranch string
	samples     *samples
	trainer     Trainer
	cache       map[string]*fitted
}

func (f *fits) fit(ctx context.Context, d *dataset.Snapshot, branch string, s Strategy) (*fitted, error) {
	if branch == "" {
		return nil, nil
	}
	if f.reuse != nil {
		if branch != f.reuseBranch {
			return nil, mismatch()
		}
		return f.reuse, nil
	}
	if f.samples == nil {
		var err error
		f.samples, err = split(d)
		if err != nil {
			return nil, err
		}
	}
	sample := f.samples
	var spec json.RawMessage
	var runtime string
	if branch == "next_item_v1" {
		if f.trainer == nil {
			return nil, dataset.Problem("TRAINING_UNAVAILABLE", "请配置通过自检的 CPU 训练环境")
		}
		var err error
		spec, runtime, err = f.trainer.Resolve(s.NextModel)
		if err != nil {
			return nil, err
		}
	}
	digest := dataset.Digest([]any{"session-split-v1", branch, d.CatalogDigest, sample.vocab, sample.train, sample.valid, spec, runtime})
	if old, ok := f.cache[digest]; ok {
		return old, nil
	}
	result := &fitted{report: maps.Clone(sample.report), digest: digest, ids: sample.counts}
	if branch == "next_item_v1" {
		input := TrainingInput{Format: 1, Model: branch, Implementation: spec, Digest: digest, Count: len(sample.vocab), Train: sample.indices(sample.train), Valid: sample.indices(sample.valid)}
		output, err := f.trainer.Fit(ctx, input)
		if err != nil {
			return nil, err
		}
		result.ids = map[string][]string{}
		for seed, items := range output.Neighbors {
			if seed < 0 || seed >= len(sample.vocab) {
				return nil, dataset.Problem("INVALID_ARTIFACT", "模型输出的种子超出词表")
			}
			for _, i := range items {
				if i < 0 || i >= len(sample.vocab) {
					return nil, dataset.Problem("INVALID_ARTIFACT", "模型输出的目标超出词表")
				}
				id := sample.vocab[seed]
				result.ids[id] = append(result.ids[id], sample.vocab[i])
			}
		}
		result.weights = output.Weights
		result.report["torch"] = map[string]any{"model": branch, "implementation": spec, "training_digest": digest, "device": "cpu", "best_epoch": output.Epoch, "validation_loss": output.Loss, "metrics": metrics(sample.test, result.ids)}
	}
	f.cache[digest] = result
	return result, nil
}
