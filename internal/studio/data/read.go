package data

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"readyrec/internal/dataset"
	"readyrec/internal/source"
	"readyrec/internal/studio/core"
)

const (
	movieDigest = "50d2a982c66986937beb9ffb3aa76efe955bf3d5c6b761f4e3a7cd717c6a3229"
	rowLimit    = 100000
	cellLimit   = 1800000
)

type matrix struct {
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}
type problem string

// Error returns the validation message safe to display to the importer.
func (e problem) Error() string           { return string(e) }
func invalid(f string, args ...any) error { return problem(fmt.Sprintf(f, args...)) }

func number(v string) (float64, bool) {
	n, e := strconv.ParseFloat(v, 64)
	return n, e == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && math.Abs(n) <= 1e100
}
func isID(c string) bool {
	return strings.HasSuffix(strings.ToLower(c), "_id") || strings.EqualFold(c, "id")
}
func (m matrix) kinds() []string {
	result := make([]string, len(m.Columns))
	for j, c := range m.Columns {
		result[j] = "text"
		if isID(c) {
			continue
		}
		for _, row := range m.Rows {
			if row[j] == "" {
				continue
			}
			if _, ok := number(row[j]); !ok {
				result[j] = "text"
				break
			}
			result[j] = "number"
		}
	}
	return result
}

func decodeFile(ctx context.Context, file []byte, ext, delimiter string) (matrix, error) {
	var m matrix
	if len(file) > dataset.MaxBytes {
		return m, invalid("文件不能超过 10 MiB")
	}
	if ext == ".xlsx" {
		t, err := source.Read(ctx, "xlsx", file)
		if err != nil {
			return m, err
		}
		m.Columns = t.Columns
		for _, row := range t.Rows {
			values := make([]string, len(row.Values))
			for j, v := range row.Values {
				if v.Numeric && isID(t.Columns[j]) && v.Value != "" {
					return m, invalid("第 %d 行编号列 %s 需要原始文本，数字格式可能丢失前导零", row.Number, t.Columns[j])
				}
				values[j] = v.Value
			}
			m.Rows = append(m.Rows, values)
		}
	} else {
		if ext != ".csv" && ext != ".txt" && ext != ".tsv" {
			return m, invalid("请上传 CSV、TXT、TSV 或无公式的单表 XLSX")
		}
		if !utf8.Valid(file) || bytes.IndexByte(file, 0) >= 0 {
			return m, invalid("请另存为 UTF-8 文本文件")
		}
		r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(file, []byte("\xef\xbb\xbf"))))
		if delimiter == "" {
			if ext == ".csv" {
				delimiter = "comma"
			} else {
				delimiter = "tab"
			}
		}
		r.Comma = map[string]rune{"tab": '\t', "comma": ',', "pipe": '|', "semicolon": ';'}[delimiter]
		if r.Comma == 0 {
			return m, invalid("请选择合法的分隔符")
		}
		for {
			if ctx.Err() != nil {
				return m, ctx.Err()
			}
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				var pos *csv.ParseError
				if errors.As(err, &pos) {
					return m, invalid("第 %d 行第 %d 列解析失败，请检查引号、列数和分隔符", pos.Line, pos.Column)
				}
				return m, invalid("无法解析文本")
			}
			if len(row) > 64 || len(m.Rows) >= rowLimit || (len(m.Rows)+1)*len(row) > cellLimit {
				return m, invalid("最多支持 64 列、10 万行、180 万个单元格")
			}
			if m.Columns == nil {
				m.Columns = row
				continue
			}
			for _, v := range row {
				if len(v) > 16384 {
					return m, invalid("第 %d 行存在超过 16 KiB 的单元格", len(m.Rows)+2)
				}
			}
			m.Rows = append(m.Rows, row)
		}
	}
	if len(m.Rows) == 0 {
		return m, invalid("请至少提供一行表头和一行数据")
	}
	for i, c := range m.Columns {
		if !dataset.ValidID(c) || slices.Contains(m.Columns[:i], c) || strings.ContainsAny(c, ".\x00") {
			return m, invalid("第 %d 个列名为空、重复、含点或非法字符", i+1)
		}
	}
	return m, nil
}

func digest(b []byte) string { v := sha256.Sum256(b); return hex.EncodeToString(v[:]) }
func seal(ctx context.Context, s *core.Store, p, name, src string, m matrix) (Table, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return Table{}, err
	}
	if len(b) > 40<<20 {
		return Table{}, invalid("表编码后超过本机快照预算，请分批处理")
	}
	if ctx.Err() != nil {
		return Table{}, ctx.Err()
	}
	t := Table{Name: name, Source: src, Rows: len(m.Rows), Columns: m.Columns, Kinds: m.kinds(), Digest: digest(b)}
	dir := s.Dir(p)
	f, e := os.CreateTemp(dir, ".staged-*")
	if e != nil {
		return Table{}, e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return Table{}, e
	}
	return t, os.Rename(f.Name(), filepath.Join(dir, "relation-"+t.Digest+".json"))
}
func readTable(ctx context.Context, s *core.Store, p string, t Table) (matrix, error) {
	var m matrix
	if ctx.Err() != nil {
		return m, ctx.Err()
	}
	if t.Source == "hive" || t.Hive != nil {
		if err := authorizeHive(ctx, s, p, t); err != nil {
			return m, err
		}
	}
	// A materialized projection without its original grant cannot be
	// reauthorized by guessing a current registry entry from its table name.
	if t.Source == "projection" && (t.Grant == nil || t.Grant.Digest == "") {
		return m, invalid("来源投影缺少原始授权摘要，请重新登记并导入")
	}
	if t.Grant != nil {
		grant := *t.Grant
		if _, _, e := grant.resolve(ctx, t.Columns); e != nil {
			return m, e
		}
	}
	if _, e := hex.DecodeString(t.Digest); e != nil || len(t.Digest) != 64 {
		return m, invalid("清单摘要无效")
	}
	b, e := os.ReadFile(filepath.Join(s.Dir(p), "relation-"+t.Digest+".json"))
	if e != nil || digest(b) != t.Digest || json.Unmarshal(b, &m) != nil || !slices.Equal(t.Columns, m.Columns) || t.Rows != len(m.Rows) {
		return matrix{}, invalid("表 %s 的快照缺失或摘要不匹配，请恢复原文件", t.Name)
	}
	if t.Hive != nil {
		sum, err := hiveDigest(ctx, len(t.Columns), m.Rows)
		if err != nil {
			return matrix{}, err
		}
		if sum != t.Hive.Digest || !slices.Equal(m.kinds(), t.Kinds) {
			return matrix{}, invalid("Hive 本机快照与授权的冻结投影不一致")
		}
	}
	return m, nil
}

// Project IDs match the public Spark projection. The users table contains
// synthetic static interest labels; original user IDs and demographics never leave the archive.
func movieTables(ctx context.Context, path string) (map[string]matrix, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, invalid("本机尚未配置 MovieLens 100K 公开样例")
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 8<<20))
	if e != nil || digest(raw) != movieDigest {
		return nil, invalid("MovieLens 100K 归档摘要不匹配")
	}
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil {
		return nil, e
	}
	key, _ := hex.DecodeString(movieDigest)
	user := matrix{Columns: []string{"user_id", "interest_a", "interest_b"}}
	for n := 1; n <= 943; n++ {
		mac := hmac.New(sha256.New, key)
		fmt.Fprintf(mac, "readyrec/MovieLens-100K/user/%d", n)
		id := "U" + hex.EncodeToString(mac.Sum(nil))[:24]
		a, _ := strconv.ParseUint(id[1:9], 16, 32)
		b, _ := strconv.ParseUint(id[9:17], 16, 32)
		user.Rows = append(user.Rows, []string{id, fmt.Sprintf("G%02d", a%18+1), fmt.Sprintf("G%02d", (a%18+1+b%17)%18+1)})
	}
	items := matrix{Columns: []string{"movie_id", "title", "genre", "tags"}}
	ratings := matrix{Columns: []string{"user_id", "movie_id", "rating", "timestamp"}}
	for _, part := range []string{"ml-100k/u.item", "ml-100k/u.data"} {
		stream, e := z.Open(part)
		if e != nil {
			return nil, e
		}
		b, e := io.ReadAll(io.LimitReader(stream, 8<<20))
		stream.Close()
		if e != nil {
			return nil, e
		}
		for _, line := range bytes.Split(bytes.TrimSpace(b), []byte{'\n'}) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if strings.HasSuffix(part, "item") {
				vals := strings.Split(string(line), "|")
				id, _ := strconv.Atoi(vals[0])
				title, _ := charmap.ISO8859_1.NewDecoder().String(vals[1])
				tags := []string{}
				for i, v := range vals[5:] {
					if v == "1" {
						tags = append(tags, fmt.Sprintf("G%02d", i))
					}
				}
				items.Rows = append(items.Rows, []string{fmt.Sprintf("M%04d", id), title, tags[0], strings.Join(tags, ",")})
			} else {
				vals := strings.Fields(string(line))
				uid, _ := strconv.Atoi(vals[0])
				iid, _ := strconv.Atoi(vals[1])
				ratings.Rows = append(ratings.Rows, []string{user.Rows[uid-1][0], fmt.Sprintf("M%04d", iid), vals[2], vals[3]})
			}
		}
	}
	if len(ratings.Rows) != 100000 || len(items.Rows) != 1682 {
		return nil, invalid("MovieLens 行数与来源清单不一致")
	}
	slices.SortFunc(user.Rows, func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	slices.SortFunc(ratings.Rows, func(a, b []string) int {
		for _, i := range []int{0, 3, 1} {
			if c := strings.Compare(a[i], b[i]); c != 0 {
				return c
			}
		}
		return 0
	})
	return map[string]matrix{"ratings": ratings, "users": user, "movies": items}, nil
}
