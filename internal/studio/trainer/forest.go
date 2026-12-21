package trainer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"

	"readyrec/internal/studio/data"
)

// ForestOptions specifies tree count independently of gradient epochs. Rows are
// sampled after basic weighting and any cap on observed negative examples.
type ForestOptions struct {
	Trees          int     `json:"trees"`
	Depth          int     `json:"depth"`
	MinLeaf        int     `json:"min_leaf"`
	RowFraction    float64 `json:"row_fraction"`
	MaxSamples     int     `json:"max_samples"`
	ColumnFraction float64 `json:"column_fraction"`
	Bootstrap      bool    `json:"bootstrap"`
	Patience       int     `json:"patience"`
	Permutation    bool    `json:"permutation"`
	Contamination  float64 `json:"contamination"`
	ReviewBudget   int     `json:"review_budget"`
}

type forestBudget struct {
	Samples int   `json:"samples"`
	Columns int   `json:"columns"`
	Nodes   int   `json:"nodes"`
	Visits  int64 `json:"visits"`
}

// FeatureImpact 记录训练折的分裂增益和可选的验证折置换重要性。
type FeatureImpact struct {
	Name        string   `json:"name"`
	Gain        float64  `json:"gain"`
	Permutation *float64 `json:"permutation,omitempty"`
}

// ForestReport is persisted both in the sealed model and its public summary.
// No raw examples or per-entity scores are placed in this summary.
type ForestReport struct {
	Built      int             `json:"built"`
	Retained   int             `json:"retained"`
	Samples    int             `json:"samples"`
	Columns    int             `json:"columns"`
	Leaves     int             `json:"leaves"`
	Importance []FeatureImpact `json:"importance,omitempty"`
	Cutoff     float64         `json:"cutoff,omitempty"`
	PR         []PRPoint       `json:"pr,omitempty"`
}

type forest struct {
	Format     int          `json:"format"`
	Report     ForestReport `json:"report"`
	Trees      []tree       `json:"trees"`
	Normalizer float64      `json:"normalizer,omitempty"`
}

// Nodes are stored in pre-order. The left child follows its parent. Right == 0
// marks a terminal node whose value is a mean, probability or corrected depth.
type tree []treeNode
type treeNode struct {
	Column int     `json:"column,omitempty"`
	Cut    float64 `json:"cut,omitempty"`
	Right  int     `json:"right,omitempty"`
	Value  float64 `json:"value,omitempty"`
}

func checkForest(c Config, d *data.Dataset) error {
	p := c.Params
	f := p.Forest
	if !slices.Contains([]string{"forest_classifier", "forest_regressor", "isolation_forest"}, c.Algorithm) {
		if f != nil {
			return errors.New("非森林算法不接受树参数")
		}
		return nil
	}
	if f == nil || f.Trees < 1 || f.Trees > 500 || f.Depth < 1 || f.Depth > 16 || f.MinLeaf < 1 || f.MinLeaf > 32768 || f.MaxSamples < 2 || f.MaxSamples > 65536 || f.MaxSamples < 2*f.MinLeaf {
		return errors.New("请检查树数（1–500）、深度（1–16）、叶样本下限和每树采样上限（2–65536）")
	}
	if !finite(f.RowFraction) || f.RowFraction <= 0 || f.RowFraction > 1 || !finite(f.ColumnFraction) || f.ColumnFraction <= 0 || f.ColumnFraction > 1 || p.Seed < 0 || p.Seed > 2147483647 {
		return errors.New("行列采样比例需在 (0,1]，请检查采样种子")
	}
	if f.Patience < 0 || f.Patience >= f.Trees {
		return errors.New("早停等待树数须小于总树数，0 表示关闭")
	}
	if c.Algorithm == "isolation_forest" {
		if (d.LabelKind != "binary" && d.LabelKind != "none") || p.Loss != "" || f.Bootstrap || f.MinLeaf != 1 || f.Patience != 0 || f.Permutation || !finite(f.Contamination) || f.Contamination <= 0 || f.Contamination > .5 {
			return errors.New("孤立森林以无标签或二元标签输入，无放回采样，预期异常比例在 (0,0.5]，不使用监督优化参数")
		}
		if d.LabelKind == "binary" && (f.ReviewBudget < 1 || f.ReviewBudget > 100000) || d.LabelKind == "none" && f.ReviewBudget != 0 {
			return errors.New("仅有二元标注的异常检测可设置 1–100000 条复核预算")
		}
	} else if f.Contamination != 0 || f.ReviewBudget != 0 || c.Algorithm == "forest_regressor" && p.Loss != "mse" {
		return errors.New("随机森林不接受异常参数，回归树使用均方误差")
	}
	return nil
}

func (f ForestOptions) sampleSize(n int) int {
	return min(f.MaxSamples, int(math.Ceil(float64(n)*f.RowFraction)))
}
func (f ForestOptions) columns(n int) int {
	return max(1, int(math.Ceil(float64(n)*f.ColumnFraction)))
}

// The estimate bounds the number of entries checked for split candidates,
// importance permutations and tree traversal, not elapsed wall time.
func estimateForest(c Config, d *data.Dataset, spark bool) (forestBudget, error) {
	f := c.Params.Forest
	var train, valid, pos int
	for _, r := range d.Rows {
		if r.Weight == 0 {
			continue
		}
		if c.Algorithm == "isolation_forest" && r.Weight != 1 {
			return forestBudget{}, errors.New("孤立森林只支持等权样本，可使用零权重排除记录")
		}
		switch r.Split {
		case "train":
			train++
			if r.Y == 1 {
				pos++
			}
		case "valid":
			valid++
		}
	}
	if c.Algorithm == "forest_classifier" {
		if pos == 0 || train == pos {
			return forestBudget{}, errors.New("分类树需要同时包含正负样本的训练分区")
		}
		if c.Params.NegativeRatio > 0 {
			train = min(train, pos*(1+c.Params.NegativeRatio))
		}
	}
	samples, cols := f.sampleSize(train), f.columns(len(d.Columns))
	// Spark's subsamplingRate limits the expected size, without rounding it up.
	if spark && c.Algorithm != "isolation_forest" && f.RowFraction*float64(train) < float64(2*f.MinLeaf) {
		return forestBudget{}, errors.New("Spark 每树期望采样量须至少为叶样本下限的两倍")
	}
	if samples < 2*f.MinLeaf {
		return forestBudget{}, errors.New("每棵树的有效样本数须至少为叶样本下限的两倍")
	}
	if f.Patience > 0 && valid == 0 || f.Permutation && valid < 2 {
		return forestBudget{}, errors.New("早停需要验证集，置换重要性至少需要两行正权重验证样本")
	}
	nodes := f.Trees * min((1<<(f.Depth+1))-1, 2*(samples/f.MinLeaf)-1)
	visits := int64(f.Trees) * int64(f.Depth) * (int64(samples)*int64(cols) + 4*int64(len(d.Rows)))
	if f.Permutation {
		visits += int64(valid) * int64(len(d.Columns)) * int64(f.Trees) * int64(f.Depth)
	}
	if !spark && (nodes > 1_000_000 || visits > 1_800_000_000) {
		return forestBudget{}, errors.New("森林超过本机节点或计算预算，请减少树数、深度、采样量或关闭置换评估")
	}
	return forestBudget{samples, cols, nodes, visits}, nil
}

func (t tree) predict(x []float64) float64 {
	i := 0
	for {
		n := t[i]
		if n.Right == 0 {
			return n.Value
		}
		if x[n.Column] <= n.Cut {
			i++
		} else {
			i = n.Right
		}
	}
}

func (f *forest) aggregate(sum float64) float64 {
	mean := sum / float64(len(f.Trees))
	if f.Normalizer > 0 {
		return math.Exp2(-mean / f.Normalizer)
	}
	return mean
}

func (f *forest) score(x []float64) float64 {
	var total float64
	for _, t := range f.Trees {
		total += t.predict(x)
	}
	return f.aggregate(total)
}

func (m *model) checkForestBundle(d *data.Dataset) error {
	f := m.Forest
	p := m.Config.Params.Forest
	n := len(m.Indices)
	invalid := errors.New("森林模型的特征、分支或版本不兼容")
	if f == nil || f.Format != 1 || len(f.Trees) == 0 || len(f.Trees) > p.Trees || len(f.Trees) != f.Report.Retained || n == 0 || n != len(m.Mean) || n != len(m.Scale) || n != len(m.Selected) || (f.Normalizer > 0) != (m.Config.Algorithm == "isolation_forest") {
		return invalid
	}
	for i, j := range m.Indices {
		if j < 0 || j >= len(d.Columns) || m.Selected[i] != d.Columns[j] || m.Scale[i] <= 0 {
			return invalid
		}
	}
	for _, t := range f.Trees {
		if len(t) == 0 {
			return invalid
		}
		for i, node := range t {
			if node.Right != 0 && (node.Right <= i+1 || node.Right >= len(t) || node.Column < 0 || node.Column >= n) {
				return invalid
			}
		}
	}
	return nil
}

type treeBuilder struct {
	ctx        context.Context
	rng        *rand.Rand
	rows       []data.Sample
	options    *ForestOptions
	columns    int
	classify   bool
	correction []float64
	rootWeight float64
	nodes      tree
	gains      []float64
}

type splitCandidate struct {
	col  int
	cut  float64
	gain float64
}

func (b *treeBuilder) supervisedSplit(ids, columns []int, mass, total float64) (splitCandidate, error) {
	best := splitCandidate{col: -1}
	for _, col := range columns {
		if b.ctx.Err() != nil {
			return best, b.ctx.Err()
		}
		slices.SortFunc(ids, func(i, j int) int {
			return cmp.Or(cmp.Compare(b.rows[i].X[col], b.rows[j].X[col]), cmp.Compare(i, j))
		})
		var left, positive float64
		for j, i := range ids[:len(ids)-b.options.MinLeaf] {
			row := b.rows[i]
			left += row.Weight
			positive += row.Weight * row.Y
			if j+1 < b.options.MinLeaf {
				continue
			}
			low, high := row.X[col], b.rows[ids[j+1]].X[col]
			if low == high {
				continue
			}
			right := mass - left
			if left <= 0 || right <= 0 {
				continue
			}
			// Decrease in weighted SSE, or in Gini impurity when y is binary.
			diff := positive/left - (total-positive)/right
			gain := (left / mass) * right * diff * diff
			if b.classify {
				gain *= 2
			}
			if !finite(gain) {
				return best, errors.New("树分裂统计量溢出，请缩小目标或权重量级")
			}
			if best.col < 0 || gain > best.gain {
				cut := low*.5 + high*.5
				if cut >= high || cut < low {
					cut = low
				}
				best = splitCandidate{col, cut, gain}
			}
		}
	}
	return best, nil
}

func (b *treeBuilder) isolationSplit(ids, columns []int) splitCandidate {
	for _, col := range columns {
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, i := range ids {
			x := b.rows[i].X[col]
			lo = min(lo, x)
			hi = max(hi, x)
		}
		if lo < hi {
			a := b.rng.Float64()
			cut := (1-a)*lo + a*hi
			if cut >= hi || cut < lo {
				cut = lo
			}
			return splitCandidate{col, cut, 0}
		}
	}
	return splitCandidate{col: -1}
}

// grow partitions only the sample index vector. Each tree owns its temporary
// vector, so bootstrap duplicates never mutate another tree or a feature row.
func (b *treeBuilder) grow(ids []int, depth int) error {
	if b.ctx.Err() != nil {
		return b.ctx.Err()
	}
	var leaf float64
	stop := depth >= b.options.Depth || len(ids) < 2*b.options.MinLeaf
	var mass, total float64
	if b.correction != nil {
		leaf = float64(depth) + b.correction[len(ids)]
	} else {
		same := true
		for _, i := range ids {
			r := b.rows[i]
			mass += r.Weight
			total += r.Y * r.Weight
			same = same && r.Y == b.rows[ids[0]].Y
		}
		if depth == 0 {
			b.rootWeight = mass
		}
		leaf = total / mass
		if !finite(leaf) || !finite(mass) {
			return errors.New("树叶权重或目标量级超出数值范围")
		}
		stop = stop || same
	}
	idx := len(b.nodes)
	b.nodes = append(b.nodes, treeNode{Value: leaf})
	if stop {
		return nil
	}
	candidates := b.rng.Perm(len(b.gains))[:b.columns]
	var branch splitCandidate
	if b.correction != nil {
		branch = b.isolationSplit(ids, candidates)
	} else {
		var err error
		branch, err = b.supervisedSplit(ids, candidates, mass, total)
		if err != nil {
			return err
		}
	}
	if branch.col < 0 {
		return nil
	}
	middle := 0
	for j, i := range ids {
		if b.rows[i].X[branch.col] <= branch.cut {
			ids[middle], ids[j] = ids[j], ids[middle]
			middle++
		}
	}
	if middle < b.options.MinLeaf || len(ids)-middle < b.options.MinLeaf {
		return errors.New("分裂后叶节点样本不足")
	}
	if b.correction == nil {
		b.gains[branch.col] += branch.gain / b.rootWeight
	}
	if err := b.grow(ids[:middle], depth+1); err != nil {
		return err
	}
	b.nodes[idx] = treeNode{Column: branch.col, Cut: branch.cut, Right: len(b.nodes)}
	return b.grow(ids[middle:], depth+1)
}

// draw reuses a partial Fisher-Yates shuffle for sampling without replacement.
func draw(rng *rand.Rand, ids, pool []int, bootstrap bool) {
	for i := range ids {
		if bootstrap {
			ids[i] = rng.IntN(len(pool))
		} else {
			j := i + rng.IntN(len(pool)-i)
			pool[i], pool[j] = pool[j], pool[i]
			ids[i] = pool[i]
		}
	}
}

func updateForestScores(ctx context.Context, f *forest, rows []data.Sample, totals []float64, p Params) (metrics, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	last := f.Trees[len(f.Trees)-1]
	var total, mass float64
	for i, row := range rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		totals[i] += last.predict(row.X)
		s := f.aggregate(totals[i])
		if f.Normalizer == 0 {
			s, _ = loss(row.Y, s, p)
		}
		total += row.Weight * s
		mass += row.Weight
	}
	if !finite(total) || !finite(mass) || mass <= 0 {
		return nil, errors.New("森林验证指标溢出，请检查输入量级")
	}
	if f.Normalizer > 0 {
		return metrics{"mean_score": total / mass}, nil
	}
	return metrics{"loss": total / mass}, nil
}

func fitForest(ctx context.Context, m *model, train, valid []data.Sample, emit report) error {
	p := m.Config.Params
	opts := p.Forest
	count := opts.sampleSize(len(train))
	cols := opts.columns(len(m.Selected))
	if count < 2*opts.MinLeaf || opts.Patience > 0 && len(valid) == 0 || opts.Permutation && len(valid) < 2 {
		return errors.New("森林采样后训练或验证折不足")
	}
	f := &forest{Format: 1, Report: ForestReport{Samples: count, Columns: cols}}
	m.Forest = f
	rng := random(p.Seed)
	b := treeBuilder{ctx: ctx, rng: rng, options: opts, rows: train, columns: cols, classify: p.Loss == "bce", gains: make([]float64, len(m.Selected))}
	if m.Config.Algorithm == "isolation_forest" {
		// c(n) = 2*(H_n - 1), the expected extra path in a leaf of size n.
		b.correction = make([]float64, count+1)
		for n := 2; n <= count; n++ {
			b.correction[n] = b.correction[n-1] + 2/float64(n)
		}
		f.Normalizer = b.correction[count]
	}
	pool := make([]int, len(train))
	for i := range pool {
		pool[i] = i
	}
	ids := make([]int, count)
	trainSum, validSum := make([]float64, len(train)), make([]float64, len(valid))
	bestLoss := math.Inf(1)
	var bestGains []float64
	for step := 1; step <= opts.Trees; step++ {
		draw(rng, ids, pool, opts.Bootstrap)
		b.nodes = nil
		if err := b.grow(ids, 0); err != nil {
			return err
		}
		f.Trees = append(f.Trees, b.nodes)
		f.Report.Built = step
		progress := metrics{"train/trees": float64(step)}
		tr, err := updateForestScores(ctx, f, train, trainSum, p)
		if err != nil {
			return err
		}
		val, err := updateForestScores(ctx, f, valid, validSum, p)
		if err != nil {
			return err
		}
		progress.add("train", tr)
		progress.add("valid", val)
		if opts.Patience == 0 || val["loss"] < bestLoss {
			bestLoss = val["loss"]
			f.Report.Retained = step
			bestGains = append(bestGains[:0], b.gains...)
		}
		stop := opts.Patience > 0 && step-f.Report.Retained >= opts.Patience
		note := ""
		if step == 1 || step%20 == 0 || step == opts.Trees || stop {
			note = fmt.Sprintf("已拟合 %d / %d 棵树，单树采样 %d 行", step, opts.Trees, count)
		}
		if err := emit(progress, note); err != nil {
			return err
		}
		if stop {
			break
		}
	}
	f.Trees = slices.Clip(f.Trees[:f.Report.Retained])
	for _, t := range f.Trees {
		f.Report.Leaves += (len(t) + 1) / 2
	}
	chosen := metrics{"model/trees": float64(len(f.Trees)), "model/leaves": float64(f.Report.Leaves)}
	if f.Normalizer > 0 {
		if err := isolationThreshold(f, opts, trainSum, chosen); err != nil {
			return err
		}
	} else {
		if opts.Patience > 0 {
			chosen["model/valid_loss"] = bestLoss
		}
		evaluated := evaluateNumeric(m, valid)
		for name, value := range evaluated {
			if name != "loss" {
				chosen["valid/"+name] = value
			}
		}
		if err := importance(ctx, m, bestGains, valid, emit); err != nil {
			return err
		}
	}
	return emit(chosen, fmt.Sprintf("封存 %d 棵树，共 %d 个叶节点", len(f.Trees), f.Report.Leaves))
}

func importance(ctx context.Context, m *model, gains []float64, valid []data.Sample, emit report) error {
	var total float64
	for _, gain := range gains {
		total += gain
	}
	if !finite(total) {
		return errors.New("特征总增益溢出")
	}
	for i, name := range m.Selected {
		current := FeatureImpact{Name: name}
		if total > 0 {
			current.Gain = gains[i] / total
		}
		m.Forest.Report.Importance = append(m.Forest.Report.Importance, current)
	}
	if !m.Config.Params.Forest.Permutation {
		return nil
	}
	if err := emit(nil, "使用验证分区逐列置换，计算损失变化"); err != nil {
		return err
	}
	// Reuse the same permutation across columns. Only the temporary vector is
	// modified; this operation never shuffles labels or the test partition.
	order := random(m.Config.Params.Seed).Perm(len(valid))
	if slices.IsSorted(order) {
		order[0], order[1] = 1, 0
	}
	x := make([]float64, len(m.Selected))
	reference := make([]float64, len(valid))
	var mass float64
	for i, r := range valid {
		reference[i], _ = loss(r.Y, m.score(r.X), m.Config.Params)
		mass += r.Weight
	}
	for col := range m.Selected {
		var delta float64
		for i, r := range valid {
			if i%128 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			copy(x, r.X)
			x[col] = valid[order[i]].X[col]
			shuffled, _ := loss(r.Y, m.score(x), m.Config.Params)
			delta += (shuffled - reference[i]) * r.Weight / mass
		}
		if !finite(delta) {
			return errors.New("置换损失溢出")
		}
		m.Forest.Report.Importance[col].Permutation = &delta
	}
	return nil
}
