// Package delivery freezes approved Studio outputs and gates publication, reads and exports.
package delivery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	sceneID = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_-]{0,39}$")
	fileID  = regexp.MustCompile("^[a-zA-Z0-9一-龥][a-zA-Z0-9一-龥_-]{0,79}$")
)

type plan struct {
	Name       string   `json:"name"`
	Scene      string   `json:"scene"`
	RunIDs     []string `json:"run_ids"`
	TopK       int      `json:"top_k"`
	GroupLimit int      `json:"group_limit"`
	Diversity  float64  `json:"diversity"`
	Format     string   `json:"format"`
	Filename   string   `json:"filename"`
	Online     bool     `json:"online"`
}

func (p plan) check() error {
	if strings.TrimSpace(p.Name) == "" || len([]rune(p.Name)) > 100 || !sceneID.MatchString(p.Scene) {
		return errors.New("填写名称及字母开头的场景标识，仅支持字母、数字、下划线和短横线")
	}
	if !fileID.MatchString(p.Filename) || !slices.Contains([]string{"csv", "txt", "xlsx", "parquet"}, p.Format) {
		return errors.New("请确认文件格式。名称仅允许中文、英文、数字、下划线与短横线，不含扩展名")
	}
	if p.TopK < 1 || p.TopK > 100 || p.GroupLimit < 1 || p.GroupLimit > 100 || !(p.Diversity >= 0 && p.Diversity <= 1) {
		return errors.New("Top K 和每类上限须在 1 到 100 之间，多样性权重须在 0 到 1 之间")
	}
	if len(p.RunIDs) < 1 || len(p.RunIDs) > 6 {
		return errors.New("请选择 1 到 6 个已批准版本")
	}
	for i, id := range p.RunIDs {
		if id == "" || slices.Contains(p.RunIDs[:i], id) {
			return errors.New("请选择不重复的模型版本")
		}
	}
	return nil
}

type source struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	FeatureVersion string `json:"feature_version"`
	Task           string `json:"task"`
	Algorithm      string `json:"algorithm"`
	Digest         string `json:"digest"`
}
type candidate struct {
	key, item, group string
	score            float64
	rank             int
}
type input struct {
	source
	values []candidate
}
type entry struct {
	Item   string  `json:"item_id"`
	Rank   int     `json:"rank"`
	Score  float64 `json:"score"`
	Reason string  `json:"reason"`
}
type batch map[string][]entry
type release struct {
	plan
	ID          string    `json:"id"`
	Sources     []source  `json:"sources,omitempty"`
	State       string    `json:"state"`
	Digest      string    `json:"digest"`
	DataDigest  string    `json:"data_digest"`
	BlockDigest string    `json:"block_digest"`
	Generation  int       `json:"generation"`
	Expected    int       `json:"expected_generation"`
	Decision    string    `json:"decision,omitempty"`
	Created     time.Time `json:"created_at"`
	Until       time.Time `json:"valid_until"`
	Subjects    int       `json:"subjects"`
	Rows        int       `json:"rows"`
	Empty       int       `json:"empty"`
	Excluded    int       `json:"excluded"`
}
type blocked struct {
	Subjects map[string]bool
	Items    map[string]bool
}
type ranked struct {
	item, group, reason string
	score, value        float64
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
func digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return hash(b)
}

// compile validates a small, typed acyclic graph: approved sources, optional
// reciprocal rank fusion, diversity rerank and a bounded output contract.
func compile(ctx context.Context, r *release, inputs []input, deny blocked) (batch, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	if len(inputs) != len(r.RunIDs) {
		return nil, errors.New("模型依赖不完整")
	}
	first := inputs[0]
	rec := first.Task == "recommendation"
	if !rec && (len(inputs) != 1 || (first.Task != "classification" && first.Task != "regression" && first.Task != "clustering" && first.Task != "anomaly")) {
		return nil, errors.New("仅推荐任务支持多模型融合，特征筛选请接入预测模型")
	}
	keys := map[string]map[string]*ranked{}
	r.Sources = nil
	r.Excluded, r.Subjects, r.Rows, r.Empty = 0, 0, 0, 0
	for i, m := range inputs {
		if m.ID != r.RunIDs[i] || m.Task != first.Task || m.FeatureVersion != first.FeatureVersion {
			return nil, errors.New("融合要求使用相同的任务和特征版本")
		}
		r.Sources = append(r.Sources, m.source)
		seen := map[[2]string]bool{}
		present := map[string]bool{}
		for n, c := range m.values {
			if n%2048 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if c.key == "" || math.IsNaN(c.score) || math.IsInf(c.score, 0) {
				return nil, errors.New("预测键或分值无效")
			}
			if deny.Subjects[hash([]byte(c.key))] {
				continue
			}
			if i != 0 && keys[c.key] == nil {
				return nil, errors.New("各路模型的预测主体不一致")
			}
			if keys[c.key] == nil {
				keys[c.key] = map[string]*ranked{}
			}
			present[c.key] = true
			if rec && (c.item == "" || deny.Items[hash([]byte(c.item))]) {
				continue
			}
			pair := [2]string{c.key, c.item}
			if seen[pair] || (!rec && len(keys[c.key]) != 0) {
				return nil, errors.New("预测主体或物品重复")
			}
			seen[pair] = true
			row := keys[c.key][c.item]
			if row == nil {
				row = &ranked{item: c.item, group: c.group, score: c.score, reason: m.Algorithm}
				keys[c.key][c.item] = row
			} else if c.group != row.group {
				return nil, errors.New("同一物品的分组冲突")
			}
			row.value += 1 / (60 + float64(max(c.rank, 1)))
		}
		if len(present) != len(keys) {
			return nil, errors.New("各路模型的预测主体不一致")
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("没有可供发布的预测主体")
	}
	out := batch{}
	for k, g := range keys {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		pool := make([]ranked, 0, len(g))
		for _, row := range g {
			if len(inputs) > 1 {
				row.score = row.value
				row.reason = "rrf"
			}
			pool = append(pool, *row)
		}
		slices.SortFunc(pool, func(a, b ranked) int {
			if d := cmp.Compare(b.value, a.value); d != 0 {
				return d
			}
			return cmp.Compare(a.item, b.item)
		})
		// Reciprocal rank is monotonic. Normalize before MMR so diversity is
		// independent of score scales and the number of incoming sources.
		rows := make([]entry, 0, min(len(pool), r.TopK))
		groups := map[string]int{}
		for len(rows) < r.TopK && len(pool) > 0 {
			best := -1
			bestValue := math.Inf(-1)
			for j, a := range pool {
				if a.group != "" && groups[a.group] >= r.GroupLimit {
					continue
				}
				similarity := 0.
				if a.group != "" && groups[a.group] > 0 {
					similarity = 1
				}
				value := (1-r.Diversity)*a.value*61/float64(len(inputs)) - r.Diversity*similarity
				if best < 0 || value > bestValue {
					best = j
					bestValue = value
				}
			}
			if best < 0 {
				break
			}
			hit := pool[best]
			if best > 0 && r.Diversity > 0 {
				hit.reason += "+mmr"
			}
			rows = append(rows, entry{Item: hit.item, Score: hit.score, Rank: len(rows) + 1, Reason: hit.reason})
			groups[hit.group]++
			pool = slices.Delete(pool, best, best+1)
		}
		if len(rows) == 0 {
			r.Empty++
		}
		r.Rows += len(rows)
		r.Excluded += len(g) - len(rows)
		out[k] = rows
	}
	r.Subjects = len(out)
	r.BlockDigest = digest(deny)
	return out, nil
}

func (r release) seal() string {
	return digest([]any{r.ID, r.plan, r.Sources, r.Subjects, r.Rows, r.Empty, r.Excluded, r.ValidUntilKey(), r.DataDigest, r.BlockDigest})
}

// ValidUntilKey canonicalizes expiration for the sealed release digest.
func (r release) ValidUntilKey() string { return r.Until.UTC().Format(time.RFC3339Nano) }
func (r release) verify(data batch) error {
	if r.DataDigest == "" || r.Digest == "" || r.seal() != r.Digest || len(r.Sources) == 0 || r.Subjects != len(data) {
		return errors.New("批次清单不匹配")
	}
	count, empty := 0, 0
	for key, items := range data {
		if key == "" || len(items) > r.TopK {
			return errors.New("批次键或数量不符")
		}
		if len(items) == 0 {
			empty++
		}
		seen := map[string]bool{}
		for i, it := range items {
			if it.Rank != i+1 || seen[it.Item] || math.IsNaN(it.Score) || math.IsInf(it.Score, 0) {
				return errors.New("批次名次、分值或唯一性校验失败")
			}
			seen[it.Item] = true
			count++
		}
	}
	if count != r.Rows || empty != r.Empty {
		return fmt.Errorf("覆盖清单不符，实际 %d 行、%d 个空结果", count, empty)
	}
	return nil
}
