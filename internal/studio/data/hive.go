package data

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"maps"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"readyrec/internal/studio/core"
)

// HiveTable identifies a frozen projection. The path and grant belong to
// private metadata, never a browser-submitted request or a preview response.
type HiveTable struct {
	Database  string            `json:"database"`
	Table     string            `json:"table"`
	Partition map[string]string `json:"partition"`
	Path      string            `json:"path,omitempty"`
	Digest    string            `json:"digest"`
	Grant     string            `json:"grant,omitempty"`
}

// HiveProjection is supplied by the trusted materializer in __rr_id order.
type HiveProjection struct {
	Name    string     `json:"name"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
	Hive    HiveTable  `json:"hive"`
}

type hiveAuthorizer struct {
	validate func(context.Context, string, HiveTable, []string) error
}

var (
	hiveReaders sync.Map // *core.Store → *hiveAuthorizer
	hiveName    = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,63}$")
	hiveSHA     = regexp.MustCompile("^[a-f0-9]{64}$")
	hivePath    = regexp.MustCompile("^readyrec-hive/s_[a-f0-9]{32}/[0-7]$")
)

// RegisterHiveAuthorizer binds the current authorization policy to one store.
// A stale cleanup must not unregister the next controller's policy.
func RegisterHiveAuthorizer(st *core.Store, validate func(context.Context, string, HiveTable, []string) error) func() {
	a := &hiveAuthorizer{validate}
	hiveReaders.Store(st, a)
	return func() { hiveReaders.CompareAndDelete(st, a) }
}

func hasHive(s Snapshot) bool {
	return slices.ContainsFunc(s.Tables, func(t Table) bool { return t.Hive != nil || t.Source == "hive" })
}

func hiveShape(t Table) error {
	h := t.Hive
	if t.Source != "hive" || h == nil || t.Grant != nil || t.Sheet != "" ||
		!hiveName.MatchString(t.Name) || !hiveName.MatchString(h.Database) || !hiveName.MatchString(h.Table) ||
		!hiveSHA.MatchString(h.Digest) || !hiveSHA.MatchString(h.Grant) || !hivePath.MatchString(h.Path) {
		return invalid("Hive 表身份或封存授权无效，请重新选择来源")
	}
	if t.Rows < 1 || t.Rows > rowLimit || len(t.Columns) < 1 || len(t.Columns) > 64 || len(h.Partition) > 64 {
		return invalid("Hive 每表需要 1–100000 行、1–64 列")
	}
	names := map[string]bool{"__rr_id": true}
	for _, name := range t.Columns {
		key := strings.ToLower(name)
		if !hiveName.MatchString(name) || names[key] {
			return invalid("Hive 投影包含非法、重复或保留列名")
		}
		names[key] = true
	}
	for k, v := range h.Partition {
		if !hiveName.MatchString(k) || !utf8.ValidString(v) || len(v) > 4096 {
			return invalid("Hive 分区元数据无效")
		}
	}
	return nil
}

func validateHiveSet(s Snapshot) error {
	if len(s.Tables) < 1 || len(s.Tables) > 8 {
		return invalid("Hive 快照需要 1–8 张表")
	}
	names := map[string]bool{}
	cells := 0
	var prefix string
	for i, t := range s.Tables {
		if err := hiveShape(t); err != nil {
			return err
		}
		if i == 0 {
			prefix = t.Hive.Path[:len(t.Hive.Path)-1]
		}
		key := strings.ToLower(t.Name)
		if names[key] || t.Hive.Path != prefix+strconv.Itoa(i) {
			return invalid("Hive 表名、封存批次或表序号不一致")
		}
		names[key] = true
		cells += t.Rows * len(t.Columns)
		if cells > cellLimit {
			return invalid("Hive 快照超过 180 万个单元格，请减少列或行数")
		}
	}
	return nil
}

func authorizeHive(ctx context.Context, s *core.Store, p string, t Table) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := hiveShape(t); err != nil {
		return err
	}
	auth, _ := hiveReaders.Load(s)
	a, _ := auth.(*hiveAuthorizer)
	h := *t.Hive
	h.Partition = maps.Clone(h.Partition)
	if s.HistoryOnly || a == nil || a.validate == nil || a.validate(ctx, p, h, slices.Clone(t.Columns)) != nil {
		return invalid("当前项目的 Hive 表、字段或分区授权已变化，请重新选择来源")
	}
	return ctx.Err()
}

// The same framing is used by the Spark freezer and the feature worker.
// Lengths count UTF-8 bytes. Headers are bound separately by the grant.
func hashField(h hash.Hash, s string) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(s)))
	h.Write(n[:])
	h.Write([]byte(s))
}

func hiveDigest(ctx context.Context, cols int, rows [][]string) (string, error) {
	h := sha256.New()
	bytes := 0
	for i, row := range rows {
		if i%256 == 0 && ctx.Err() != nil {
			return "", ctx.Err()
		}
		if len(row) != cols {
			return "", invalid("Hive 第 %d 行列数不一致", i+1)
		}
		for _, val := range row {
			if len(val) > 4096 || !utf8.ValidString(val) {
				return "", invalid("Hive 字段应为至多 4096 字节的 UTF-8 文本")
			}
			// A larger raw payload already exceeds seal's encoded limit.
			bytes += len(val)
			if bytes > 40<<20 {
				return "", invalid("表超过本机快照预算，请减少投影")
			}
			hashField(h, val)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// PublishHive creates one snapshot for a complete batch. No local or previous
// tables are implicitly appended. The caller receives a browser-safe copy.
func PublishHive(ctx context.Context, st *core.Store, project, parent string, tables []HiveProjection) (Snapshot, error) {
	if !filepath.IsLocal(project) || project == "." || strings.ContainsAny(project, "/\\\x00") {
		return Snapshot{}, invalid("Hive 投影的项目无效")
	}
	snap := Snapshot{ID: core.ID("snap"), ParentID: parent, Name: "Hive", Joins: []Join{}}
	if len(tables) < 1 || len(tables) > 8 {
		return Snapshot{}, invalid("Hive 快照需要 1–8 张表")
	}
	snap.Base = tables[0].Name
	for _, src := range tables {
		h := src.Hive
		h.Partition = maps.Clone(h.Partition)
		snap.Tables = append(snap.Tables, Table{Name: src.Name, Columns: slices.Clone(src.Columns), Rows: len(src.Rows), Source: "hive", Hive: &h})
	}
	if err := validateHiveSet(snap); err != nil {
		return Snapshot{}, err
	}
	// Reject the entire request before writing even a private copy of any
	// row if another table in this batch fails its grant or content check.
	for i, t := range snap.Tables {
		if err := authorizeHive(ctx, st, project, t); err != nil {
			return Snapshot{}, err
		}
		sum, err := hiveDigest(ctx, len(t.Columns), tables[i].Rows)
		if err != nil {
			return Snapshot{}, err
		}
		if sum != t.Hive.Digest {
			return Snapshot{}, invalid("Hive 投影的行序或内容与冻结文件不一致")
		}
	}
	for i, t := range snap.Tables {
		v, err := seal(ctx, st, project, t.Name, "hive", matrix{t.Columns, tables[i].Rows})
		if err != nil {
			return Snapshot{}, err
		}
		v.Hive = t.Hive
		snap.Tables[i] = v
	}
	out, _, err := commitSnapshot(ctx, st, project, snap)
	return publicSnapshot(out), err
}

func publicSnapshot(s Snapshot) Snapshot {
	if !hasHive(s) {
		return s
	}
	s.Tables = slices.Clone(s.Tables)
	for i, t := range s.Tables {
		if t.Hive == nil {
			continue
		}
		h := *t.Hive
		h.Path, h.Grant = "", ""
		s.Tables[i].Hive = &h
	}
	return s
}

func (a *service) snapshots(w http.ResponseWriter, r *http.Request) {
	var items []Snapshot
	if err := a.store.List(r.Context(), r.PathValue("project_id"), "snapshot", &items); err != nil {
		fail(w, err)
		return
	}
	for i, s := range items {
		items[i] = publicSnapshot(s)
	}
	core.JSON(w, 200, map[string]any{"items": items})
}
