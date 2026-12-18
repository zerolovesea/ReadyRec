package warehouse

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"readyrec/internal/dataset/history"
)

// PreviewItem 只返回候选的名次、课程编号和首路理由。
type PreviewItem struct {
	Rank   int    `json:"rank"`
	Item   string `json:"item_id"`
	Reason string `json:"reason"`
}

// Preview 对齐批次预览契约。不会返回主体号、分片路径和其他人的候选。
type Preview struct {
	BuildID string        `json:"build_id"`
	Items   []PreviewItem `json:"items"`
	Reasons []string      `json:"reasons"`
}

// Preview 校验单个完整封存的生产预测，不要求已经发布。只解码目标逻辑桶的名单。
func (c *Coordinator) Preview(ctx context.Context, attempt, subject string, topK int) (Preview, error) {
	if topK < 1 || topK > 20 || subject == "" || !utf8.ValidString(subject) || utf8.RuneCountInString(subject) > 128 || strings.TrimSpace(subject) != subject || strings.IndexFunc(subject, unicode.IsControl) >= 0 {
		return Preview{}, invalidJob
	}
	decisions.Lock()
	defer decisions.Unlock()
	if !c.previewAllowed(ctx, attempt) {
		return Preview{}, invalidEvidence
	}
	p, err := c.sealed(ctx, attempt, "predict")
	if err != nil {
		return Preview{}, err
	}
	if topK > p.Strategy.TopK {
		return Preview{}, invalidJob
	}
	var limit scope
	if err := c.document(ctx, p.Job, "scope", &limit); err != nil || limit.Rows != p.Manifest.Rows["coverage"] {
		return Preview{}, ErrCoverage
	}
	out := Preview{BuildID: p.Job.OwnerID, Items: []PreviewItem{}, Reasons: []string{}}
	found := false
	err = c.walk(ctx, p, subject, func(_ int, id string, items, reasons []string) error {
		if found || id != subject {
			return ErrCoverage
		}
		found = true
		for i, item := range items[:min(topK, len(items))] {
			out.Items = append(out.Items, PreviewItem{i + 1, item, reasons[i]})
		}
		if len(items) == 0 {
			out.Reasons = append(out.Reasons, "NO_ELIGIBLE_ITEMS")
		} else if len(items) < topK {
			out.Reasons = append(out.Reasons, "INSUFFICIENT_ELIGIBLE_ITEMS")
		}
		return nil
	})
	if err != nil {
		return Preview{}, err
	}
	var grant permission
	now := c.Now()
	if !found || c.document(ctx, p.Job, "grant", &grant) != nil || !grant.Until.After(now) || !c.Config.Expires.After(now) {
		return Preview{}, invalidEvidence
	}
	return out, nil
}

const maxBucketSubjects = 250000

// dimension 逐行读取已冻结的原始投影。所有读取均复核文件摘要和数量。
func (c *Coordinator) dimension(ctx context.Context, data Job, role string, consume func(map[string]int, []string) error) error {
	var input map[string]inputFile
	if err := c.document(ctx, data, "input", &input); err != nil {
		return err
	}
	src := input[role]
	f, err := secureOpen(c.Config.Root, src.Ref)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	r := csv.NewReader(io.TeeReader(guardedReader{ctx, f}, h))
	r.ReuseRecord = true
	header, err := r.Read()
	if err != nil {
		return invalidEvidence
	}
	fields := map[string]int{}
	for _, name := range columns[role] {
		index := slices.Index(header, name)
		if index < 0 {
			return invalidEvidence
		}
		fields[name] = index
	}
	var n int64
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || n >= src.Rows {
			return invalidEvidence
		}
		if err := consume(fields, row); err != nil {
			return err
		}
		n++
	}
	if n != src.Rows || hex.EncodeToString(h.Sum(nil)) != src.Digest {
		return invalidEvidence
	}
	return nil
}

// authorized 从已授权主体投影重建连续逻辑桶的键和兴趣。预览只保留请求所在桶。
func (c *Coordinator) authorized(ctx context.Context, data Job, definition history.Prepare, start, end int) (map[string]string, error) {
	keys := map[string]string{}
	err := c.dimension(ctx, data, "subjects", func(fields map[string]int, row []string) error {
		id := row[fields["user_id"]]
		if bucket := definition.Bucket(id); bucket >= start && bucket < end {
			if _, ok := keys[id]; ok || len(keys) >= maxBucketSubjects {
				return ErrCoverage
			}
			keys[id] = row[fields["interest_tags"]]
		}
		return nil
	})
	return keys, err
}

type userRow struct {
	ID        string `parquet:"user_id"`
	Interests string `parquet:"interest_tags"`
}

type catalogRow struct {
	ID       string `parquet:"course_id"`
	Tags     string `parquet:"tags"`
	Category string `parquet:"category"`
	Status   string `parquet:"status"`
}

// catalog 在同一授权批次内逐项核对原始目录和物品特征。校验后只保留在架课程及组别。
func (c *Coordinator) catalog(ctx context.Context, data Publication, definition history.Prepare) (map[string]string, error) {
	expected := map[string]catalogRow{}
	err := c.dimension(ctx, data.Job, "catalog", func(fields map[string]int, row []string) error {
		item := catalogRow{row[fields["course_id"]], row[fields["tags"]], row[fields["category"]], row[fields["status"]]}
		if _, seen := expected[item.ID]; seen || item.ID == "" || item.Status != "1" && item.Status != "0" {
			return ErrCoverage
		}
		expected[item.ID] = item
		return nil
	})
	if err != nil {
		return nil, err
	}
	active := map[string]string{}
	root := filepath.Join(c.Config.Root, data.Job.Output)
	for _, part := range data.Result.Parts {
		if part.Role != "features.item" {
			continue
		}
		err := scan(ctx, root, part, func(row catalogRow) error {
			want, ok := expected[row.ID]
			if !ok || want != row || definition.Bucket(row.ID) != part.Bucket {
				return ErrCoverage
			}
			delete(expected, row.ID)
			if row.Status == "1" {
				active[row.ID] = row.Category
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(expected) > 0 {
		return nil, ErrCoverage
	}
	return active, nil
}
