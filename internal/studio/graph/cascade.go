package graph

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"readyrec/internal/studio/data"
	"readyrec/internal/studio/trainer"
)

// The canvas is a typed DAG over one frozen input. Edges carry candidates at
// inference only. Training never sees the fitted predictions of a predecessor.
type Cascade struct {
	Nodes []CascadeNode `json:"nodes"`
}

// CascadeNode binds one training stage to its upstream inputs.
type CascadeNode struct {
	ID        string         `json:"id"`
	Stage     string         `json:"stage"`
	X         float64        `json:"x"`
	Y         float64        `json:"y"`
	Inputs    []string       `json:"inputs"`
	Weight    float64        `json:"weight"`
	Limit     int            `json:"limit"`
	Diversity float64        `json:"diversity"`
	Config    trainer.Config `json:"config"`
	Executors int            `json:"executors"`
	Cores     int            `json:"cores"`
	Memory    int            `json:"memory_mb"`
}

// NodeRun records the execution state of one cascade stage.
type NodeRun struct {
	ID       string         `json:"id"`
	State    string         `json:"state"`
	App      string         `json:"app,omitempty"`
	TrainApp string         `json:"train_app,omitempty"`
	Metrics  metrics        `json:"metrics"`
	Torch    *TorchProgress `json:"torch,omitempty"`
	Error    string         `json:"error,omitempty"`
}
type nodeArtifact struct {
	Train   string `json:"train"`
	Model   string `json:"model"`
	Predict string `json:"predict"`
	Output  string `json:"output"`
}
type edgeArtifact struct {
	ID      string  `json:"id"`
	Attempt string  `json:"attempt"`
	Output  string  `json:"output_digest"`
	Weight  float64 `json:"weight"`
}
type candidateStep struct {
	ID        string         `json:"id"`
	Stage     string         `json:"stage"`
	Limit     int            `json:"limit"`
	Final     bool           `json:"final"`
	Diversity float64        `json:"diversity"`
	Inputs    []edgeArtifact `json:"inputs"`
}

var nodeID = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_]{0,23}$")
var levels = []string{"recall", "coarse", "rank", "rerank"}

func (n CascadeNode) request(rows int) Request {
	return Request{Config: n.Config, Rows: rows, Executors: n.Executors, Cores: n.Cores, Memory: n.Memory}
}
func supportsCandidates(key string) bool {
	switch key {
	case "popular", "content", "itemcf", "rank_lr", "rank_fm", "rank_mlp":
		return true
	default:
		return trainer.IsTorch(key) && key != "torch_mlp" && key != "torch_regression"
	}
}

// The server determines the execution order. The stage constraint is strict,
// so ordering by stage is a topological sort and rejects every cyclic graph.
func (v *Request) orderCascade() error {
	nodes := v.Cascade.Nodes
	if len(nodes) < 2 || len(nodes) > 12 {
		return errors.New("混合编排需 2–12 个模型节点")
	}
	stages := map[string]int{}
	versions := map[[2]string]bool{}
	for i := range nodes {
		n := &nodes[i]
		if _, used := stages[n.ID]; used || !nodeID.MatchString(n.ID) {
			return errors.New("节点编号无效或重复")
		}
		level := slices.Index(levels, n.Stage)
		if level < 0 || n.Inputs == nil || (len(n.Inputs) == 0) != (level == 0) {
			return fmt.Errorf("%s 仅召回节点可作为起点，其他环节须连接上游", n.ID)
		}
		stages[n.ID] = level
		n.Config = trainer.NormalizeSparkConfig(n.Config)
		c := n.Config
		if !supportsCandidates(c.Algorithm) || c.FeatureVersion != v.Config.FeatureVersion {
			return fmt.Errorf("%s 需选择同一特征版本上的推荐模型", n.ID)
		}
		if err := validate(n.request(v.Rows)); err != nil {
			return fmt.Errorf("%s %w", n.ID, err)
		}
		key := [2]string{strings.TrimSpace(c.Name), strings.TrimSpace(c.VersionName)}
		if versions[key] {
			return fmt.Errorf("%s 模型名称和版本组合重复", n.ID)
		}
		versions[key] = true
		if !inRange(n.Weight, .01, 100) || !inRange(n.Diversity, 0, 1) || !inRange(n.X, -1e6, 1e6) || !inRange(n.Y, -1e6, 1e6) ||
			n.Limit < 1 || n.Limit > 100 || n.Limit > c.Params.Pool {
			return fmt.Errorf("%s 请核对融合权重、候选数量、多样性和节点位置", n.ID)
		}
	}
	used := map[string]bool{}
	for _, n := range nodes {
		seen := map[string]bool{}
		for _, id := range n.Inputs {
			if prev, ok := stages[id]; !ok || seen[id] || prev >= stages[n.ID] {
				return fmt.Errorf("%s 只能从前序环节接入，不能重复、跨图或反向连接", n.ID)
			}
			used[id], seen[id] = true, true
		}
	}
	if len(used) != len(nodes)-1 {
		return errors.New("所有路径须汇入同一个输出节点，请检查未连接的分支")
	}
	slices.SortStableFunc(nodes, func(a, b CascadeNode) int { return stages[a.ID] - stages[b.ID] })
	for _, n := range nodes[:len(nodes)-1] {
		if n.Diversity != 0 || trainer.SceneTorch(n.Config.Algorithm) {
			return fmt.Errorf("%s 多样性策略和多场景模型仅支持最终输出节点", n.ID)
		}
	}
	last := nodes[len(nodes)-1]
	expected := last.request(v.Rows)
	expected.Config.Name, expected.Config.VersionName = v.Config.Name, v.Config.VersionName
	root := *v
	root.Cascade = nil
	if last.Limit != last.Config.Params.TopK || !reflect.DeepEqual(root, expected) {
		return errors.New("输出节点的模型、参数、Top K 和资源需要与发布配置一致")
	}
	return nil
}
func inRange(v, lo, hi float64) bool { return !math.IsNaN(v) && v >= lo && v <= hi }

func (p Plan) nodePlan(n CascadeNode) Plan {
	p.Request = n.request(p.Rows)
	p.GPU = p.NodeGPUs[n.ID]
	p.NodeGPUs = nil
	p.Digest = p.sealed()
	return p
}

func (s *service) prepareCascade(ctx context.Context, project string, p *Plan, d *data.Dataset, v data.FeatureVersion, draft bool) error {
	groups := make(map[string]string)
	for _, r := range d.Rows {
		if group, ok := groups[r.Item]; ok && group != r.Group {
			return errors.New("混合编排要求同一物品的分组全局一致")
		}
		groups[r.Item] = r.Group
	}
	for _, n := range p.Cascade.Nodes {
		if err := trainer.ValidateSpark(ctx, n.Config, d); err != nil {
			return fmt.Errorf("节点 %s · %w", n.ID, err)
		}
		if (n.Config.Algorithm == "content" || slices.Contains(n.Config.Params.Routes, "content") || n.Diversity > 0) && v.Recipe.Group == "" {
			return fmt.Errorf("节点 %s · 内容和多样性策略需要物品分组", n.ID)
		}
		if trainer.IsTorch(n.Config.Algorithm) {
			node := p.nodePlan(n)
			if err := s.prepareGPU(ctx, project, &node, d, v, draft); err != nil {
				return fmt.Errorf("节点 %s · %w", n.ID, err)
			}
			if node.GPU != nil {
				if p.NodeGPUs == nil {
					p.NodeGPUs = make(map[string]*GPUInfo)
				}
				p.NodeGPUs[n.ID] = node.GPU
			}
		}
	}
	return nil
}

func (s *service) authorizeModels(ctx context.Context, project string, p Plan) error {
	if p.Cascade == nil {
		if p.GPU == nil {
			return nil
		}
		return s.authorizeGPU(ctx, project, p)
	}
	for _, n := range p.Cascade.Nodes {
		if trainer.IsTorch(n.Config.Algorithm) {
			if err := s.authorizeGPU(ctx, project, p.nodePlan(n)); err != nil {
				return err
			}
		}
	}
	return nil
}
