package source

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/parquet-go/parquet-go"
	"readyrec/internal/dataset"
)

// sealedBatch 由数据域登记的不可变输入。已封存的整批行数在回读后复核。
type sealedBatch struct {
	Observed time.Time `yaml:"observed_at"`
	Until    time.Time `yaml:"valid_until"`
	Sources  map[string]partition
}
type partition struct {
	Manifest string `yaml:"manifest_ref"`
	DT       string
	Revision int
	Rows     int
}
type lakePart struct {
	Path   string
	SHA256 string
	Rows   int
}
type lakeConfig struct {
	Roots     map[string]string
	Manifests map[string][]lakePart
	Java      string
	Classpath string
	URL       string
	User      string
	Password  string
}

func warehouseDriver(name string) bool {
	return name == "hdfs" || name == "hive" || name == "spark_sql"
}

func (d *definition) openLake(all map[string]*definition) error {
	if !safeRef.MatchString(d.Ref) {
		return configError()
	}
	body, err := boundedConfig(os.Getenv("RR_SOURCE_"+strings.ToUpper(d.Ref)+"_FILE"), true)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if dec.Decode(&d.lake) != nil || dec.Decode(new(any)) != io.EOF {
		return configError()
	}
	if d.Driver != "hdfs" && (!filepath.IsAbs(d.lake.Java) || d.lake.Classpath == "" || !strings.HasPrefix(d.lake.URL, "jdbc:hive2://")) {
		return configError()
	}
	for name, r := range d.Relations {
		if !dataset.ValidID(name) || len(r.Columns) == 0 || len(r.Columns) > 64 {
			return configError()
		}
		for i, col := range r.Columns {
			if !sqlIdentifier.MatchString(col) || slices.Contains(r.Columns[:i], col) {
				return configError()
			}
		}
		switch d.Driver {
		case "hdfs":
			if !filepath.IsAbs(d.lake.Roots[r.RootRef]) || r.Format != "parquet" {
				return configError()
			}
		case "spark_sql":
			source, relationName, ok := strings.Cut(r.Source, ".")
			if !ok || r.Template != "plays_v1" || all[source] == nil || all[source].Driver != "hive" {
				return configError()
			}
			parent, ok := all[source].Relations[relationName]
			if !ok {
				return configError()
			}
			for _, col := range r.Columns {
				if !slices.Contains(parent.Columns, col) {
					return configError()
				}
			}
			r.View, r.Partition = parent.View, parent.Partition
			d.Relations[name] = r
			fallthrough
		case "hive":
			if !validRelation("hive", r) || !sqlIdentifier.MatchString(r.Partition) {
				return configError()
			}
		}
	}
	return nil
}

// CheckBatch 拒绝未登记、超期和不完整的分区。传入 Metadata 不能代替部署方授权。
func (r *Registry) CheckBatch(in Input) error {
	if !r.Allowed(in.SourceID, in.Relation, in.Columns) {
		return dataset.Problem("SOURCE_FORBIDDEN", "请核对输入关系与投影授权")
	}
	d := r.sources[in.SourceID]
	if !warehouseDriver(d.Driver) {
		if in.BatchID != "" {
			return dataset.Problem("INVALID_BATCH", "普通来源不接受数仓批次")
		}
		return nil
	}
	b, part := r.partition(in)
	bad := dataset.Problem("INVALID_BATCH", "请登记已封存、未过期且行数完整的数仓批次")
	if in.BatchID == "" || b.Observed.IsZero() || b.Observed.After(r.now()) || !b.Until.After(r.now()) || part.Rows <= 0 || part.Rows > 10000 {
		return bad
	}
	if d.Driver == "hdfs" {
		files := d.lake.Manifests[part.Manifest]
		if len(files) == 0 || len(files) > 256 {
			return bad
		}
	} else if len(part.DT) != 8 || part.Revision <= 0 {
		return bad
	}
	return nil
}

func (r *Registry) partition(in Input) (sealedBatch, partition) {
	b := r.batches[in.BatchID]
	name := in.SourceID + "." + in.Relation
	if d := r.sources[in.SourceID]; d.Driver == "spark_sql" {
		name = d.Relations[in.Relation].Source
	}
	return b, b.Sources[name]
}

// ValidUntil 返回数仓批次允许的最晚消费时间。非数仓来源没有此项边界。
func (r *Registry) ValidUntil(in Input) time.Time {
	if r == nil || in.BatchID == "" {
		return time.Time{}
	}
	return r.batches[in.BatchID].Until
}

func (r *Registry) fromLake(ctx context.Context, d *definition, in Input) (*dataset.Table, error) {
	b, part := r.partition(in)
	table := &dataset.Table{ObservedAt: b.Observed, Columns: in.Columns}
	if d.Driver == "hdfs" {
		root := d.lake.Roots[d.Relations[in.Relation].RootRef]
		seen := map[string]bool{}
		for _, file := range d.lake.Manifests[part.Manifest] {
			if seen[file.Path] || !filepath.IsLocal(file.Path) || file.Rows <= 0 || len(table.Rows)+file.Rows > part.Rows {
				return nil, readFailure()
			}
			seen[file.Path] = true
			if err := readPart(ctx, root, file, table); err != nil {
				return nil, err
			}
		}
	} else if err := jdbc(ctx, d, in, part, table); err != nil {
		return nil, err
	}
	if len(table.Rows) != part.Rows || !b.Until.After(r.now()) {
		return nil, readFailure()
	}
	return table, table.Check()
}

func readPart(ctx context.Context, root string, part lakePart, t *dataset.Table) error {
	file, err := os.OpenInRoot(root, part.Path)
	if err != nil {
		return readFailure()
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > dataset.MaxBytes {
		return readFailure()
	}
	h := sha256.New()
	if _, err = io.Copy(h, file); err != nil || hex.EncodeToString(h.Sum(nil)) != part.SHA256 {
		return readFailure()
	}
	p, err := parquet.OpenFile(file, st.Size())
	if err != nil || p.NumRows() != int64(part.Rows) {
		return readFailure()
	}
	selectIndex := map[int]int{}
	columns := p.Schema().Columns()
	if len(columns) > 64 {
		return readFailure()
	}
	for i, c := range t.Columns {
		found := false
		for j, path := range columns {
			if len(path) == 1 && path[0] == c {
				selectIndex[j] = i
				found = true
			}
		}
		if !found {
			return dataset.Problem("SCHEMA_CHANGED", "Parquet 缺少登记列")
		}
	}
	reader := parquet.NewReader(p)
	defer reader.Close()
	rows := make([]parquet.Row, 128)
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		n, e := reader.ReadRows(rows)
		for _, raw := range rows[:n] {
			row := dataset.Row{Number: len(t.Rows) + 2, Values: make([]dataset.Cell, len(t.Columns))}
			used := map[int]bool{}
			for _, v := range raw {
				i, ok := selectIndex[v.Column()]
				if !ok {
					continue
				}
				if used[i] || v.RepetitionLevel() != 0 {
					return readFailure()
				}
				used[i] = true
				if v.IsNull() {
					row.Values[i].Null = true
					continue
				}
				value := v.String()
				if !utf8.ValidString(value) {
					return readFailure()
				}
				t.Bytes += int64(len(value))
				if t.Bytes > dataset.MaxBytes {
					return readFailure()
				}
				row.Values[i] = dataset.Cell{Value: value, Numeric: v.Kind() != parquet.ByteArray}
			}
			if len(used) != len(t.Columns) {
				return readFailure()
			}
			t.Rows = append(t.Rows, row)
		}
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil || n == 0 {
			return readFailure()
		}
	}
}

// jdbc 只传固定登记视图和获准列。凭据走匿名管道，子进程不继承应用令牌。
func jdbc(ctx context.Context, d *definition, in Input, part partition, t *dataset.Table) error {
	rel := d.Relations[in.Relation]
	cfg := d.lake
	request, err := json.Marshal(map[string]any{"url": cfg.URL, "user": cfg.User, "password": cfg.Password, "columns": in.Columns, "view": rel.View, "partition": rel.Partition, "dt": part.DT})
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, cfg.Java, "-Xmx256m", "-cp", cfg.Classpath, "org.readyrec.batch.Projection")
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = bytes.NewReader(request)
	cmd.Env = []string{"LANG=en_US.UTF-8"}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return readFailure()
	}
	if err = cmd.Start(); err != nil {
		return readFailure()
	}
	output, err := io.ReadAll(io.LimitReader(pipe, dataset.MaxBytes+1))
	if err != nil || len(output) > dataset.MaxBytes {
		_ = cmd.Process.Kill()
	}
	if e := cmd.Wait(); e != nil || err != nil || len(output) > dataset.MaxBytes {
		return readFailure()
	}
	var result struct {
		Columns []string
		Rows    [][]*string
	}
	if json.Unmarshal(output, &result) != nil || !slices.Equal(result.Columns, in.Columns) || len(result.Rows) != part.Rows {
		return readFailure()
	}
	for _, values := range result.Rows {
		row := dataset.Row{Number: len(t.Rows) + 2}
		for _, v := range values {
			if v == nil {
				row.Values = append(row.Values, dataset.Cell{Null: true})
			} else {
				row.Values = append(row.Values, dataset.Cell{Value: *v})
			}
		}
		t.Rows = append(t.Rows, row)
	}
	return nil
}
