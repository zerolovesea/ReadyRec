package trainer

import (
	"context"
	"errors"
	"slices"
	"unicode/utf16"

	"readyrec/internal/studio/data"
)

// NormalizeSparkConfig expands omitted worker defaults before computing the
// configuration digest. Explicit empty layer lists remain invalid.
func NormalizeSparkConfig(c Config) Config {
	if (c.Algorithm == "mlp" || c.Algorithm == "rank_mlp") && c.Params.Hidden == nil {
		c.Params.Hidden = []int{32, 16}
	}
	return c
}

// ValidateSpark checks the original frozen projection before expansion. The
// caller verifies provenance and the selected resource tier separately.
func ValidateSpark(ctx context.Context, c Config, d *data.Dataset) error {
	return validateSpark(ctx, c, d, false)
}

// ValidateSparkBenchmark also validates the two fixed baselines. Weighted or
// groupless LR can train normally but cannot run the full comparison matrix.
func ValidateSparkBenchmark(ctx context.Context, c Config, d *data.Dataset) error {
	if c.Algorithm != "rank_lr" || d != nil && d.Hive {
		return errors.New("容量验收需要已训练的多路 LR 精排版本")
	}
	return validateSpark(ctx, c, d, true)
}

func validateSpark(ctx context.Context, c Config, d *data.Dataset, bench bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d == nil || c.FeatureVersion == "" || c.FeatureVersion != d.VersionID {
		return errors.New("Spark 任务与已保存的特征版本不一致，请重新选择版本")
	}
	c = NormalizeSparkConfig(c)
	if c.Algorithm == "mlp" || c.Algorithm == "rank_mlp" {
		if len(c.Params.Hidden) < 1 || len(c.Params.Hidden) > 3 {
			return errors.New("多层感知机需要 1–3 个隐藏层")
		}
		for _, width := range c.Params.Hidden {
			if width < 2 || width > 128 {
				return errors.New("每个隐藏层宽度应为 2–128")
			}
		}
		// MLP shares all remaining BCE and sampling constraints with LR.
		// Narrow only this validation copy. The worker receives the original model.
		if c.Algorithm == "mlp" {
			c.Algorithm = "logistic"
		} else {
			c.Algorithm = "rank_lr"
		}
		c.Params.Hidden = nil
	}
	p := c.Params
	torch := IsTorch(c.Algorithm)
	if !torch && !slices.Contains([]string{"popular", "content", "itemcf", "hybrid", "rank_lr", "logistic", "linear", "rank_fm", "fm", "forest_classifier", "forest_regressor", "kmeans", "variance", "correlation", "isolation_forest"}, c.Algorithm) ||
		p.Search != nil || p.Selector != "" {
		return errors.New("请检查 Spark 算法。暂不支持搜索或在其他模型中挂接特征筛选")
	}
	if f := p.Forest; f != nil && (f.Trees > 100 || f.Depth > 10 || f.Patience != 0 || f.Permutation) {
		return errors.New("Spark 森林最多 100 棵树、深度 10，暂不支持早停或置换评估")
	}
	if f := p.Forest; c.Algorithm == "isolation_forest" && f != nil && f.MaxSamples > 1024 {
		return errors.New("Spark 孤立森林每树最多采样 1024 行")
	}
	if p.Epochs > 200 || p.Timeout < 60 || p.Timeout > 3600 {
		return errors.New("Spark 最多迭代 200 轮，运行时限应为 60–3600 秒")
	}
	for _, x := range []float64{p.LearningRate, p.L2, p.Tolerance, p.Threshold, p.PositiveWeight, p.Huber, p.Variance, p.Correlation} {
		if !finite(x) {
			return errors.New("Spark 训练参数必须是有限数值")
		}
	}
	if len(d.Columns) > 32 || (c.Algorithm == "rank_lr" || c.Algorithm == "rank_fm") && len(d.Columns) == 0 {
		return errors.New("Spark 最多接受 32 列特征，学习精排至少需要 1 列")
	}
	pl, err := inspectInputFor(ctx, c, d, true, true)
	if err != nil {
		return err
	}
	if pl.Task == "selection" {
		// Use exactly the local transform, including weighted variance,
		// threshold ties and name ordering. No validation/test values enter it.
		selector := model{Config: c}
		if err := selector.fitTransform(ctx, d.Columns, split(d.Rows, "train")); err != nil {
			return err
		}
	}
	type fold struct {
		first, last, known int64
		present            bool
		eligible           int
	}
	folds := map[string]fold{}
	centers := map[[32]float64]struct{}{}
	for i, r := range d.Rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if tooLongForSpark(r.ID) || r.Known < r.Time {
			return errors.New("Spark 样本编号超过 256 个字符，或标签可知时间早于事件")
		}
		if len(centers) < p.Clusters && r.Split == "train" && r.Weight > 0 {
			var key [32]float64
			copy(key[:], r.X)
			centers[key] = struct{}{}
		}
		f := folds[r.Split]
		if !f.present {
			f = fold{first: r.Time, last: r.Time, known: r.Known, present: true}
		}
		if r.Weight > 0 {
			f.eligible++
		}
		f.first = min(f.first, r.Time)
		f.last = max(f.last, r.Time)
		f.known = max(f.known, r.Known)
		folds[r.Split] = f
	}
	if len(centers) < p.Clusters {
		return errors.New("Spark K-Means 的簇数不能超过正权重训练样本中不同特征向量的数量")
	}
	var prev fold
	for _, key := range []string{"train", "valid", "test"} {
		f := folds[key]
		if !f.present {
			return errors.New("Spark 训练、验证和测试分区均需包含已成熟样本")
		}
		if pl.Task == "anomaly" && f.eligible == 0 {
			return errors.New("Spark 孤立森林的每个分区均需正权重样本")
		}
		if torch && f.eligible == 0 {
			return errors.New("PyTorch 的训练、验证和测试分区均需正权重样本")
		}
		if prev.present && (prev.last >= f.first || prev.known > f.first) {
			return errors.New("相邻分区时间重叠，或前一分区含未成熟标签，请调整时间切分")
		}
		prev = f
	}
	if pl.Task != "recommendation" {
		return nil
	}
	if torch {
		return validateTorchCatalog(ctx, c, d.Rows)
	}
	return validateSparkCatalog(ctx, c, d.Rows, bench)
}

// Scala String.length counts UTF-16 code units, not UTF-8 bytes.
func tooLongForSpark(s string) bool {
	if len(s) <= 256 {
		return false
	}
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
		if n > 256 {
			return true
		}
	}
	return false
}

func validateSparkCatalog(ctx context.Context, c Config, rows []data.Sample, bench bool) error {
	seen := make(map[[2]string]bool, len(rows))
	history := map[string]int{}
	groups := map[string]string{}
	positives := map[string]bool{}
	byGroup := map[string]int{}
	seeds := map[string]int{}
	cooccurs := false
	for i, r := range rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if tooLongForSpark(r.User) || tooLongForSpark(r.Item) || tooLongForSpark(r.Group) {
			return errors.New("Spark 主体、物品和分组各限 256 个字符")
		}
		key := [2]string{r.User, r.Item}
		if seen[key] {
			return errors.New("同一主体和物品存在重复记录，请先去重")
		}
		seen[key] = true
		if g, ok := groups[r.Item]; ok && g != r.Group {
			return errors.New("同一物品的分组必须保持一致")
		}
		groups[r.Item] = r.Group
		history[r.User]++
		if len(history) > 20000 || len(groups) > 4096 || history[r.User] > 10000 {
			return errors.New("Spark 推荐最多支持 2 万主体、4096 个物品和每主体 1 万条历史")
		}
		if bench && r.Weight != 0 && r.Weight != 1 {
			return errors.New("容量验收包含热门和内容召回，请使用未设置样本权重的特征版本")
		}
		if r.Split == "train" && r.Weight > 0 && r.Y == 1 {
			seeds[r.User]++
			cooccurs = cooccurs || seeds[r.User] > 1
			if !positives[r.Item] {
				positives[r.Item] = true
				byGroup[r.Group]++
			}
		}
	}
	if len(positives) == 0 {
		return errors.New("Spark 推荐训练分区没有正反馈，请检查标签阈值和权重")
	}
	if c.Algorithm == "itemcf" && !cooccurs {
		return errors.New("ItemCF 至少需要一名主体在训练分区对两个不同物品产生正反馈")
	}
	if (bench || slices.Contains(routes(c), "content")) && len(positives) == byGroup[""] {
		return errors.New("内容召回需要带非空物品分组的训练正反馈，请选择电影类别等分组")
	}
	// Every route draws from train positives. If every subject has seen
	// every positive, even popular cannot produce a nonempty batch.
	if unseen := len(history) * len(positives); unseen <= len(rows) {
		for _, r := range rows {
			if r.Weight > 0 && positives[r.Item] {
				unseen--
			}
		}
		if unseen == 0 {
			return errors.New("所有主体都已看过训练正样本中的全部物品，无法生成推荐名单")
		}
	}
	// Even a valid group key (e.g. movie ID) may leave no unseen item
	// anywhere. Pure content would then fail the worker's publication check.
	if bench || c.Algorithm == "content" {
		consumed := map[[2]string]int{}
		for _, r := range rows {
			if r.Weight > 0 && positives[r.Item] {
				consumed[[2]string{r.User, r.Group}]++
			}
		}
		for _, r := range rows {
			if r.Weight > 0 && r.Y == 1 && r.Group != "" && byGroup[r.Group] > consumed[[2]string{r.User, r.Group}] {
				return ctx.Err()
			}
		}
		return errors.New("内容召回没有可用的同组未看物品，请改用覆盖多个物品的分组")
	}
	return ctx.Err()
}
