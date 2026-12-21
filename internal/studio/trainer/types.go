// Package trainer implements bounded, single-worker local experiments and sealed model versions.
package trainer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"readyrec/internal/studio/data"
)

// Params contains fully expanded settings. Disabled parameters must have zero values.
type Params struct {
	Hidden         []int          `json:"hidden,omitempty"`
	Torch          *TorchOptions  `json:"torch,omitempty"`
	Forest         *ForestOptions `json:"forest,omitempty"`
	Search         *SearchSpec    `json:"search,omitempty"`
	Factors        int            `json:"factors,omitempty"`
	Clusters       int            `json:"clusters,omitempty"`
	TopK           int            `json:"top_k"`
	GroupLimit     int            `json:"group_limit"`
	Pool           int            `json:"pool"`
	Timeout        int            `json:"timeout"`
	Epochs         int            `json:"epochs"`
	LearningRate   float64        `json:"learning_rate"`
	L2             float64        `json:"l2"`
	Tolerance      float64        `json:"tolerance"`
	Threshold      float64        `json:"threshold"`
	Loss           string         `json:"loss"`
	PositiveWeight float64        `json:"positive_weight"`
	NegativeRatio  int            `json:"negative_ratio"`
	Seed           int            `json:"seed"`
	Variance       float64        `json:"variance"`
	Correlation    float64        `json:"correlation"`
	Selector       string         `json:"selector"`
	Huber          float64        `json:"huber"`
	Intercept      bool           `json:"intercept"`
	Routes         []string       `json:"routes"`
}

// Config binds the task to one immutable feature snapshot, never the current draft.
type Config struct {
	Name           string `json:"name"`
	VersionName    string `json:"version_name"`
	FeatureVersion string `json:"feature_version"`
	Algorithm      string `json:"algorithm"`
	Params         Params `json:"params"`
}

type plan struct {
	Config
	ForestBudget *forestBudget  `json:"forest_budget,omitempty"`
	ID           string         `json:"plan_id"`
	Digest       string         `json:"plan_digest"`
	Expires      time.Time      `json:"expires"`
	Task         string         `json:"task"`
	FeatureName  string         `json:"feature_name"`
	SnapshotID   string         `json:"snapshot_id"`
	Signature    string         `json:"signature"`
	Counts       map[string]int `json:"counts"`
	Columns      int            `json:"columns"`
	Cohort       string         `json:"cohort"`
}

type decision struct {
	Decision string    `json:"decision"`
	Reason   string    `json:"reason"`
	At       time.Time `json:"at"`
}

// Run is the control-plane projection. Model weights and row predictions remain private files.
type Run struct {
	Forest    *ForestReport `json:"forest_report,omitempty"`
	Trials    []Trial       `json:"trials,omitempty"`
	BestTrial string        `json:"best_trial,omitempty"`
	Config
	ID          string               `json:"id"`
	PlanID      string               `json:"plan_id"`
	Task        string               `json:"task"`
	State       string               `json:"state"`
	FeatureName string               `json:"feature_name"`
	SnapshotID  string               `json:"snapshot_id"`
	Signature   string               `json:"signature"`
	Counts      map[string]int       `json:"counts"`
	Cohort      string               `json:"cohort"`
	Digest      string               `json:"digest"`
	CreatedAt   time.Time            `json:"created_at"`
	UpdatedAt   time.Time            `json:"updated_at"`
	Approval    string               `json:"approval"`
	Approved    bool                 `json:"approved"`
	Decisions   []decision           `json:"decisions"`
	Revision    int                  `json:"revision"`
	Error       string               `json:"error"`
	TopK        int                  `json:"top_k"`
	GroupLimit  int                  `json:"group_limit"`
	Metrics     map[string][]float64 `json:"metrics"`
	Elapsed     map[string][]int64   `json:"elapsed_us,omitempty"`
	started     time.Time
	Logs        []string `json:"logs"`
	Selected    []string `json:"selected"`
}

// Prediction carries untruncated candidates for re-ranking, including an empty marker for a cold subject.
type Prediction struct {
	Subject string  `json:"subject"`
	Item    string  `json:"item"`
	Group   string  `json:"group"`
	Score   float64 `json:"score"`
	Rank    int     `json:"rank"`
}

type replay struct {
	SnapshotID     string             `json:"snapshot_id,omitempty"`
	Excluded       map[string]int     `json:"excluded,omitempty"`
	ModelDigest    string             `json:"model_digest,omitempty"`
	InputSignature string             `json:"input_signature,omitempty"`
	ID             string             `json:"id"`
	RunID          string             `json:"run_id"`
	FeatureVersion string             `json:"feature_version"`
	FeatureName    string             `json:"feature_name"`
	CreatedAt      time.Time          `json:"created_at"`
	Rows           int                `json:"rows"`
	Metrics        map[string]float64 `json:"metrics"`
}

func sum(b []byte) string {
	d := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(d[:])
}

func taskFor(algorithm string) string {
	switch algorithm {
	case "popular", "content", "itemcf", "hybrid", "rank_lr", "rank_fm":
		return "recommendation"
	case "kmeans":
		return "clustering"
	case "logistic", "fm", "forest_classifier", "torch_mlp":
		return "classification"
	case "linear", "forest_regressor", "torch_regression":
		return "regression"
	case "isolation_forest":
		return "anomaly"
	case "variance", "correlation":
		return "selection"
	default:
		if IsTorch(algorithm) {
			return "recommendation"
		}
		return ""
	}
}

func checkConfig(c Config, d *data.Dataset) error {
	p := c.Params
	if p.Torch != nil || IsTorch(c.Algorithm) {
		return errors.New("PyTorch 模型和参数仅支持 Spark 特征处理与 GPU 训练")
	}
	if p.Hidden != nil || c.Algorithm == "mlp" || c.Algorithm == "rank_mlp" {
		return errors.New("多层感知机和隐藏层参数仅支持 Spark 训练")
	}
	task := taskFor(c.Algorithm)
	rec := task == "recommendation"
	binary := task == "classification" || c.Algorithm == "rank_lr" || c.Algorithm == "rank_fm"
	if _, err := proposals(c); err != nil {
		return err
	}
	if err := checkForest(c, d); err != nil {
		return err
	}
	fm := c.Algorithm == "fm" || c.Algorithm == "rank_fm"
	if (fm && (p.Factors < 1 || p.Factors > 16)) || (!fm && p.Factors != 0) {
		return errors.New("FM 需要 1–16 个隐因子，其他算法不接受该参数")
	}
	clustering := task == "clustering"
	if clustering {
		if p.Clusters < 2 || p.Clusters > 32 || p.Epochs < 1 || p.Epochs > 200 || p.Tolerance < 0 || p.Tolerance > 1 || p.Seed < 0 || p.Seed > 2147483647 || p.Loss != "" || p.L2 != 0 || p.LearningRate != 0 || p.Intercept || p.Selector != "" {
			return errors.New("请检查 K-Means 的簇数、轮次、种子与收敛容差")
		}
	} else if p.Clusters != 0 {
		return errors.New("只有 K-Means 可以设置簇数")
	}
	regression := task == "regression"
	if task == "" || strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.VersionName) == "" || len(c.Name) > 120 || len(c.VersionName) > 96 || strings.ContainsAny(c.Name+c.VersionName, "\n\r\x00") {
		return errors.New("请填写有效的模型名、版本名并选择支持的算法")
	}
	if p.Timeout < 1 || p.Timeout > 3600 {
		return errors.New("训练时限应为 1–3600 秒")
	}
	if rec {
		if !d.Recommendation || d.LabelKind != "binary" {
			return errors.New("推荐训练需要主体、物品与二元正向标签")
		}
		if c.Algorithm == "popular" && p.Pool > 30 || c.Algorithm == "content" && p.Pool > 50 {
			return errors.New("热门路最多 30 个，内容路最多 50 个候选")
		}
		if p.TopK < 1 || p.TopK > 20 || p.Pool < p.TopK || p.Pool > 100 || p.GroupLimit < 1 || p.GroupLimit > 20 {
			return errors.New("Top K 与每类上限应为 1–20，候选池应在 K–100 之间")
		}
		if c.Algorithm == "hybrid" || c.Algorithm == "rank_lr" || c.Algorithm == "rank_fm" {
			if len(p.Routes) < 2 || len(p.Routes) > 3 {
				return errors.New("请至少配置两条不同的召回路")
			}
			for i, r := range p.Routes {
				if !slices.Contains([]string{"popular", "itemcf", "content"}, r) || slices.Contains(p.Routes[:i], r) {
					return errors.New("召回路重复或不受支持")
				}
			}
		} else if len(p.Routes) > 0 {
			return errors.New("单路召回不接受额外路径")
		}
	} else if p.TopK != 0 || p.GroupLimit != 0 || p.Pool != 0 || len(p.Routes) > 0 {
		return errors.New("当前任务不使用推荐参数")
	}
	if binary {
		if d.LabelKind != "binary" || p.Loss != "bce" || p.Threshold <= 0 || p.Threshold >= 1 || p.PositiveWeight <= 0 || p.PositiveWeight > 1000 || p.NegativeRatio < 0 || p.NegativeRatio > 100 || p.Seed < 0 || p.Seed > 2147483647 {
			return errors.New("请选择二分类特征，检查正类权重、阈值、负样本上限与种子")
		}
	} else if p.PositiveWeight != 0 || p.NegativeRatio != 0 || p.Threshold != 0 || (!clustering && p.Forest == nil && p.Seed != 0) {
		return errors.New("当前任务不支持负采样或类别权重")
	}
	if regression {
		if d.LabelKind != "regression" || !slices.Contains([]string{"mse", "mae", "huber"}, p.Loss) {
			return errors.New("回归需要连续标签和对应的回归损失")
		}
		if p.Loss == "huber" && p.Huber <= 0 {
			return errors.New("Huber 转折点必须大于零")
		}
	}
	if p.Loss != "huber" && p.Huber != 0 {
		return errors.New("当前损失不使用 Huber 参数")
	}
	if p.Forest != nil {
		if p.Epochs != 0 || p.Intercept || p.L2 != 0 || p.LearningRate != 0 || p.Tolerance != 0 {
			return errors.New("森林不接受梯度迭代参数，请配置树数和采样策略")
		}
	} else if regression || binary {
		if p.Epochs < 1 || p.Epochs > 500 || p.LearningRate <= 0 || p.LearningRate > 1 || p.L2 < 0 || p.L2 > 10 || p.Tolerance < 0 || p.Tolerance > 1 {
			return errors.New("迭代次数应在 1–500，学习率在 (0,1]，L2 在 0–10，容差在 0–1")
		}
	} else if !clustering && (p.Epochs != 0 || p.Intercept || p.Loss != "" || p.L2 != 0 || p.LearningRate != 0 || p.Tolerance != 0) {
		return errors.New("统计任务不接受迭代优化参数")
	}
	if p.Selector != "" && (!slices.Contains([]string{"variance", "correlation"}, p.Selector) || rec || task == "selection") {
		return errors.New("该任务无法连接此筛选器")
	}
	sel := p.Selector
	if task == "selection" {
		sel = c.Algorithm
	}
	if p.Variance < 0 || p.Correlation < 0 || p.Correlation > 1 || (sel == "correlation" && p.Correlation == 0) || (sel != "correlation" && p.Correlation != 0) || (sel == "" && p.Variance != 0) {
		return errors.New("请检查方差与相关性阈值")
	}
	if !rec && len(d.Columns) == 0 {
		return errors.New("至少选择一个可用特征")
	}
	return nil
}

func preflight(ctx context.Context, c Config, d *data.Dataset) (plan, error) {
	return inspectInput(ctx, c, d, true)
}

// A sealed predictor can score a smaller compatible snapshot without refitting
// trees, sampling negatives, measuring importance or selecting hyperparameters.
func inspectInput(ctx context.Context, c Config, d *data.Dataset, fitting bool) (plan, error) {
	return inspectInputFor(ctx, c, d, fitting, false)
}

func inspectInputFor(ctx context.Context, c Config, d *data.Dataset, fitting, spark bool) (plan, error) {
	check := checkConfig
	if spark && IsTorch(c.Algorithm) {
		check = checkTorchConfig
	}
	if err := check(c, d); err != nil {
		return plan{}, err
	}
	pl := plan{Config: c, Task: taskFor(c.Algorithm), FeatureName: d.Name, SnapshotID: d.SnapshotID, Signature: d.Signature, Columns: len(d.Columns), Counts: map[string]int{}, Expires: time.Now().UTC().Add(30 * time.Minute)}
	if len(d.Rows) > 1_000_000 || len(d.Columns) > 512 || int64(len(d.Rows))*int64(max(len(d.Columns), 1)) > 24_000_000 {
		return plan{}, errors.New("本机样本预算不足，请缩小数据量或选择集群")
	}
	h := sha256.New()
	users, items := map[string]bool{}, map[string]bool{}
	eligible, positive := map[string]int{}, map[string]int{}
	weightSums := map[string]float64{}
	plainRecall := pl.Task == "recommendation" && c.Algorithm != "rank_lr" && c.Algorithm != "rank_fm" && !IsTorch(c.Algorithm)
	ids := make(map[string]bool, len(d.Rows))
	for i, r := range d.Rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return plan{}, ctx.Err()
		}
		if r.ID == "" || ids[r.ID] || len(r.X) != len(d.Columns) || !slices.Contains([]string{"train", "valid", "test"}, r.Split) || !finite(r.Weight) || r.Weight < 0 || !finite(r.Y) || (d.LabelKind == "binary" && r.Y != 0 && r.Y != 1) {
			return plan{}, fmt.Errorf("样本 %d 的编号、标签、切分或权重不合法", i+1)
		}
		for _, v := range r.X {
			if !finite(v) {
				return plan{}, fmt.Errorf("样本 %d 含非有限值", i+1)
			}
		}
		ids[r.ID] = true
		pl.Counts[r.Split]++
		if fitting && r.Weight > 0 {
			if plainRecall && r.Weight != 1 {
				return plan{}, errors.New("纯召回按去重人数和历史计数计算，不支持非单位权重。请移除权重或使用带权精排")
			}
			eligible[r.Split]++
			weight := r.Weight
			if r.Y == 1 {
				positive[r.Split]++
				if c.Params.Loss == "bce" && r.Split == "train" {
					weight *= c.Params.PositiveWeight
				}
			}
			weightSums[r.Split] += weight
			if !finite(weightSums[r.Split]) || weight <= 0 {
				return plan{}, errors.New("有效样本权重溢出，请调整权重或正类系数")
			}
		}
		if pl.Task == "recommendation" {
			if r.User == "" || r.Item == "" {
				return plan{}, errors.New("缺少推荐主体键或物品键")
			}
			users[r.User], items[r.Item] = true, true
		}
		if r.Split != "train" {
			fmt.Fprintf(h, "%q:%q:%q:%q:%g:%g\n", r.Split, r.ID, r.User, r.Item, r.Y, r.Weight)
		}
	}
	if fitting && c.Params.Search != nil {
		if eligible["valid"] == 0 {
			return plan{}, errors.New("缺少正权重验证样本，不能执行超参数搜索")
		}
		if c.Params.Search.Metric == "auc" && (positive["valid"] == 0 || positive["valid"] == eligible["valid"]) {
			return plan{}, errors.New("验证分区只有一个有效类别，无法按 AUC 选参。请选择损失或调整数据")
		}
	}
	if fitting && c.Params.Loss == "bce" && (positive["train"] == 0 || positive["train"] == eligible["train"]) {
		return plan{}, errors.New("二分类训练分区必须同时包含正权重的正样本和已观测负样本")
	}
	if fitting && pl.Task == "clustering" && eligible["train"] < c.Params.Clusters {
		return plan{}, errors.New("聚类数超过有效训练行数")
	}
	if fitting && eligible["train"] == 0 {
		return plan{}, errors.New("训练分区缺少正权重样本，请调整切分或权重")
	}
	if c.Params.Forest != nil && fitting {
		budget, err := estimateForest(c, d, spark)
		if err != nil {
			return plan{}, err
		}
		pl.ForestBudget = &budget
	} else if f := c.Params.Forest; f != nil && int64(len(d.Rows))*int64(f.Trees)*int64(f.Depth) > 1_800_000_000 {
		return plan{}, errors.New("森林回放超过本机预算，请缩小数据范围")
	}
	if !spark && pl.Task == "recommendation" && (int64(len(users))*int64(len(items)) > 18_000_000 || int64(len(users))*int64(c.Params.Pool) > 1_000_000) {
		return plan{}, errors.New("本机召回预算不足，建议缩小样本或切换 Spark")
	}
	fmt.Fprintf(h, "%s:%s:%s:%d:%d", pl.Task, d.LabelKind, d.SnapshotID, c.Params.TopK, c.Params.GroupLimit)
	pl.Cohort = evaluationCohort(hex.EncodeToString(h.Sum(nil)), d.TargetSignature)
	b, err := json.Marshal(pl)
	if err != nil {
		return plan{}, err
	}
	pl.Digest = sum(b)
	return pl, nil
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }
