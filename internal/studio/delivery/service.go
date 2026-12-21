package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/trainer"
)

type service struct {
	store        *core.Store
	mu           sync.Mutex
	input        func(context.Context, *core.Store, string, string) (input, error)
	verifySource func(context.Context, *core.Store, string, source) error
	memo         map[string]batch
	streams      chan struct{}
	wake         chan struct{}
	bg           context.Context
	working      map[string]bool
	workers      sync.WaitGroup
}
type state struct {
	*service
	ctx        context.Context
	project    string
	releases   []release
	generation map[string]int
	deny       blocked
	revision   string
	after      func()
}
type persistedBlock struct {
	Kind        string    `json:"kind"`
	Fingerprint string    `json:"fingerprint"`
	Reason      string    `json:"reason"`
	Release     string    `json:"release_id"`
	At          time.Time `json:"at"`
}
type failure struct {
	status        int
	code, message string
}

// Error returns a user-facing failure without underlying storage details.
func (e *failure) Error() string    { return e.message }
func conflict(message string) error { return &failure{409, "RELEASE_CONFLICT", message} }
func bad(message string) error      { return &failure{422, "RELEASE_INVALID", message} }
func unavailable() error {
	return &failure{503, "RELEASE_UNAVAILABLE", "当前版本不可用，请检查最新路由、有效期与撤回记录"}
}
func respond(w http.ResponseWriter, err error) {
	var e *failure
	switch {
	case errors.As(err, &e):
		core.Error(w, e.status, e.code, e.message)
	case errors.Is(err, sql.ErrNoRows):
		core.Error(w, 404, "NOT_FOUND", "没有找到对应版本或交付记录")
	default:
		core.Error(w, 503, "STORAGE_ERROR", "读取或保存失败，请检查工作区状态后重试")
	}
}
func readApproved(ctx context.Context, store *core.Store, p, id string) (input, error) {
	run, rows, err := trainer.Approved(ctx, store, p, id)
	if err != nil || !run.Approved || run.ID != id || run.Digest == "" {
		return input{}, bad("模型未获批或预测工件无法核实，请重新检查模型版本")
	}
	out := input{source: source{ID: id, Name: run.Name + " · " + run.VersionName, FeatureVersion: run.FeatureVersion, Task: run.Task, Algorithm: run.Algorithm, Digest: run.Digest}, values: make([]candidate, len(rows))}
	for i, x := range rows {
		out.values[i] = candidate{x.Subject, x.Item, x.Group, x.Score, x.Rank}
	}
	return out, nil
}

func verifyApproved(ctx context.Context, store *core.Store, p string, source source) error {
	var r trainer.Run
	if err := store.Get(ctx, p, "run", source.ID, &r); err != nil {
		return err
	}
	if !r.Approved || r.State != "succeeded" || r.Digest != source.Digest || r.FeatureVersion != source.FeatureVersion {
		return conflict("模型审批或依赖已发生变化，请重新预检")
	}
	return nil
}

// Register adds the private management API and independently authenticated endpoint routes.
func Register(m *http.ServeMux, s *core.Store) {
	app := &service{store: s, input: readApproved, verifySource: verifyApproved, memo: map[string]batch{}}
	app.register(m)
}

type operation func(*state, http.ResponseWriter, *http.Request) error

func (a *service) register(m *http.ServeMux) {
	registerReports(m, a.store)
	if a.bg == nil {
		a.bg = context.Background()
	}
	a.working = map[string]bool{}
	a.streams = make(chan struct{}, 100)
	a.wake = make(chan struct{})
	manage := func(method, path string, fn operation) {
		m.HandleFunc(method+" /v3/projects/{project_id}"+path, a.handle(false, fn))
	}
	manage("GET", "/releases", list)
	manage("POST", "/releases", create)
	manage("GET", "/releases/{id}", get)
	manage("POST", "/releases/{id}/validate", validate)
	manage("POST", "/releases/{id}/submit", transition)
	manage("PUT", "/releases/{id}/approval", transition)
	manage("PUT", "/releases/{id}/routing", transition)
	manage("GET", "/releases/{id}/preview", preview)
	manage("POST", "/releases/{id}/credential", credential)
	manage("POST", "/releases/{id}/predict", predict)
	manage("GET", "/releases/{id}/stream", stream)
	manage("GET", "/deliveries", receipts)
	manage("POST", "/deliveries", deliver)
	manage("GET", "/deliveries/{id}", receiptByID)
	manage("GET", "/deliveries/{id}/download", download)
	manage("GET", "/deliveries/{id}/preview", previewFile)
	manage("PUT", "/deliveries/{id}/void", acknowledge)
	manage("PUT", "/blocks", withdraw)
	manage("POST", "/feedback", feedback)
	manage("GET", "/reports", reports)
	manage("POST", "/reports", saveReport)
	manage("GET", "/alerts", alertList)
	manage("POST", "/alerts", addAlert)
	manage("POST", "/alerts/evaluate", alertList)
	manage("PUT", "/alerts/{id}/ack", updateAlert)
	manage("PUT", "/alerts/{id}/status", updateAlert)
	for _, route := range []struct {
		method, path string
		f            operation
	}{{"POST", "predict", predict}, {"POST", "feedback", feedback}, {"POST", "events", predict}, {"POST", "streams", subscribe}, {"DELETE", "streams/{stream_id}", unsubscribe}, {"GET", "requests/{request_id}", result}} {
		m.HandleFunc(route.method+" /v3/endpoints/{endpoint}/"+route.path, a.handle(true, route.f))
	}
	a.registerConsumer(m)
	m.HandleFunc("GET /v3/endpoints/{endpoint}/ws", a.streamHandler(true))
	m.HandleFunc("GET /v3/endpoints/{endpoint}/stream", a.streamHandler(false))
}

func (a *service) handle(endpoint bool, fn operation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		var p string
		if endpoint {
			var ok bool
			p, ok = authenticate(r, a.store)
			if !ok {
				core.Error(w, 401, "INVALID_CREDENTIAL", "服务凭据无效或已轮换")
				return
			}
		} else {
			p = r.PathValue("project_id")
		}
		// A publication decision and its last authorization check share a linearization point.
		// Prepare a bounded request body before locking, never wait on a slow client under lock.
		if r.Method != "GET" {
			buf, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
			if err != nil {
				core.Error(w, 413, "BODY_TOO_LARGE", "发布请求最大 128 KiB")
				return
			}
			r.Body = io.NopCloser(strings.NewReader(string(buf)))
		}
		// A slow download must not block revocation, pause or key rotation.
		var after func()
		a.mu.Lock()
		defer func() {
			a.mu.Unlock()
			if after != nil {
				after()
			}
		}()
		if endpoint {
			if _, ok := authenticate(r, a.store); !ok {
				core.Error(w, 401, "INVALID_CREDENTIAL", "服务凭据已轮换")
				return
			}
		}
		s, err := a.load(r.Context(), p)
		if err == nil {
			err = fn(s, w, r)
			if err == nil {
				after = s.after
			}
		}
		if err != nil {
			respond(w, err)
		}
	}
}

func (a *service) load(ctx context.Context, p string) (*state, error) {
	s := &state{service: a, ctx: ctx, project: p, generation: map[string]int{}, deny: blocked{map[string]bool{}, map[string]bool{}}}
	if err := a.store.List(ctx, p, "release", &s.releases); err != nil {
		return nil, err
	}
	var blocks []persistedBlock
	if err := a.store.List(ctx, p, "block", &blocks); err != nil {
		return nil, err
	}
	for _, b := range blocks {
		if b.Kind == "subject" {
			s.deny.Subjects[b.Fingerprint] = true
		} else {
			s.deny.Items[b.Fingerprint] = true
		}
	}
	s.revision = digest(s.deny)
	for _, x := range s.releases {
		s.generation[x.Scene] = max(s.generation[x.Scene], x.Generation)
	}
	for i := range s.releases {
		x := &s.releases[i]
		switch {
		case x.Generation > 0 && s.generation[x.Scene] != x.Generation:
			x.State = "retired"
		case x.State != "draft" && x.State != "rejected" && (!x.Until.After(time.Now()) || x.BlockDigest != s.revision):
			x.State = "invalidated"
		}
	}
	return s, nil
}
func (s *state) find(id string) (release, error) {
	for _, x := range s.releases {
		if x.ID == id {
			return x, nil
		}
	}
	return release{}, sql.ErrNoRows
}
func (s *state) check(x release) error {
	if !x.Until.After(time.Now()) || x.BlockDigest != s.revision || x.Digest != x.seal() || len(x.Sources) == 0 {
		return unavailable()
	}
	for _, src := range x.Sources {
		if err := s.verifySource(s.ctx, s.store, s.project, src); err != nil {
			return err
		}
	}
	return nil
}

func list(s *state, w http.ResponseWriter, r *http.Request) error {
	core.JSON(w, 200, map[string]any{"items": s.releases, "generations": s.generation, "blocks": len(s.deny.Subjects) + len(s.deny.Items)})
	return nil
}
func get(s *state, w http.ResponseWriter, r *http.Request) error {
	x, err := s.find(r.PathValue("id"))
	if err != nil {
		return err
	}
	core.JSON(w, 200, x)
	return nil
}
func create(s *state, w http.ResponseWriter, r *http.Request) error {
	var p plan
	if !core.Read(w, r, &p) {
		return nil
	}
	if err := p.check(); err != nil {
		return bad(err.Error())
	}
	x := release{plan: p, ID: core.ID("release"), State: "draft", Created: time.Now().UTC(), Expected: s.generation[p.Scene]}
	if err := s.store.SaveResult(s.ctx, s.project, "release", x.ID, x, 201); err != nil {
		return err
	}
	core.JSON(w, 201, x)
	return nil
}
func validate(s *state, w http.ResponseWriter, r *http.Request) error {
	x, err := s.find(r.PathValue("id"))
	if err != nil {
		return err
	}
	if x.State != "draft" {
		return conflict("只有草稿能执行批推预检")
	}
	if x.Expected != s.generation[x.Scene] {
		return conflict("场景已换版，请重新建立草稿")
	}
	ins := make([]input, 0, len(x.RunIDs))
	for _, id := range x.RunIDs {
		m, err := s.input(s.ctx, s.store, s.project, id)
		if err != nil {
			return err
		}
		ins = append(ins, m)
	}
	data, err := compile(s.ctx, &x, ins, s.deny)
	if err != nil {
		return bad(err.Error())
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if len(raw) > 128<<20 {
		return bad("超出本机 128 MiB 发布预算，请缩小批次或选择 Spark")
	}
	x.Until = time.Now().UTC().Add(7 * 24 * time.Hour)
	x.DataDigest = hash(raw)
	x.Digest = x.seal()
	if err = x.verify(data); err != nil {
		return bad(err.Error())
	}
	if err = writeFile(s.store.Dir(s.project), x.ID+"-"+x.DataDigest+".json", raw); err != nil {
		return err
	}
	if _, err = s.loadData(x, true); err != nil {
		return err
	}
	x.State = "validated"
	if err = s.store.SaveResult(s.ctx, s.project, "release", x.ID, x, 200); err != nil {
		return err
	}
	core.JSON(w, 200, x)
	return nil
}
func writeFile(root, name string, b []byte) error {
	path := filepath.Join(root, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			if prior, e := os.ReadFile(path); e == nil && hash(prior) == hash(b) {
				return nil
			}
		}
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	cerr := f.Close()
	if err != nil {
		return err
	}
	return cerr
}
func (s *state) loadData(x release, fresh bool) (batch, error) {
	if err := s.check(x); err != nil {
		return nil, err
	}
	key := s.project + "/" + x.Digest
	if !fresh && s.memo[key] != nil {
		return s.memo[key], nil
	}
	path := filepath.Join(s.store.Dir(s.project), x.ID+"-"+x.DataDigest+".json")
	b, err := os.ReadFile(path)
	var data batch
	if err != nil || hash(b) != x.DataDigest || json.Unmarshal(b, &data) != nil || x.verify(data) != nil {
		delete(s.memo, key)
		return nil, conflict("封存的预测明细无法通过完整性校验，请重新预检")
	}
	if len(s.memo) >= 3 {
		clear(s.memo)
	}
	s.memo[key] = data
	return data, nil
}

type confirmation struct {
	Digest     string `json:"digest"`
	Action     string `json:"action"`
	Reason     string `json:"reason"`
	Generation int    `json:"expected_generation"`
}

func transition(s *state, w http.ResponseWriter, r *http.Request) error {
	x, err := s.find(r.PathValue("id"))
	if err != nil {
		return err
	}
	var c confirmation
	if !core.Read(w, r, &c) {
		return nil
	}
	if x.Digest == "" || x.Digest != c.Digest || c.Generation != s.generation[x.Scene] {
		return conflict("当前摘要或场景代次已经更新，请刷新后核实")
	}
	if err = s.check(x); err != nil {
		return err
	}
	switch filepath.Base(r.URL.Path) {
	case "submit":
		if x.State != "validated" {
			return conflict("须先运行批次并预检")
		}
		x.State = "pending"
	case "approval":
		if x.State != "pending" || !slices.Contains([]string{"approve", "reject"}, c.Action) {
			return conflict("只允许对待审版本作出决定")
		}
		x.Decision = strings.TrimSpace(c.Reason)
		if x.Decision == "" || len(x.Decision) > 600 {
			return bad("请填写审批意见，最多 200 个汉字")
		}
		x.State = "approved"
		if c.Action == "reject" {
			x.State = "rejected"
		}
	case "routing":
		switch c.Action {
		case "pause":
			if x.State != "active" {
				return conflict("当前没有可暂停的服务")
			}
			x.State = "paused"
		case "activate", "resume", "rollback":
			if c.Action == "activate" && (x.State != "approved" || x.Expected != c.Generation) ||
				c.Action == "resume" && x.State != "paused" ||
				c.Action == "rollback" && (x.State != "retired" || !x.Online) {
				return conflict("当前发布状态不足以执行该操作")
			}
			if _, err = s.loadData(x, true); err != nil {
				return err
			}
			x.State = "active"
			if c.Action != "resume" {
				for _, current := range s.releases {
					if current.Scene == x.Scene && current.State == "paused" {
						x.State = "paused"
					}
				}
			}
		default:
			return bad("请选择发布、暂停、恢复或回退")
		}
		x.Generation = c.Generation + 1
	}
	if err = s.store.SaveResult(s.ctx, s.project, "release", x.ID, x, 200); err != nil {
		return err
	}
	core.JSON(w, 200, x)
	return nil
}

type row struct {
	Subject    string  `json:"query_key" parquet:"query_key"`
	Item       string  `json:"item_id" parquet:"item_id"`
	Rank       int64   `json:"rank" parquet:"rank"`
	Score      float64 `json:"score" parquet:"score"`
	Reason     string  `json:"reason" parquet:"reason"`
	BuildID    string  `json:"build_id" parquet:"build_id"`
	Generation int64   `json:"generation" parquet:"generation"`
	Until      string  `json:"valid_until" parquet:"valid_until"`
}

func rows(x release, b batch, limit int) []row {
	result := make([]row, 0, min(x.Rows, limit))
	for _, k := range slices.Sorted(maps.Keys(b)) {
		for _, it := range b[k] {
			result = append(result, row{k, it.Item, int64(it.Rank), it.Score, it.Reason, x.ID, int64(x.Generation), x.ValidUntilKey()})
			if len(result) >= limit {
				return result
			}
		}
	}
	return result
}
func preview(s *state, w http.ResponseWriter, r *http.Request) error {
	x, err := s.find(r.PathValue("id"))
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"validated", "approved", "pending", "active"}, x.State) {
		return unavailable()
	}
	data, err := s.loadData(x, false)
	if err != nil {
		return err
	}
	rs := rows(x, data, 10)
	if x.Sources[0].Task != "recommendation" {
		out, err := s.scalars(x, rs)
		if err != nil {
			return err
		}
		core.JSON(w, 200, map[string]any{"items": out})
		return nil
	}
	core.JSON(w, 200, map[string]any{"items": rs})
	return nil
}
func withdraw(s *state, w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Release  string `json:"release_id"`
		Kind     string `json:"kind"`
		Key      string `json:"key"`
		Reason   string `json:"reason"`
		Expected int    `json:"expected_generation"`
	}
	if !core.Read(w, r, &req) {
		return nil
	}
	if !slices.Contains([]string{"subject", "item"}, req.Kind) || strings.TrimSpace(req.Key) == "" || len(req.Key) > 512 || strings.TrimSpace(req.Reason) == "" || len(req.Reason) > 600 {
		return bad("请输入主体或物品编号与撤回原因")
	}
	x, err := s.find(req.Release)
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"active", "paused"}, x.State) || req.Expected != x.Generation {
		return conflict("代次已变化，请重新确认撤回范围")
	}
	data, err := s.loadData(x, true)
	if err != nil {
		return err
	}
	_, ok := data[req.Key]
	if req.Kind == "item" {
		ok = false
		for _, items := range data {
			if slices.ContainsFunc(items, func(it entry) bool { return it.Item == req.Key }) {
				ok = true
				break
			}
		}
	}
	if !ok {
		return bad("该编号不在当前发布中，请检查输入与撤回类型")
	}
	b := persistedBlock{req.Kind, hash([]byte(req.Key)), req.Reason, x.ID, time.Now().UTC()}
	ack := map[string]string{"state": "invalidated", "message": "已阻断后续读取和交付。已下载副本需接收方作废。"}
	if err = s.store.SaveWithResponse(s.ctx, s.project, "block", fmt.Sprintf("%s_%s", req.Kind, b.Fingerprint), b, false, 200, ack); err != nil {
		return err
	}
	clear(s.memo)
	core.JSON(w, 200, ack)
	return nil
}
