package sink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"
)

// HDFS 只在已授权的数据域挂载卷上追加，不注册 Hive 分区或替换其他交付号。
func hdfsScope(t *target) (string, error) {
	c := t.credentials
	if !filepath.IsAbs(c.Mount) || c.DSN != "" || c.Bearer != "" || c.Origin != "" || c.CAFile != "" || t.Prefix != "" || t.Path != "" || !slices.Equal(t.Modes, []string{"append"}) {
		return "", badConfig
	}
	root, err := filepath.EvalSymlinks(c.Mount)
	if err != nil || root == "/" {
		return "", badConfig
	}
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return "", badConfig
	}
	t.credentials.Mount = root
	return "hdfs:" + root, nil
}

type detail struct {
	Date       string `parquet:"business_date"`
	Scene      string `parquet:"scene"`
	ID         string `parquet:"delivery_id"`
	Key        string `parquet:"query_key"`
	Item       string `parquet:"item_id"`
	Rank       int32  `parquet:"rank"`
	Reason     string `parquet:"reason"`
	Build      string `parquet:"build_id"`
	Generation int64  `parquet:"generation"`
	Until      int64  `parquet:"valid_until,timestamp(microsecond:utc)"`
}

type keyCount struct {
	Key   string `parquet:"query_key"`
	Count int32  `parquet:"count"`
}

type hdfsPart struct {
	Path   string `json:"relative_path"`
	Rows   int    `json:"rows"`
	Bytes  int    `json:"bytes"`
	Digest string `json:"sha256"`
}

type hdfsManifest struct {
	Batch
	Format int        `json:"format"`
	Parts  []hdfsPart `json:"parts"`
}

// matches 把接收端清单与发送前的交付意图逐项核对。空键不进入结果表，
// 因此不能只凭结果摘要签收。旧控制库仅持有行数、结果摘要和配置摘要。
func (m hdfsManifest) matches(b Batch) bool {
	if m.ID != b.ID || m.Spec != b.Spec || m.Rows != b.Rows || m.Digest != b.Digest || m.ConfigHash != b.ConfigHash {
		return false
	}
	if b.Coverage == "" {
		return b.Keys == 0 && b.Empty == 0 && b.Until.IsZero() && (b.CatalogID == "" || b.CatalogID == m.CatalogID)
	}
	return m.CatalogID == b.CatalogID && m.Coverage == b.Coverage && m.Keys == b.Keys &&
		m.Empty == b.Empty && m.Until.Equal(b.Until)
}

var detailHeader = []string{"business_date", "scene", "delivery_id", "query_key", "item_id", "rank", "reason", "build_id", "generation", "valid_until"}
var countHeader = []string{"query_key", "count"}

func parquetPart[T any](dir, role string, index int, values []T) (hdfsPart, error) {
	var buf bytes.Buffer
	name := fmt.Sprintf("%s/part-%05d.parquet", role, index)
	if err := parquet.Write(&buf, values); err != nil {
		return hdfsPart{}, err
	}
	if buf.Len() > 32<<20 {
		return hdfsPart{}, ErrRejected
	}
	if err := write(filepath.Join(dir, name), buf.Bytes()); err != nil {
		return hdfsPart{}, err
	}
	return hdfsPart{name, len(values), buf.Len(), fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))}, nil
}

// project 逐键同步消费两张封存表，同一键不跨片。空键只进入覆盖表。
func project(ctx context.Context, from, dir string, b Batch, format int) (hdfsManifest, error) {
	m := hdfsManifest{Batch: b, Format: format}
	f, err := os.Open(filepath.Join(from, "result.csv"))
	if err != nil {
		return m, err
	}
	defer f.Close()
	g, err := os.Open(filepath.Join(from, "coverage.csv"))
	if err != nil {
		return m, err
	}
	defer g.Close()
	details, coverage := csv.NewReader(f), csv.NewReader(g)
	if header, err := details.Read(); err != nil || !slices.Equal(header, detailHeader) {
		return m, ErrRejected
	}
	if header, err := coverage.Read(); err != nil || !slices.Equal(header, countHeader) {
		return m, ErrRejected
	}
	var data []detail
	var keys []keyCount
	flush := func() error {
		if len(keys) == 0 {
			return nil
		}
		i := len(m.Parts) / 2
		var a hdfsPart
		var err error
		if format == 2 {
			a, err = writeHivePart(dir, i, data, b)
		} else {
			a, err = parquetPart(dir, "data", i, data)
		}
		if err != nil {
			return err
		}
		z, err := parquetPart(dir, "coverage", i, keys)
		if err != nil {
			return err
		}
		m.Parts = append(m.Parts, a, z)
		data, keys = nil, nil
		return nil
	}
	rowCount, empty := 0, 0
	for i := 0; i < b.Keys; i++ {
		if err := ctx.Err(); err != nil {
			return m, err
		}
		key, err := coverage.Read()
		if err != nil || key[0] == "" {
			return m, ErrRejected
		}
		count, err := strconv.Atoi(key[1])
		if err != nil || count < 0 || count > b.Spec.K {
			return m, ErrRejected
		}
		if len(data)+count > 4096 || len(keys) >= 4096 {
			if err := flush(); err != nil {
				return m, err
			}
		}
		keys = append(keys, keyCount{key[0], int32(count)})
		if count == 0 {
			empty++
		}
		seen := map[string]bool{}
		for rank := 1; rank <= count; rank++ {
			r, err := details.Read()
			if err != nil || r[0] != b.Spec.Date || r[1] != b.Spec.Scene || r[2] != b.ID || r[3] != key[0] || r[4] == "" || seen[r[4]] || b.Spec.By == "item" && r[3] == r[4] ||
				r[5] != strconv.Itoa(rank) || r[6] == "" || r[7] != b.Spec.Build || r[8] != strconv.FormatInt(b.Spec.Generation, 10) || r[9] != b.Until.UTC().Format(time.RFC3339Nano) {
				return m, ErrRejected
			}
			seen[r[4]] = true
			data = append(data, detail{r[0], r[1], r[2], r[3], r[4], int32(rank), r[6], r[7], b.Spec.Generation, b.Until.UnixMicro()})
			rowCount++
		}
	}
	if _, err = details.Read(); !errors.Is(err, io.EOF) {
		return m, ErrRejected
	}
	if _, err = coverage.Read(); !errors.Is(err, io.EOF) || rowCount != b.Rows || b.Empty != empty {
		return m, ErrRejected
	}
	if err = flush(); err != nil {
		return m, err
	}
	return m, nil
}

func mountedRead(dir, name string, maxBytes int) ([]byte, error) {
	f, err := os.OpenInRoot(dir, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > int64(maxBytes) {
		return nil, errUnknown
	}
	return io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
}

func readPart[T any](dir, role string, i int, p hdfsPart) ([]T, error) {
	if p.Path != fmt.Sprintf("%s/part-%05d.parquet", role, i) || p.Rows < 0 || p.Rows > 4096 || p.Bytes <= 0 || p.Bytes > 32<<20 {
		return nil, errUnknown
	}
	data, err := mountedRead(dir, p.Path, p.Bytes)
	if err != nil || len(data) != p.Bytes || fmt.Sprintf("%x", sha256.Sum256(data)) != p.Digest {
		return nil, errUnknown
	}
	file, err := parquet.OpenFile(bytes.NewReader(data), int64(p.Bytes))
	if err != nil || file.NumRows() != int64(p.Rows) || !parquet.EqualNodes(file.Schema(), parquet.SchemaOf(new(T))) {
		return nil, errUnknown
	}
	rows, err := parquet.Read[T](bytes.NewReader(data), int64(p.Bytes))
	if err != nil || len(rows) != p.Rows {
		return nil, errUnknown
	}
	return rows, nil
}

// audit 对 Parquet 实际行重建规范 CSV 摘要，防止仅改清单和完成标记就能冒认原回执。
func (m hdfsManifest) audit(ctx context.Context, dir string) error {
	if m.Format != 1 && m.Format != 2 || len(m.Parts) == 0 || len(m.Parts)%2 != 0 || m.Keys < 1 || m.Empty >= m.Keys {
		return errUnknown
	}
	dataHash, keyHash := sha256.New(), sha256.New()
	writer, coverage := csv.NewWriter(dataHash), csv.NewWriter(keyHash)
	if writer.Write(detailHeader) != nil || coverage.Write(countHeader) != nil {
		return errUnknown
	}
	var n, keys, empty int
	for i := 0; i < len(m.Parts); i += 2 {
		if ctx.Err() != nil {
			return errUnknown
		}
		var data []detail
		var err error
		if m.Format == 2 {
			data, err = m.readHivePart(dir, i/2, m.Parts[i])
		} else {
			data, err = readPart[detail](dir, "data", i/2, m.Parts[i])
		}
		if err != nil {
			return err
		}
		counts, err := readPart[keyCount](dir, "coverage", i/2, m.Parts[i+1])
		if err != nil {
			return err
		}
		offset := 0
		for _, row := range counts {
			count := int(row.Count)
			if row.Key == "" || count < 0 || count > m.Spec.K || offset+count > len(data) {
				return errUnknown
			}
			keys++
			if count == 0 {
				empty++
			}
			if err := coverage.Write([]string{row.Key, strconv.Itoa(count)}); err != nil {
				return err
			}
			for rank, d := range data[offset : offset+count] {
				if d.Key != row.Key || int(d.Rank) != rank+1 || d.Until != m.Until.UnixMicro() {
					return errUnknown
				}
				if err := writer.Write([]string{d.Date, d.Scene, d.ID, d.Key, d.Item, strconv.Itoa(rank + 1), d.Reason, d.Build, strconv.FormatInt(d.Generation, 10), m.Until.UTC().Format(time.RFC3339Nano)}); err != nil {
					return err
				}
				n++
			}
			offset += count
		}
		if offset != len(data) {
			return errUnknown
		}
	}
	writer.Flush()
	coverage.Flush()
	if writer.Error() != nil || coverage.Error() != nil || n != m.Rows || keys != m.Keys || empty != m.Empty || fmt.Sprintf("%x", dataHash.Sum(nil)) != m.Digest || fmt.Sprintf("%x", keyHash.Sum(nil)) != m.Coverage {
		return errUnknown
	}
	return nil
}

func mountDir(path string, create bool) bool {
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return false
		}
	}
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// fence 按日期、场景与查询类型串行创建单调的代次记录。崩溃留下的锁需先人工对账。
func fence(root string, spec Spec) (func(), error) {
	parent := filepath.Join(root, "fences")
	dir := filepath.Join(parent, strings.Join([]string{spec.Date, spec.Scene, spec.By}, "_"))
	lock := filepath.Join(dir, ".commit")
	if !mountDir(parent, true) || !mountDir(dir, true) || os.Mkdir(lock, 0700) != nil {
		return nil, ErrRejected
	}
	release := func() { _ = os.Remove(lock) }
	entries, err := os.ReadDir(dir)
	if err != nil {
		release()
		return nil, ErrRejected
	}
	for _, entry := range entries {
		if entry.Name() == ".commit" {
			continue
		}
		generation, err := strconv.ParseInt(entry.Name(), 10, 64)
		if err != nil || generation > spec.Generation {
			release()
			return nil, ErrRejected
		}
	}
	if !mountDir(filepath.Join(dir, strconv.FormatInt(spec.Generation, 10)), true) {
		release()
		return nil, ErrRejected
	}
	return release, nil
}

func commitHDFS(ctx context.Context, t *target, from string, b Batch) (string, error) {
	root := t.credentials.Mount
	versions := filepath.Join(root, "versions")
	if t.hash != b.ConfigHash || !mountDir(root, false) || !mountDir(versions, true) {
		return "", ErrRejected
	}
	dir := filepath.Join(versions, b.ID)
	if err := os.Mkdir(dir, 0700); errors.Is(err, os.ErrExist) {
		return lookupHDFS(ctx, t, b)
	} else if err != nil {
		return "", ErrRejected
	}
	pending := true
	defer func() {
		if pending {
			_ = os.RemoveAll(dir)
		}
	}()
	if !mountDir(filepath.Join(dir, "data"), true) || !mountDir(filepath.Join(dir, "coverage"), true) {
		return "", ErrRejected
	}
	m, err := project(ctx, from, dir, b, 1)
	if err != nil || m.audit(ctx, dir) != nil {
		return "", ErrRejected
	}
	raw, err := json.Marshal(m)
	if err != nil || len(raw) > 8<<20 || write(filepath.Join(dir, "manifest.json"), raw) != nil {
		return "", ErrRejected
	}
	marker := fmt.Sprintf("%x", sha256.Sum256(raw))
	actual, err := checksum(filepath.Join(dir, "manifest.json"))
	if err != nil || actual != marker || write(filepath.Join(dir, "_READY"), []byte(marker)) != nil {
		return "", ErrRejected
	}
	release, err := fence(root, b.Spec)
	if err != nil {
		return "", err
	}
	defer release()
	if ctx.Err() != nil || !b.Until.After(time.Now()) {
		return "", ErrRejected
	}
	// 从发出重命名开始必须保留现场，不能推测失败并删除可能已被下游消费的版本。
	pending = false
	if err := os.Rename(filepath.Join(dir, "_READY"), filepath.Join(dir, "_SUCCESS")); err != nil {
		return "", errUnknown
	}
	return lookupHDFS(ctx, t, b)
}

func lookupHDFS(ctx context.Context, t *target, b Batch) (string, error) {
	root := t.credentials.Mount
	parent := filepath.Join(root, "versions")
	dir := filepath.Join(parent, b.ID)
	if !mountDir(root, false) || !mountDir(parent, false) || !mountDir(dir, false) {
		return "", errUnknown
	}
	marker, err := mountedRead(dir, "_SUCCESS", 64)
	if err != nil || len(marker) != 64 {
		return "", errUnknown
	}
	raw, err := mountedRead(dir, "manifest.json", 8<<20)
	var m hdfsManifest
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != string(marker) || json.Unmarshal(raw, &m) != nil ||
		m.Format != 1 || m.ConfigHash != t.hash || !m.matches(b) || m.audit(ctx, dir) != nil {
		return "", errUnknown
	}
	return "hdfs-" + string(marker), nil
}
