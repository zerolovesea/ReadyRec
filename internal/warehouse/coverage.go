package warehouse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/parquet-go/parquet-go"
	"readyrec/internal/dataset/history"
)

type targetRow struct {
	ID    string `parquet:"user_id"`
	Scene string `parquet:"scene"`
}

type transformerRow struct {
	Scene   string `parquet:"scene"`
	Cutoff  string `parquet:"cutoff"`
	Input   string `parquet:"input_digest"`
	Feature string `parquet:"feature_digest"`
	Grant   string `parquet:"grant_digest"`
}
type coverageRow struct {
	ID    string `parquet:"sample_id"`
	Count int64  `parquet:"n"`
	Scene string `parquet:"scene"`
}
type exclusionRow struct {
	ID   string `parquet:"user_id"`
	Item string `parquet:"course_id"`
}

type itemRow struct {
	ID     string `parquet:"sample_id"`
	Rank   int32  `parquet:"rank_no"`
	Item   string `parquet:"item_id"`
	Reason string `parquet:"reason"`
	Scene  string `parquet:"scene"`
}

func projection[T any](ctx context.Context, root, name string, entry child, consume func(T) error) (err error) {
	f, err := secureOpen(root, name)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, guardedReader{ctx, f})
	if err != nil || size != entry.Bytes || hex.EncodeToString(h.Sum(nil)) != entry.Digest {
		return invalidEvidence
	}
	// parquet-go 的类型投影构造器在遇到不兼容的外部列结构时会 panic。
	defer func() {
		if recover() != nil {
			err = invalidEvidence
		}
	}()
	source, err := parquet.OpenFile(f, size)
	if err != nil {
		return invalidEvidence
	}
	// 默认投影会给缺失列填零。这里必须区分真实空名单和丢失的计数列。
	expected := parquet.SchemaOf(new(T))
	for _, path := range expected.Columns() {
		want, _ := expected.Lookup(path...)
		actual, ok := source.Schema().Lookup(path...)
		if !ok || actual.MaxRepetitionLevel != 0 || actual.Node.Type().Kind() != want.Node.Type().Kind() {
			return invalidEvidence
		}
	}
	reader := parquet.NewGenericReader[T](source)
	defer reader.Close()
	rows := make([]T, 256)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := reader.Read(rows)
		total += int64(n)
		if total > entry.Rows {
			return invalidEvidence
		}
		for _, r := range rows[:n] {
			if e := consume(r); e != nil {
				return e
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || n == 0 {
			return invalidEvidence
		}
	}
	if total != entry.Rows {
		return invalidEvidence
	}
	return nil
}

func scan[T any](ctx context.Context, root string, p Part, consume func(T) error) error {
	raw, err := metadata(ctx, root, p.Path, 8<<20)
	var files []child
	if err != nil || digest(raw) != p.Digest || json.Unmarshal(raw, &files) != nil {
		return invalidEvidence
	}
	for _, entry := range files {
		if err := projection(ctx, root, filepath.Join(filepath.Dir(p.Path), entry.Name), entry, consume); err != nil {
			return err
		}
	}
	return nil
}

type subjectRows struct {
	covered        bool
	items, reasons []string
}

// checkModel 在审批前核对权重随附的训练元数据，防止把另一批模型装进同一封套。
func (c *Coordinator) checkModel(ctx context.Context, p Publication) error {
	if p.Manifest.Rows["transformer"] != 1 || p.Manifest.Rows["metrics"] != 1 {
		return invalidEvidence
	}
	for _, part := range p.Result.Parts {
		if part.Role != "transformer" || part.Rows == 0 {
			continue
		}
		return scan(ctx, filepath.Join(c.Config.Root, p.Job.Output), part, func(row transformerRow) error {
			at, err := time.Parse(time.RFC3339Nano, row.Cutoff)
			if err != nil || row.Scene != "home" || !at.Equal(p.Job.AsOf) || row.Input != p.Job.hashes["input"] || row.Grant != p.Job.hashes["grant"] || row.Feature != p.Job.hashes["feature"] {
				return invalidEvidence
			}
			return nil
		})
	}
	return invalidEvidence
}

// Walk 重验已发布版本，按逻辑桶号和主体键升序回调，含空名单。
// 调用方只写入隔离的暂存区。返回错误时不得提交已回调的部分结果。
func (c *Coordinator) Walk(ctx context.Context, p Publication, emit func(bucket int, subject string, items, reasons []string) error) error {
	if emit == nil {
		return invalidJob
	}
	d, err := c.decision(ctx, livePath)
	if err != nil || !d.matches(p) || d.Generation != p.Generation || d.Generation < 1 || !p.ValidUntil.After(c.Now()) {
		return invalidEvidence
	}
	fresh, err := c.sealed(ctx, p.Job.AttemptID, "predict")
	if err != nil {
		return err
	}
	if !d.matches(fresh) {
		return invalidEvidence
	}
	if err := c.walk(ctx, fresh, "", emit); err != nil {
		return err
	}
	current, err := c.decision(ctx, livePath)
	if err != nil || d != current || !p.ValidUntil.After(c.Now()) {
		return invalidEvidence
	}
	var model parentRef
	if err := c.document(ctx, fresh.Job, "model", &model); err != nil {
		return err
	}
	return c.checkRevocation(model.Attempt)
}

func (c *Coordinator) walk(ctx context.Context, p Publication, requested string, emit func(int, string, []string, []string) error) error {
	// sealed 每次均重读全部文件并验签。仅对刚核过同一清单的读取省去再次解码候选，
	// 进程重启、清单更新或只预览一个桶时均不复用部分核验结论。
	stamp := c.lastChecked.Load()
	checkRoutes := stamp == nil || *stamp != p.Manifest.Digest
	data, err := c.upstream(ctx, p.Job, "input", "prepare")
	if err != nil {
		return err
	}
	targets := filepath.Join(c.Config.Root, data.Job.Output)
	results := filepath.Join(c.Config.Root, p.Job.Output)
	var definition history.Prepare
	definition.Source.Domain, definition.Source.Entity = "course", "subject"
	definition.Execution.Buckets = p.Job.BucketCount
	entries := map[key]Part{}
	for _, parts := range [][]Part{data.Result.Parts, p.Result.Parts} {
		for _, part := range parts {
			entries[key{part.Role, part.Bucket}] = part
		}
	}
	start, stop := 0, p.Job.BucketCount
	if requested != "" {
		start = definition.Bucket(requested)
		stop = start + 1
	}
	active, err := c.catalog(ctx, data, definition)
	if err != nil {
		return err
	}
	var authorized map[string]string
	end := start
	for bucket := start; bucket < stop; bucket++ {
		if bucket == end {
			var count int64
			for end < stop {
				next := entries[key{"targets", end}].Rows
				if count+next > maxBucketSubjects {
					break
				}
				count += next
				end++
			}
			if bucket == end {
				return ErrCoverage
			}
			authorized, err = c.authorized(ctx, data.Job, definition, bucket, end)
			if err != nil {
				return err
			}
			if int64(len(authorized)) != count {
				return ErrCoverage
			}
			if _, ok := authorized[requested]; requested != "" && !ok {
				return invalidEvidence
			}
		}

		target := entries[key{"targets", bucket}]
		coverage := entries[key{"coverage", bucket}]
		items := entries[key{"results", bucket}]
		if coverage.Rows != target.Rows || target.Rows > maxBucketSubjects || items.Rows > int64(p.Strategy.TopK)*target.Rows {
			return ErrCoverage
		}
		rows := map[string]*subjectRows{}
		if err := scan(ctx, targets, target, func(row targetRow) error {
			if _, ok := authorized[row.ID]; row.ID == "" || !ok || row.Scene != "home" || rows[row.ID] != nil || definition.Bucket(row.ID) != bucket {
				return ErrCoverage
			}
			rows[row.ID] = &subjectRows{}
			return nil
		}); err != nil {
			return err
		}
		if err := scan(ctx, targets, entries[key{"features.user", bucket}], func(row userRow) error {
			expected, ok := authorized[row.ID]
			if !ok || rows[row.ID] == nil || row.Interests != expected {
				return ErrCoverage
			}
			delete(authorized, row.ID)
			return nil
		}); err != nil {
			return err
		}
		if err := scan(ctx, results, coverage, func(row coverageRow) error {
			s := rows[row.ID]
			if s == nil || s.covered || row.Scene != "home" || row.Count < 0 || row.Count > int64(p.Strategy.TopK) {
				return ErrCoverage
			}
			s.covered = true
			s.items, s.reasons = make([]string, row.Count), make([]string, row.Count)
			return nil
		}); err != nil {
			return err
		}
		if err := scan(ctx, results, items, func(row itemRow) error {
			s := rows[row.ID]
			rank := int(row.Rank) - 1
			if _, ok := active[row.Item]; !ok || s == nil || row.Scene != "home" || row.Item == "" || rank < 0 || rank >= len(s.items) || s.items[rank] != "" || slices.Contains(s.items, row.Item) ||
				!p.Strategy.accepts(row.Reason) {
				return ErrCoverage
			}
			s.items[rank], s.reasons[rank] = row.Item, row.Reason
			return nil
		}); err != nil {
			return err
		}
		if bucket+1 == end && len(authorized) != 0 {
			return ErrCoverage
		}
		excluded := make(map[exclusionRow]bool)
		if err := scan(ctx, targets, entries[key{"exclusions", bucket}], func(row exclusionRow) error {
			s := rows[row.ID]
			if s == nil || row.Item == "" || slices.Contains(s.items, row.Item) {
				return ErrCoverage
			}
			if checkRoutes {
				excluded[row] = true
			}
			return nil
		}); err != nil {
			return err
		}
		if checkRoutes {
			if err := verifyRoutes(ctx, results, entries[key{"candidates", bucket}], p.Strategy, active, rows, excluded); err != nil {
				return err
			}
		}
		for _, id := range slices.Sorted(maps.Keys(rows)) {
			if err := ctx.Err(); err != nil {
				return err
			}
			r := rows[id]
			if !r.covered || slices.Contains(r.items, "") {
				return ErrCoverage
			}
			groups := map[string]int{}
			for _, item := range r.items {
				if group := active[item]; group != "" {
					groups[group]++
					if groups[group] > p.Strategy.MaxPerGroup {
						return ErrCoverage
					}
				}
			}
			if emit != nil && (requested == "" || id == requested) {
				if err := emit(bucket, id, r.items, r.reasons); err != nil {
					return err
				}
			}
		}
	}
	if requested == "" && checkRoutes && p.Manifest.Digest != "" {
		verified := p.Manifest.Digest
		c.lastChecked.Store(&verified)
	}
	return nil
}
