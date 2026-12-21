package delivery

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/xuri/excelize/v2"
	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

type receipt struct {
	ID         string    `json:"id"`
	Release    string    `json:"release_id"`
	Generation int       `json:"generation"`
	Filename   string    `json:"filename"`
	Digest     string    `json:"digest"`
	State      string    `json:"state"`
	Rows       int       `json:"rows"`
	Subjects   int       `json:"subjects"`
	Bytes      int       `json:"bytes"`
	Created    time.Time `json:"created_at"`
	Void       *ticket   `json:"void,omitempty"`
}

type ticket struct {
	Recipient string     `json:"recipient"`
	Deadline  string     `json:"deadline"`
	Reference string     `json:"reference"`
	Evidence  string     `json:"evidence"`
	Created   time.Time  `json:"created_at"`
	Confirmed *time.Time `json:"confirmed_at,omitempty"`
}

// A void ticket records out-of-band evidence and never authorizes a download.
func acknowledge(s *state, w http.ResponseWriter, r *http.Request) error {
	var request struct {
		Digest    string `json:"digest"`
		Recipient string `json:"recipient"`
		Deadline  string `json:"deadline"`
		Reference string `json:"reference"`
		Evidence  string `json:"evidence"`
	}
	if !core.Read(w, r, &request) {
		return nil
	}
	var d receipt
	if err := s.store.Get(s.ctx, s.project, "delivery", r.PathValue("id"), &d); err != nil {
		return err
	}
	x, err := s.find(d.Release)
	if err != nil {
		return err
	}
	if request.Digest != d.Digest || (x.BlockDigest == s.revision && x.Generation == d.Generation && x.State == "active" && x.Until.After(time.Now())) {
		return conflict("仅可处理摘要一致且已失效的交付")
	}
	now := time.Now().UTC()
	if d.Void == nil {
		if _, err := time.Parse(time.DateOnly, request.Deadline); err != nil || strings.TrimSpace(request.Recipient) == "" || len(request.Recipient) > 240 || request.Reference != "" || request.Evidence != "" {
			return bad("请先登记接收方与作废期限")
		}
		d.Void = &ticket{Recipient: request.Recipient, Deadline: request.Deadline, Created: now}
	} else {
		if d.Void.Confirmed != nil || d.Void.Recipient != request.Recipient || d.Void.Deadline != request.Deadline {
			return conflict("接收方、期限或确认状态有变，请刷新后重试")
		}
		if strings.TrimSpace(request.Reference) == "" || len(request.Reference) > 240 || strings.TrimSpace(request.Evidence) == "" || len(request.Evidence) > 1200 {
			return bad("请填写有效回执号及处置证据")
		}
		d.Void.Confirmed = &now
		d.Void.Reference = request.Reference
		d.Void.Evidence = request.Evidence
	}
	d.State = "invalidated"
	if err = s.store.SaveResult(s.ctx, s.project, "delivery", d.ID, d, 200); err != nil {
		return err
	}
	core.JSON(w, 200, d)
	return nil
}

func receipts(s *state, w http.ResponseWriter, r *http.Request) error {
	var list []receipt
	if err := s.store.List(s.ctx, s.project, "delivery", &list); err != nil {
		return err
	}
	for i := range list {
		list[i] = s.receiptState(list[i])
	}
	core.JSON(w, 200, map[string]any{"items": list})
	return nil
}
func (s *state) receiptState(d receipt) receipt {
	x, err := s.find(d.Release)
	if err != nil || x.State != "active" || x.Generation != d.Generation || s.check(x) != nil {
		d.State = "invalidated"
	}
	return d
}
func receiptByID(s *state, w http.ResponseWriter, r *http.Request) error {
	var d receipt
	if err := s.store.Get(s.ctx, s.project, "delivery", r.PathValue("id"), &d); err != nil {
		return err
	}
	core.JSON(w, 200, s.receiptState(d))
	return nil
}

func columns(v row) []string {
	return []string{v.Subject, v.Item, strconv.FormatInt(v.Rank, 10), strconv.FormatFloat(v.Score, 'g', -1, 64), v.Reason, v.BuildID, strconv.FormatInt(v.Generation, 10), v.Until}
}
func serialize(format string, rs []row) ([]byte, error) {
	header := []string{"query_key", "item_id", "rank", "score", "reason", "build_id", "generation", "valid_until"}
	return encode(format, rs, header, columns, func(v row, cells []any) {
		cells[2], cells[3], cells[6] = v.Rank, v.Score, v.Generation
	})
}

type scalar struct {
	Subject string  `json:"query_key" parquet:"query_key"`
	AsOf    string  `json:"as_of" parquet:"as_of"`
	Target  string  `json:"target" parquet:"target"`
	Value   float64 `json:"value" parquet:"value"`
	Kind    string  `json:"score_kind" parquet:"score_kind"`
	Model   string  `json:"model_version" parquet:"model_version"`
}

// For an unordered snapshot use its immutable revision, never fabricate business time.
func (s *state) scalars(x release, rs []row) ([]scalar, error) {
	src := x.Sources[0]
	var version data.FeatureVersion
	if err := s.store.Get(s.ctx, s.project, "feature_version", src.FeatureVersion, &version); err != nil {
		return nil, err
	}
	d, err := data.Load(s.ctx, s.store, s.project, src.FeatureVersion)
	if err != nil {
		return nil, conflict("特征快照不可用，无法核实样本时点")
	}
	asOf := map[string]string{}
	for _, sample := range d.Rows {
		if version.Recipe.Time == "" {
			asOf[sample.ID] = "snapshot:" + d.SnapshotID
		} else {
			asOf[sample.ID] = time.UnixMicro(sample.Time).UTC().Format(time.RFC3339Nano)
		}
	}
	kind := map[string]string{"classification": "probability", "regression": "scalar", "clustering": "cluster_id", "anomaly": "anomaly_score"}[src.Task]
	target := version.Recipe.Label
	if src.Task == "clustering" {
		target = "cluster"
	} else if src.Task == "anomaly" {
		target = "anomaly"
	}
	out := make([]scalar, len(rs))
	for i, v := range rs {
		stamp, ok := asOf[v.Subject]
		if !ok || kind == "" || target == "" {
			return nil, conflict("模型输出与样本时点或目标不匹配")
		}
		out[i] = scalar{v.Subject, stamp, target, v.Score, kind, src.ID}
	}
	return out, nil
}

func serializeScalars(format string, rs []scalar) ([]byte, error) {
	return encode(format, rs, []string{"query_key", "as_of", "target", "value", "score_kind", "model_version"},
		func(v scalar) []string {
			return []string{v.Subject, v.AsOf, v.Target, strconv.FormatFloat(v.Value, 'g', -1, 64), v.Kind, v.Model}
		},
		func(v scalar, cells []any) { cells[3] = v.Value })
}

func encode[T any](format string, rs []T, header []string, fields func(T) []string, numbers func(T, []any)) ([]byte, error) {
	var buf bytes.Buffer
	switch format {
	case "csv", "txt":
		c := csv.NewWriter(&buf)
		if format == "txt" {
			c.Comma = '\t'
		}
		if err := c.Write(header); err != nil {
			return nil, err
		}
		for _, v := range rs {
			record := fields(v)
			// Do not silently rewrite IDs that a spreadsheet may treat as active content.
			for _, item := range record[:3] {
				key := strings.TrimSpace(item)
				if len(key) > 0 && strings.ContainsAny(key[:1], "=+-@") {
					return nil, bad("编号可能被电子表格解释为公式，请使用 XLSX 文本单元格或 Parquet")
				}
			}
			if err := c.Write(record); err != nil {
				return nil, err
			}
		}
		c.Flush()
		if c.Error() != nil {
			return nil, c.Error()
		}
	case "parquet":
		if err := parquet.Write(&buf, rs); err != nil {
			return nil, err
		}
	case "xlsx":
		if len(rs) > 250000 {
			return nil, bad("本机 XLSX 最大 25 万行，请缩小批次或使用 Parquet")
		}
		book := excelize.NewFile()
		defer book.Close()
		sheet := book.GetSheetName(0)
		sw, err := book.NewStreamWriter(sheet)
		if err != nil {
			return nil, err
		}
		texts := func(cols []string) []any {
			values := make([]any, len(cols))
			for i, v := range cols {
				values[i] = v
			}
			return values
		}
		if err = sw.SetRow("A1", texts(header)); err != nil {
			return nil, err
		}
		for i, v := range rs {
			cells := texts(fields(v))
			numbers(v, cells)
			if err = sw.SetRow(fmt.Sprintf("A%d", i+2), cells); err != nil {
				return nil, err
			}
		}
		if err = sw.Flush(); err != nil {
			return nil, err
		}
		if err = book.Write(&buf); err != nil {
			return nil, err
		}
	default:
		return nil, bad("未知文件格式")
	}
	return buf.Bytes(), nil
}

// Keeping the delivery key deterministic makes a restart between the private
// file write and the ledger write safely recoverable without a duplicate.
func deliver(s *state, w http.ResponseWriter, r *http.Request) error {
	var request struct {
		Release  string `json:"release_id"`
		Expected int    `json:"expected_generation"`
		Digest   string `json:"output_digest"`
	}
	if !core.Read(w, r, &request) {
		return nil
	}
	x, err := s.find(request.Release)
	if err != nil {
		return err
	}
	if x.State != "active" || x.Generation != request.Expected || x.Digest != request.Digest {
		return conflict("交付内容或代次已更新，请重新确认")
	}
	data, err := s.loadData(x, true)
	if err != nil {
		return err
	}
	id := "delivery_" + digest([]any{x.ID, x.Generation, x.Digest})
	var prior receipt
	err = s.store.Get(s.ctx, s.project, "delivery", id, &prior)
	if err == nil {
		if _, err = s.readFile(prior); err != nil {
			return err
		}
		core.JSON(w, 200, prior)
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rs := rows(x, data, x.Rows)
	var b []byte
	if x.Sources[0].Task == "recommendation" {
		b, err = serialize(x.Format, rs)
	} else {
		values, loadErr := s.scalars(x, rs)
		if loadErr != nil {
			return loadErr
		}
		b, err = serializeScalars(x.Format, values)
	}
	if err != nil {
		return err
	}
	d := receipt{ID: id, Release: x.ID, Generation: x.Generation, Filename: x.Filename + "." + x.Format, Digest: hash(b), State: "committed", Rows: len(rs), Subjects: x.Subjects, Bytes: len(b), Created: time.Now().UTC()}
	// XLSX metadata may differ on retry. The digest names a private object;
	// only the unique delivery record publishes a reference.
	if err = writeFile(s.store.Dir(s.project), id+"-"+d.Digest, b); err != nil {
		return err
	}
	if _, err = s.readFile(d); err != nil {
		return err
	}
	if err = s.store.SaveResult(s.ctx, s.project, "delivery", id, d, 201); err != nil {
		return err
	}
	core.JSON(w, 201, d)
	return nil
}
func (s *state) readFile(d receipt) ([]byte, error) {
	if s.receiptState(d).State != "committed" {
		return nil, conflict("交付已失效，禁止预览和下载")
	}
	b, err := os.ReadFile(filepath.Join(s.store.Dir(s.project), d.ID+"-"+d.Digest))
	if err != nil || len(b) != d.Bytes || hash(b) != d.Digest {
		return nil, conflict("交付文件摘要校验失败，禁止读取")
	}
	return b, nil
}
func download(s *state, w http.ResponseWriter, r *http.Request) error {
	var d receipt
	if err := s.store.Get(s.ctx, s.project, "delivery", r.PathValue("id"), &d); err != nil {
		return err
	}
	b, err := s.readFile(d)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": d.Filename}))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("X-Content-SHA256", d.Digest)
	s.after = func() { _, _ = w.Write(b) }
	return nil
}
func previewFile(s *state, w http.ResponseWriter, r *http.Request) error {
	var d receipt
	if err := s.store.Get(s.ctx, s.project, "delivery", r.PathValue("id"), &d); err != nil {
		return err
	}
	if _, err := s.readFile(d); err != nil {
		return err
	}
	x, err := s.find(d.Release)
	if err != nil {
		return err
	}
	data, err := s.loadData(x, true)
	if err != nil {
		return err
	}
	rs := slices.Clip(rows(x, data, 10))
	if x.Sources[0].Task != "recommendation" {
		out, err := s.scalars(x, rs)
		if err != nil {
			return err
		}
		core.JSON(w, 200, map[string]any{"items": out, "receipt": d})
		return nil
	}
	core.JSON(w, 200, map[string]any{"items": rs, "receipt": d})
	return nil
}
