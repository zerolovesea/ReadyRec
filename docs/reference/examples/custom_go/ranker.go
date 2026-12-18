// Package custom 演示进程内二分类精排。调用方先确认曝光标签成熟并按冻结列序归一化。
// 该算例仅处理能整批装入内存的小样本。
package custom

import (
	"errors"
	"math"
)

// Name 是模型目录和任务配置共享的稳定标识。
const Name = "custom_lr"

// Version 标识实现版本。输入语义或权重布局改变时须递增。
const Version = 1

// Sample 包含同一条曝光的稠密特征和已成熟的二元标签。
type Sample struct {
	X []float64
	Y int
}

// Model 保存拟合参数及对应的特征签名。加载后按只读方式共享。
type Model struct {
	FeatureDigest string
	Weights       []float64
	Bias          float64
}

// Pair 通过批内唯一的非负 Index 将候选与推理分数对应。
type Pair struct {
	Index int
	X     []float64
}

// Result 保留请求中的索引，Logits 只含一个未经校准的分数。
type Result struct {
	Index  int       `json:"pair_index"`
	Logits []float64 `json:"logits"`
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func (m Model) score(x []float64) (float64, error) {
	if len(x) == 0 || len(x) != len(m.Weights) {
		return 0, errors.New("invalid feature width")
	}
	z := m.Bias
	for j, v := range x {
		z += v * m.Weights[j]
	}
	if !finite(z) {
		return 0, errors.New("nonfinite score")
	}
	return z, nil
}

// Fit 使用固定学习率拟合逻辑回归，要求样本同时包含正负两类。
// digest 由调用方按特征定义和列序生成，推理时须提供同一签名。
func Fit(rows []Sample, digest string, epochs int) (Model, error) {
	if digest == "" || epochs < 1 || epochs > 200 || len(rows) == 0 {
		return Model{}, errors.New("invalid training input")
	}
	m := Model{FeatureDigest: digest, Weights: make([]float64, len(rows[0].X))}
	var seen [2]bool
	for _, r := range rows {
		if r.Y != 0 && r.Y != 1 {
			return Model{}, errors.New("invalid label")
		}
		seen[r.Y] = true
	}
	if !seen[0] || !seen[1] {
		return Model{}, errors.New("both labels required")
	}
	for epoch := 0; epoch < epochs; epoch++ {
		grad := make([]float64, len(m.Weights))
		intercept := 0.0
		for _, r := range rows {
			z, err := m.score(r.X)
			if err != nil {
				return Model{}, err
			}
			g := 1/(1+math.Exp(-z)) - float64(r.Y)
			for j, v := range r.X {
				grad[j] += g * v
			}
			intercept += g
		}
		rate := 0.1 / float64(len(rows))
		for j, g := range grad {
			m.Weights[j] -= rate * g
			if !finite(m.Weights[j]) {
				return Model{}, errors.New("nonfinite weights")
			}
		}
		m.Bias -= rate * intercept
	}
	return m, nil
}

// Rank 按输入顺序返回分数。签名不一致、索引重复或数值非法时整批失败，
// 避免调用方用不完整的分数覆盖已有候选池。
func (m Model) Rank(pairs []Pair, digest string) ([]Result, error) {
	if digest == "" || m.FeatureDigest != digest {
		return nil, errors.New("feature mismatch")
	}
	out := make([]Result, 0, len(pairs))
	seen := make(map[int]bool)
	for _, p := range pairs {
		if p.Index < 0 || seen[p.Index] {
			return nil, errors.New("invalid pair index")
		}
		seen[p.Index] = true
		z, err := m.score(p.X)
		if err != nil {
			return nil, err
		}
		out = append(out, Result{p.Index, []float64{z}})
	}
	return out, nil
}
