package trainer

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"

	"readyrec/internal/studio/data"
)

// TorchOptions is the frozen architecture and optimizer contract of a GPU job.
type TorchOptions struct {
	Optimizer         string  `json:"optimizer"`
	Scheduler         string  `json:"scheduler"`
	BatchSize         int     `json:"batch_size"`
	EmbeddingDim      int     `json:"embedding_dim"`
	Dropout           float64 `json:"dropout"`
	Clip              float64 `json:"clip"`
	Patience          int     `json:"patience"`
	SequenceLength    int     `json:"sequence_length"`
	Heads             int     `json:"heads"`
	Layers            int     `json:"layers"`
	Experts           int     `json:"experts"`
	Temperature       float64 `json:"temperature"`
	AMP               bool    `json:"amp"`
	SessionGapMinutes int     `json:"session_gap_minutes"`
	SecondaryVersion  string  `json:"secondary_version"`
	SecondaryWeight   float64 `json:"secondary_weight"`
	Utility           float64 `json:"utility"`
	SceneIndex        int     `json:"scene_index"`
	Sampling          string  `json:"sampling"`
}

// IsTorch lists the only algorithms accepted by the GPU adapter.
func IsTorch(algorithm string) bool {
	switch algorithm {
	case "torch_mlp", "torch_regression", "torch_dnn", "torch_deepfm",
		"torch_wide_deep", "torch_dcn", "torch_wukong", "torch_din", "torch_dien", "torch_multiscene":
		return true
	default:
		return pairedTorch(algorithm) || MultiTorch(algorithm)
	}
}

func pairedTorch(algorithm string) bool {
	switch algorithm {
	case "torch_dot", "torch_two_tower", "torch_youtube_dnn", "torch_gru4rec",
		"torch_sasrec", "torch_bert4rec", "torch_hgru", "torch_joint",
		"torch_hstu", "torch_generative", "torch_llm4rec":
		return true
	}
	return false
}

// MultiTorch identifies the two-label models requiring a second frozen version.
func MultiTorch(algorithm string) bool {
	switch algorithm {
	case "torch_shared_bottom", "torch_mmoe", "torch_ple", "torch_esmm", "torch_stem", "torch_hinet":
		return true
	}
	return false
}

// SceneTorch models isolate candidates by scene. HiNet also needs two labels.
func SceneTorch(algorithm string) bool {
	return algorithm == "torch_multiscene" || algorithm == "torch_hinet"
}

// checkTorchConfig validates the GPU-only fields before reusing shared checks.
// Only the copy passed to checkConfig is projected. inspectInputFor sees the
// original loss so BPR can train on positive-only interaction histories.
func checkTorchConfig(c Config, d *data.Dataset) error {
	p, key := c.Params, c.Algorithm
	t := p.Torch
	if t == nil {
		return errors.New("请填写 PyTorch 训练参数")
	}
	if p.Forest != nil || p.Search != nil || p.Selector != "" || len(p.Routes) > 0 || !p.Intercept {
		return errors.New("PyTorch 使用内置偏置，不接受树模型、搜索、特征筛选或额外召回路参数")
	}
	if len(d.Columns) == 0 || len(p.Hidden) < 1 || len(p.Hidden) > 3 {
		return errors.New("PyTorch 需要至少一列特征和 1–3 个隐藏层参数")
	}
	for _, width := range p.Hidden {
		if width < 2 || width > 256 {
			return errors.New("PyTorch 每个隐藏层宽度应为 2–256")
		}
	}
	if p.Epochs < 1 || p.Epochs > 100 || p.Seed < 0 || p.Seed > math.MaxInt32 || t.BatchSize < 16 || t.BatchSize > 1024 {
		return errors.New("PyTorch 训练轮数应为 1–100，批大小 16–1024，随机种子 0–2147483647")
	}
	if !slices.Contains([]string{"adamw", "adam", "sgd"}, t.Optimizer) || !slices.Contains([]string{"none", "cosine", "plateau"}, t.Scheduler) {
		return errors.New("请选择支持的 PyTorch 优化器和学习率调度方式")
	}
	for _, value := range []float64{t.Clip, t.Dropout, t.Temperature, t.SecondaryWeight, t.Utility} {
		if !finite(value) {
			return errors.New("PyTorch 参数必须是有限数值")
		}
	}
	if t.Clip < 0 || t.Clip > 10 || t.Patience < 0 || t.Patience > 100 || t.Dropout < 0 || t.Dropout > .8 {
		return errors.New("梯度裁剪应为 0–10，早停耐心轮数 0–100，Dropout 0–0.8")
	}
	if err := checkTorchArchitecture(key, p); err != nil {
		return err
	}
	if MultiTorch(key) {
		if strings.TrimSpace(t.SecondaryVersion) == "" || t.SecondaryVersion == c.FeatureVersion ||
			t.SecondaryWeight < .01 || t.SecondaryWeight > 10 || t.Utility < 0 || t.Utility > 1 {
			return errors.New("请选择另一个次目标标签版本，损失权重应为 0.01–10，融合权重为 0–1")
		}
	} else if t.SecondaryVersion != "" || t.SecondaryWeight != 1 || t.Utility != .5 {
		return errors.New("当前模型不接受次目标设置")
	}
	if SceneTorch(key) {
		if t.SceneIndex < 0 || t.SceneIndex >= len(d.Columns) {
			return errors.New("请选择已保存的离散场景列")
		}
	} else if t.SceneIndex != -1 {
		return errors.New("只有多场景精排可以指定场景列")
	}
	if pairedTorch(key) {
		if p.Loss != "bpr" || p.NegativeRatio < 1 || p.NegativeRatio > 4 || p.PositiveWeight != 1 || p.Threshold != .5 ||
			(t.Sampling != "uniform" && t.Sampling != "popular") {
			return errors.New("召回模型应使用 BPR，每个正例按均匀或热度采样 1–4 个对照，并保留默认分类阈值和正类权重")
		}
		p.Loss = "bce"
	} else if t.Sampling != "observed" {
		return errors.New("当前模型只使用已观测样本")
	}
	switch key {
	case "torch_mlp":
		c.Algorithm = "logistic"
	case "torch_regression":
		c.Algorithm = "linear"
		p.Seed = 0 // The linear validator has no stochastic optimizer.
	default:
		c.Algorithm = "rank_lr"
		p.Routes = []string{"popular", "itemcf"}
	}
	p.Hidden, p.Torch = nil, nil
	c.Params = p
	return checkConfig(c, d)
}

func checkTorchArchitecture(key string, p Params) error {
	t := p.Torch
	attention := key == "torch_sasrec" || key == "torch_bert4rec" || key == "torch_hstu" || key == "torch_generative"
	depth := attention || key == "torch_dcn" || key == "torch_wukong"
	experts := key == "torch_mmoe" || key == "torch_ple" || key == "torch_stem" || key == "torch_hinet"
	sequence := pairedTorch(key) || key == "torch_dnn" || key == "torch_din" || key == "torch_dien"
	if t.EmbeddingDim < 4 || t.EmbeddingDim > 128 || t.Heads < 1 || t.Heads > 8 || t.Layers < 1 || t.Layers > 4 || t.Experts < 2 || t.Experts > 8 {
		return errors.New("嵌入维度应为 4–128，注意力头数 1–8，网络层数 1–4，专家数 2–8")
	}
	if attention && t.EmbeddingDim%t.Heads != 0 {
		return errors.New("嵌入维度必须是注意力头数的整数倍")
	}
	if t.SequenceLength < 2 || t.SequenceLength > 100 || t.SessionGapMinutes < 1 || t.SessionGapMinutes > 1440 || t.Temperature < .01 || t.Temperature > 10 {
		return errors.New("序列长度应为 2–100，会话间隔 1–1440 分钟，温度系数 0.01–10")
	}
	// Hidden controls must retain the expanded defaults in the sealed plan.
	fixedHidden := attention || key == "torch_dot" || key == "torch_gru4rec" || key == "torch_hgru" || key == "torch_llm4rec"
	if fixedHidden && !slices.Equal(p.Hidden, []int{64, 32}) ||
		!attention && t.Heads != 4 ||
		!depth && t.Layers != 2 ||
		!experts && t.Experts != 4 ||
		key != "torch_hgru" && t.SessionGapMinutes != 30 ||
		!sequence && t.SequenceLength != 20 ||
		key != "torch_two_tower" && key != "torch_joint" && t.Temperature != .1 ||
		taskFor(key) != "recommendation" && t.EmbeddingDim != 64 {
		return errors.New("模型包含不适用的网络参数，请恢复默认设置")
	}
	return nil
}

// StudioTorch assigns decimal surrogate keys in source-ID lexical order.
// The runner compares those keys as strings when event timestamps tie.
func torchExchangeIDs(rows []data.Sample) map[string]string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	slices.Sort(ids)
	encoded := make(map[string]string, len(ids))
	for i, id := range ids {
		encoded[id] = strconv.Itoa(i + 1)
	}
	return encoded
}

// Sequence models accept repeated observations of the same item, and the
// multi-scene models keep each scene's candidate set and history independent.
func validateTorchCatalog(ctx context.Context, c Config, rows []data.Sample) error {
	type article struct {
		scene float64
		item  string
	}
	type subject struct {
		scene float64
		user  string
	}
	paired := pairedTorch(c.Algorithm)
	index := c.Params.Torch.SceneIndex
	latest := map[string]int{}
	var encoded map[string]string
	history := map[string]int{}
	groups := map[article]string{}
	catalog := map[float64]map[string]bool{}
	seen := map[subject]map[string]bool{}
	for i, r := range rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if tooLongForSpark(r.User) || tooLongForSpark(r.Item) || tooLongForSpark(r.Group) {
			return errors.New("Spark 主体、物品和分组各限 256 个字符")
		}
		scene := 0.0
		if index >= 0 {
			scene = r.X[index]
			// The final query includes every subject. Weight only determines
			// whether an observation contributes to the history and catalog.
			last, ok := latest[r.User]
			if !ok || r.Time > rows[last].Time {
				latest[r.User] = i
			} else if r.Time == rows[last].Time {
				if encoded == nil {
					encoded = torchExchangeIDs(rows)
				}
				if encoded[r.ID] > encoded[rows[last].ID] {
					latest[r.User] = i
				}
			}
		}
		key := article{scene, r.Item}
		if group, ok := groups[key]; ok && group != r.Group {
			return errors.New("同一场景中的物品分组必须保持一致")
		}
		groups[key] = r.Group
		history[r.User]++
		if len(history) > 20000 || len(groups) > 4096 || history[r.User] > 10000 {
			return errors.New("PyTorch 推荐最多支持 2 万主体、4096 个场景物品和每主体 1 万条历史")
		}
		if r.Weight == 0 {
			continue
		}
		user := subject{scene, r.User}
		if seen[user] == nil {
			seen[user] = map[string]bool{}
		}
		seen[user][r.Item] = true
		if r.Split == "train" {
			if catalog[scene] == nil {
				catalog[scene] = map[string]bool{}
			}
			if paired || r.Y == 1 {
				catalog[scene][r.Item] = true
			}
		}
	}
	if SceneTorch(c.Algorithm) && (len(catalog) < 2 || len(catalog) > 64) {
		return errors.New("场景列需要在正权重训练样本中包含 2–64 个离散值")
	}
	if paired {
		if err := checkTrainingPair(ctx, rows); err != nil {
			return err
		}
	}
	for user := range history {
		scene := 0.0
		if index >= 0 {
			scene = rows[latest[user]].X[index]
		}
		items := seen[subject{scene, user}]
		for item := range catalog[scene] {
			if !items[item] {
				return ctx.Err()
			}
		}
	}
	return errors.New("所有主体在最终推理场景均无可用的未看候选，请检查场景列和训练目录")
}

// The BPR sampler may only draw from items observed strictly before a positive
// event. Merge maturity and decision times in order, including delayed labels.
func checkTrainingPair(ctx context.Context, rows []data.Sample) error {
	var observed, positives []int
	for i, r := range rows {
		if r.Weight > 0 && r.Split == "train" {
			observed = append(observed, i)
			if r.Y == 1 {
				positives = append(positives, i)
			}
		}
	}
	if len(positives) == 0 {
		return errors.New("BPR 训练分区需要正权重正反馈")
	}
	slices.SortFunc(observed, func(a, b int) int { return cmp.Compare(rows[a].Known, rows[b].Known) })
	slices.SortFunc(positives, func(a, b int) int {
		l, r := rows[a], rows[b]
		return cmp.Or(cmp.Compare(l.Time, r.Time), cmp.Compare(l.User, r.User), cmp.Compare(l.Item, r.Item))
	})
	catalog := map[string]bool{}
	seen := map[string]map[string]bool{}
	for len(positives) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := rows[positives[0]]
		for len(observed) > 0 && rows[observed[0]].Known < r.Time {
			past := rows[observed[0]]
			observed = observed[1:]
			catalog[past.Item] = true
			if seen[past.User] == nil {
				seen[past.User] = map[string]bool{}
			}
			seen[past.User][past.Item] = true
		}
		eligible := len(catalog) - len(seen[r.User])
		// All positives of one decision share a query. None of them can
		// be a negative, even when the same basket repeats an item.
		last := ""
		for len(positives) > 0 {
			target := rows[positives[0]]
			if target.Time != r.Time || target.User != r.User {
				break
			}
			if target.Item != last && catalog[target.Item] && !seen[r.User][target.Item] {
				eligible--
			}
			last = target.Item
			positives = positives[1:]
		}
		if eligible > 0 {
			return nil
		}
	}
	return errors.New("BPR 训练正例均缺少当时已知且主体未看过的对照物品，请扩大训练窗口或检查标签成熟时间")
}
