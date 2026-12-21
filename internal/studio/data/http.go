package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"readyrec/internal/dataset"
	"readyrec/internal/studio/core"
	"slices"
	"strings"
	"sync"
	"time"
)

type service struct {
	store   *core.Store
	archive string
	commit  sync.Mutex
}

// Register exposes only project-scoped, pre-authorized routes. All file I/O
// remains under Store.Dir except for operator-registered inputs.
func Register(m *http.ServeMux, s *core.Store, movieZip string) {
	a := &service{store: s, archive: movieZip}
	const root = "/v3/projects/{project_id}/"
	m.HandleFunc("PATCH "+root+"flows/{flow_id}/draft", a.draft)
	m.HandleFunc("GET "+root+"flows/{flow_id}/draft", a.draft)
	m.HandleFunc("POST "+root+"connections", a.movies)
	m.HandleFunc("GET "+root+"connections", a.catalog)
	a.registerPersonalSQL(m, root)
	m.HandleFunc("POST "+root+"snapshots/plan", a.importRelation)
	m.HandleFunc("POST "+root+"snapshots/compose", a.compose)
	m.HandleFunc("POST "+root+"cloud/plan", a.cloudPlan)
	m.HandleFunc("POST "+root+"uploads", a.upload)
	m.HandleFunc("PUT "+root+"uploads/{upload_id}/parts/{part}", a.part)
	m.HandleFunc("POST "+root+"uploads/{upload_id}/complete", a.complete)
	m.HandleFunc("GET "+root+"snapshots", a.snapshots)
	m.HandleFunc("POST "+root+"snapshots", a.confirm)
	m.HandleFunc("POST "+root+"previews", a.flow(false))
	m.HandleFunc("POST "+root+"flows", a.flow(true))
	m.HandleFunc("POST "+root+"feature-previews", a.features(false))
	m.HandleFunc("POST "+root+"feature-versions", a.features(true))
	m.HandleFunc("GET "+root+"feature-versions", list[FeatureVersion](s, "feature_version"))
}
func list[T any](s *core.Store, kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var items []T
		if e := s.List(r.Context(), r.PathValue("project_id"), kind, &items); e != nil {
			fail(w, e)
			return
		}
		core.JSON(w, 200, map[string]any{"items": items})
	}
}

func fail(w http.ResponseWriter, err error) {
	var bad problem
	var d *dataset.Error
	switch {
	case errors.As(err, &bad):
		core.Error(w, 422, "INVALID_DATA", bad.Error())
	case errors.As(err, &d):
		core.Error(w, 422, d.Code, d.Message)
	case errors.Is(err, context.DeadlineExceeded):
		core.Error(w, 408, "BUDGET_EXCEEDED", "处理超时，请减少行数或简化计算")
	case errors.Is(err, sql.ErrNoRows):
		core.Error(w, 404, "MISSING_INPUT", "未找到当前项目的快照或更新计划")
	default:
		core.Error(w, 503, "DATA_UNAVAILABLE", "数据处理未完成，请检查文件和本机存储")
	}
}

func (a *service) movies(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Driver string `json:"driver"`
		Parent string `json:"parent_id"`
	}
	if !core.Read(w, r, &req) {
		return
	}
	if req.Driver != "movielens" {
		fail(w, invalid("请选择已经登记的公开样例"))
		return
	}
	ctx, p := r.Context(), r.PathValue("project_id")
	tables, e := movieTables(ctx, a.archive)
	if e != nil {
		fail(w, e)
		return
	}
	snap := Snapshot{ID: core.ID("snap"), ParentID: req.Parent, Name: "MovieLens 100K", Base: "ratings", Joins: []Join{
		{"ratings", "users", "user_id", "user_id", "left"}, {"ratings", "movies", "movie_id", "movie_id", "left"},
	}}
	for _, name := range []string{"users", "ratings", "movies"} {
		t, e := seal(ctx, a.store, p, name, "movielens", tables[name])
		if e != nil {
			fail(w, e)
			return
		}
		snap.Tables = append(snap.Tables, t)
	}
	a.publish(ctx, w, p, snap)
}

func (a *service) confirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     string `json:"plan_id"`
		Digest string `json:"digest"`
	}
	if !core.Read(w, r, &req) {
		return
	}
	ctx, p := r.Context(), r.PathValue("project_id")
	var plan plan
	if e := a.store.Get(ctx, p, "update_plan", req.ID, &plan); e != nil {
		fail(w, e)
		return
	}
	if req.Digest != plan.Digest || req.Digest == "" {
		fail(w, invalid("更新计划已变化，请重新核对"))
		return
	}
	a.publish(ctx, w, p, plan.Snapshot)
}

// ErrStaleSnapshot means the project head changed after the user reviewed it.
var ErrStaleSnapshot = errors.New("快照已经更新，请刷新后重新核对差异")

// The Hive importer and ordinary flow editor have separate lifetimes, so
// compare the parent and append in one store transaction.
func commitSnapshot(ctx context.Context, st *core.Store, p string, snap Snapshot) (Snapshot, bool, error) {
	if hasHive(snap) {
		if err := validateHiveSet(snap); err != nil {
			return Snapshot{}, false, err
		}
	}
	for _, t := range snap.Tables {
		if _, err := readTable(ctx, st, p, t); err != nil {
			return Snapshot{}, false, err
		}
	}
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		return Snapshot{}, false, err
	}
	defer tx.Rollback()
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT body FROM resources WHERE project=? AND kind='snapshot' AND id=?", p, snap.ID).Scan(&raw)
	if err == nil {
		if digest(raw) != dataset.Digest(snap) {
			return Snapshot{}, false, ErrStaleSnapshot
		}
		return snap, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, false, err
	}
	var current Snapshot
	var created int64
	err = tx.QueryRowContext(ctx, "SELECT body,created_us FROM resources WHERE project=? AND kind='snapshot' ORDER BY created_us DESC,id DESC LIMIT 1", p).Scan(&raw, &created)
	if err == nil {
		err = json.Unmarshal(raw, &current)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, false, err
	}
	if current.ID != snap.ParentID {
		return Snapshot{}, false, ErrStaleSnapshot
	}
	if current.ID != "" && current.Base == snap.Base && slices.Equal(current.Joins, snap.Joins) && dataset.Digest(current.Tables) == dataset.Digest(snap.Tables) {
		return current, false, nil
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return Snapshot{}, false, err
	}
	now := max(time.Now().UTC().UnixMicro(), created+1)
	_, err = tx.ExecContext(ctx, "INSERT INTO resources(project,kind,id,body,created_us,updated_us) VALUES(?,'snapshot',?,?,?,?)", p, snap.ID, b, now, now)
	if err != nil {
		return Snapshot{}, false, err
	}
	if err := core.Commit(ctx, tx, 201, publicSnapshot(snap)); err != nil {
		return Snapshot{}, false, err
	}
	return snap, true, nil
}

func (a *service) publish(ctx context.Context, w http.ResponseWriter, p string, snap Snapshot) {
	out, created, err := commitSnapshot(ctx, a.store, p, snap)
	if errors.Is(err, ErrStaleSnapshot) {
		core.Error(w, 409, "STALE_SNAPSHOT", err.Error())
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	core.JSON(w, status, publicSnapshot(out))
}

func (a *service) flow(save bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req Flow
		if !core.Read(w, r, &req) {
			return
		}
		ctx, p := r.Context(), r.PathValue("project_id")
		var snap Snapshot
		if e := a.store.Get(ctx, p, "snapshot", req.SnapshotID, &snap); e != nil {
			fail(w, e)
			return
		}
		m, checks, e := assemble(ctx, a.store, p, snap, req)
		if e != nil {
			fail(w, e)
			return
		}
		if !save {
			out, e := sample(ctx, m, checks)
			if e != nil {
				fail(w, e)
				return
			}
			core.JSON(w, 200, out)
			return
		}
		snap.Base = req.Base
		snap.Joins = req.Joins
		snap.ParentID = snap.ID
		snap.ID = core.ID("snap")
		if snap.Joins == nil {
			snap.Joins = []Join{}
		}
		a.publish(ctx, w, p, snap)
	}
}

func (a *service) features(save bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req Recipe
		if !core.Read(w, r, &req) {
			return
		}
		ctx, p := r.Context(), r.PathValue("project_id")
		req.Name = strings.TrimSpace(req.Name)
		if save && !dataset.ValidID(req.Name) {
			fail(w, invalid("请输入 1–128 个字符的版本名称"))
			return
		}
		d, e := evaluateWithBudget(ctx, a.store, p, req, !save)
		if e != nil {
			fail(w, e)
			return
		}
		if !save {
			core.JSON(w, 200, summarize(d))
			return
		}
		a.commit.Lock()
		defer a.commit.Unlock()
		var history []FeatureVersion
		if e := a.store.List(ctx, p, "feature_version", &history); e != nil {
			fail(w, e)
			return
		}
		for _, v := range history {
			if v.Name != req.Name {
				continue
			}
			if v.SnapshotID == req.SnapshotID && v.Signature == d.Signature {
				core.JSON(w, 200, v)
				return
			}
			core.Error(w, 409, "FEATURE_NAME_TAKEN", "版本名已存在，请使用新名称保存分支")
			return
		}
		v := FeatureVersion{Hive: d.Hive, ID: core.ID("feature"), Name: req.Name, Signature: d.Signature, SnapshotID: req.SnapshotID, LabelKind: req.LabelKind, Columns: d.Columns, Recommendation: d.Recommendation, Rows: len(d.Rows), Recipe: req}
		if e := a.store.SaveResult(ctx, p, "feature_version", v.ID, v, 201); e != nil {
			fail(w, e)
			return
		}
		core.JSON(w, 201, v)
	}
}
