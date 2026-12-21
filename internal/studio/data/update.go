package data

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"readyrec/internal/dataset"
	"readyrec/internal/studio/core"
	"slices"
	"strings"
)

type diff struct {
	Inserted   int      `json:"inserted"`
	Changed    int      `json:"changed"`
	Removed    int      `json:"removed"`
	Kept       int      `json:"kept"`
	NewColumns []string `json:"new_columns"`
	Dropped    []string `json:"dropped"`
	Omitted    []string `json:"omitted,omitempty"`
}
type plan struct {
	independent bool     // Staging option only. The sealed snapshot binds the resulting table set.
	Origin      string   `json:"origin,omitempty"`
	Sheet       string   `json:"sheet,omitempty"`
	ID          string   `json:"plan_id"`
	Digest      string   `json:"digest"`
	Mode        string   `json:"mode"`
	Key         string   `json:"key"`
	SecondKey   string   `json:"second_key,omitempty"`
	Table       string   `json:"table"`
	Original    string   `json:"original"`
	Delta       diff     `json:"delta"`
	Snapshot    Snapshot `json:"snapshot"`
	Affected    []string `json:"affected"`
}

// mergeRows never guesses an event identity. Without a key the replace diff
// describes physical removals and insertions rather than inferred updates.
func mergeRows(old, in matrix, mode, key, second string) (matrix, diff, error) {
	var d diff
	for _, c := range in.Columns {
		if !slices.Contains(old.Columns, c) {
			d.NewColumns = append(d.NewColumns, c)
		}
	}
	for _, c := range old.Columns {
		if !slices.Contains(in.Columns, c) {
			d.Dropped = append(d.Dropped, c)
		}
	}
	if !slices.Contains([]string{"replace", "append", "merge", "patch"}, mode) {
		return matrix{}, d, invalid("请选择替换、追加或主键合并")
	}
	if second != "" && (key == "" || second == key) {
		return matrix{}, d, invalid("联合键需要两个不同的字段")
	}
	if mode == "replace" && key == "" {
		d.Inserted = len(in.Rows)
		d.Removed = len(old.Rows)
		return in, d, nil
	}
	// 只在显式「按列补录」时允许今天不带标签、明天只回传标签。
	// 缺列与显式空值含义不同，补录不会更改已有的列或解除表关联。
	var projection []int
	if mode == "patch" {
		if len(old.Columns) == 0 || len(d.NewColumns) > 0 || len(in.Rows)*len(old.Columns) > cellLimit {
			return matrix{}, d, invalid("按列补录仅支持已有表的列，且不能超过单元格预算")
		}
		if !slices.Contains(in.Columns, key) || second != "" && !slices.Contains(in.Columns, second) {
			return matrix{}, d, invalid("补录文件缺少唯一键列")
		}
		for _, name := range in.Columns {
			projection = append(projection, slices.Index(old.Columns, name))
		}
		in.Columns = old.Columns
		d.Omitted, d.Dropped = d.Dropped, nil
	}
	if len(old.Rows) > 0 && !slices.Equal(old.Columns, in.Columns) {
		return matrix{}, d, invalid("按键更新要求列名和顺序完全一致")
	}
	col := slices.Index(in.Columns, key)
	if col < 0 {
		return matrix{}, d, invalid("追加或合并需要指定唯一键")
	}
	// 使用两列原值作键，避免连接符冲突，也不转换带前导零的编号。
	other := slices.Index(in.Columns, second)
	if second != "" && other < 0 {
		return matrix{}, d, invalid("未找到联合键的第二列")
	}
	keyOf := func(row []string) ([2]string, bool) {
		k := [2]string{row[col], ""}
		if second != "" {
			k[1] = row[other]
		}
		return k, k[0] != "" && (second == "" || k[1] != "")
	}
	prior := make(map[[2]string]int, len(old.Rows))
	for i, row := range old.Rows {
		k, valid := keyOf(row)
		if _, dup := prior[k]; dup || !valid {
			return matrix{}, d, invalid("旧表的唯一键存在重复或空值")
		}
		prior[k] = i
	}
	result := matrix{Columns: in.Columns, Rows: slices.Clone(old.Rows)}
	seen := map[[2]string][]string{}
	for i, row := range in.Rows {
		if mode == "patch" {
			supplied := row
			row = make([]string, len(old.Columns))
			for j, to := range projection {
				row[to] = supplied[j]
			}
			k, _ := keyOf(row)
			if pos, exists := prior[k]; exists {
				copy(row, old.Rows[pos])
				for j, to := range projection {
					row[to] = supplied[j]
				}
			}
		}
		k, valid := keyOf(row)
		if !valid {
			return matrix{}, d, invalid("第 %d 行的唯一键为空", i+2)
		}
		if previous, dup := seen[k]; dup {
			if mode == "append" && slices.Equal(previous, row) {
				continue
			}
			return matrix{}, d, invalid("第 %d 行出现重复键，请先去重", i+2)
		}
		seen[k] = row
		if pos, exists := prior[k]; exists {
			if !slices.Equal(old.Rows[pos], row) {
				if mode == "append" {
					return matrix{}, d, invalid("第 %d 行与旧表的同号记录内容冲突", i+2)
				}
				d.Changed++
				result.Rows[pos] = row
			}
		} else {
			result.Rows = append(result.Rows, row)
			d.Inserted++
		}
	}
	if mode == "replace" {
		result = in
		d.Removed = len(old.Rows) + d.Inserted - len(in.Rows)
	}
	d.Kept = len(old.Rows) - d.Removed - d.Changed
	if len(result.Rows) > rowLimit || len(result.Rows)*len(result.Columns) > cellLimit {
		return matrix{}, d, invalid("更新后超过本机行数或单元格预算")
	}
	return result, d, nil
}

// Fail closed on ambiguous multipart values instead of silently issuing a
// replacement plan for an existing table.
func independentForm(r *http.Request) (bool, error) {
	values := r.PostForm["independent"]
	if len(values) == 0 {
		return false, nil
	}
	if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
		return false, invalid("请指定是否独立导入（true 或 false）")
	}
	return values[0] == "true", nil
}

func (a *service) upload(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		a.declare(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 11<<20)
	if err := r.ParseMultipartForm(11 << 20); err != nil {
		fail(w, invalid("请上传 10 MiB 以内的文件"))
		return
	}
	defer r.MultipartForm.RemoveAll()
	independent, e := independentForm(r)
	if e != nil {
		fail(w, e)
		return
	}
	f, h, e := r.FormFile("file")
	if e != nil {
		fail(w, invalid("请选择文件"))
		return
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, dataset.MaxBytes+1))
	if e != nil || len(b) > dataset.MaxBytes {
		fail(w, invalid("文件不可读取或超过 10 MiB"))
		return
	}
	if provided := r.FormValue("sha256"); provided != "" && provided != digest(b) {
		fail(w, invalid("上传摘要不一致，请重试"))
		return
	}
	req := plan{independent: independent, Table: r.FormValue("table"), Key: r.FormValue("key"), SecondKey: r.FormValue("second_key"), Mode: r.FormValue("mode"), Original: digest(b), Sheet: r.FormValue("sheet")}
	if req.Mode == "" {
		req.Mode = "replace"
	}
	a.ingest(w, r, b, strings.ToLower(filepath.Ext(h.Filename)), r.FormValue("delimiter"), r.FormValue("parent_id"), req)
}

// Both transports follow the same authorization boundary. A workbook with
// several tabs only describes visible names until one is explicitly selected.
// Return true only while the upload must be retained for that choice.
func (a *service) ingest(w http.ResponseWriter, r *http.Request, b []byte, ext, delimiter, parent string, req plan) bool {
	ctx, p := r.Context(), r.PathValue("project_id")
	if ext == ".xlsx" {
		book, err := inspectWorkbook(ctx, b)
		if err != nil {
			fail(w, err)
			return false
		}
		if req.Sheet == "" {
			if !book.single {
				core.JSON(w, 200, workbookChoice{SHA: req.Original, Sheets: book.visible})
				return true
			}
			req.Sheet = book.visible[0]
		}
		if book.byName[req.Sheet] == "" {
			fail(w, invalid("请从当前工作簿选择可见工作表"))
			return false
		}
		if !book.single {
			b, err = book.project(req.Sheet)
			if err != nil {
				fail(w, err)
				return false
			}
		}
	} else if req.Sheet != "" {
		fail(w, invalid("仅 XLSX 文件可以选择工作表"))
		return false
	}
	m, e := decodeFile(ctx, b, ext, delimiter)
	if e != nil {
		fail(w, e)
		return false
	}
	a.stage(ctx, w, p, parent, req, m, "file", nil)
	return false
}

func checkLocalTable(name string) error {
	if !dataset.ValidID(name) || strings.ContainsAny(name, ".\\/") {
		return invalid("请使用非空表名，不能含点号和斜线")
	}
	return nil
}

func (a *service) stage(ctx context.Context, w http.ResponseWriter, p, parent string, req plan, m matrix, src string, grant *projection) {
	if err := checkLocalTable(req.Table); err != nil {
		fail(w, err)
		return
	}
	if parent != "" && !dataset.ValidID(parent) {
		fail(w, invalid("父快照标识无效，请重新选择"))
		return
	}
	var old matrix
	snap := Snapshot{Name: "本机数据", Joins: []Join{}, Base: req.Table}
	// Independent imports use the parent only as a compare-and-swap token
	// at confirmation. Even a revoked previous source must not block them.
	if !req.independent && parent != "" {
		if e := a.store.Get(ctx, p, "snapshot", parent, &snap); e != nil {
			fail(w, e)
			return
		}
		if hasHive(snap) {
			// A local update starts its own domain; never append local values
			// to a frozen Hive relation or inherit it through an update plan.
			snap = Snapshot{Name: "本机数据", Joins: []Join{}, Base: req.Table}
		} else if snap.Name == "MovieLens 100K" {
			snap.Name = "项目数据"
		}
	}
	idx := snap.find(req.Table)
	if idx >= 0 {
		if req.Mode != "replace" && snap.Tables[idx].Grant != nil {
			fail(w, invalid("已授权的数据库投影只能整表替换"))
			return
		}
		var e error
		old, e = readTable(ctx, a.store, p, snap.Tables[idx])
		if e != nil {
			fail(w, e)
			return
		}
	} else if len(snap.Tables) >= snapshotTableLimit {
		fail(w, invalid("每个快照最多 %d 张表", snapshotTableLimit))
		return
	}
	next, d, e := mergeRows(old, m, req.Mode, req.Key, req.SecondKey)
	if e != nil {
		fail(w, e)
		return
	}
	t, e := seal(ctx, a.store, p, req.Table, src, next)
	if e != nil {
		fail(w, e)
		return
	}
	t.Grant = grant
	t.Sheet = req.Sheet
	t.Origin = req.Origin
	if idx < 0 {
		snap.Tables = append(snap.Tables, t)
	} else {
		snap.Tables[idx] = t
		// A changed column may invalidate a join. The user must rebind it explicitly.
		if len(d.Dropped) > 0 {
			snap.Joins = []Join{}
		}
	}
	if !req.independent && parent != "" {
		var versions []FeatureVersion
		if e := a.store.List(ctx, p, "feature_version", &versions); e != nil {
			fail(w, e)
			return
		}
		for _, v := range versions {
			if v.SnapshotID == parent {
				req.Affected = append(req.Affected, v.Name)
			}
		}
	}
	snap.ParentID = parent
	snap.ID = core.ID("snap")
	req.ID = core.ID("plan")
	req.Snapshot = snap
	req.Delta = d
	req.Digest = dataset.Digest(req)
	if e := a.store.Create(ctx, p, "update_plan", req.ID, req); e != nil {
		fail(w, e)
		return
	}
	core.JSON(w, 201, req)
}
