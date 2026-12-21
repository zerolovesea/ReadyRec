// Package control binds the personal Studio workspace to an authenticated loopback origin.
package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"readyrec/internal/studio/core"
)

type login struct {
	csrf    string
	expires time.Time
}

// Server restricts ambient browser access to the exact local launcher and project.
type Server struct {
	*core.Store
	Host        string
	Movies      bool
	GatewayFile string
	SparkGraph  bool
	Mux         *http.ServeMux
	mu          sync.Mutex
	sessions    map[string]login
	projectOps  map[string]int
	intents     sync.Map
}

func random() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// LaunchURL issues an expiring one-use URL for the owning system user.
func LaunchURL(ctx context.Context, store *core.Store, host string) (string, error) {
	_, _ = store.DB.ExecContext(ctx, "DELETE FROM links WHERE expires<=?", time.Now().Unix())
	code := random()
	_, err := store.DB.ExecContext(ctx, "INSERT INTO links(name,expires) VALUES(?,?)", digest(host+"/"+code), time.Now().Add(5*time.Minute).Unix())
	if err != nil {
		return "", err
	}
	return "http://" + host + "/#launch=" + code, nil
}

// New installs common resources. Domain modules register their own scoped handlers before serving.
func New(store *core.Store, host string, assets fs.FS, movies bool, gateway string) *Server {
	m := http.NewServeMux()
	s := &Server{
		Store: store, Host: host, Movies: movies,
		GatewayFile: gateway, Mux: m, sessions: map[string]login{}, projectOps: map[string]int{},
	}
	m.HandleFunc("GET /v3/projects", s.projects)
	m.HandleFunc("POST /v3/projects", s.projects)
	m.HandleFunc(deleteProject, s.moveProject)
	m.HandleFunc(restoreProject, s.moveProject)
	m.HandleFunc("GET /v3/capabilities", func(w http.ResponseWriter, r *http.Request) {
		_, err := s.gateway()
		core.JSON(w, 200, map[string]any{"movies": s.Movies, "spark": err == nil, "spark_graph": s.SparkGraph, "gpu": false, "cpu": true})
	})
	m.HandleFunc("GET /v3/projects/{project_id}/summary", s.summary)
	m.HandleFunc("GET /v3/projects/{project_id}/audit", s.audit)
	m.HandleFunc("GET /v3/projects/{project_id}/spark/checks", s.checks)
	if store.HistoryOnly {
		m.HandleFunc("GET /v3/projects/{project_id}/history/{kind}", s.history)
	} else {
		m.HandleFunc("/v3/projects/{project_id}/spark/v2/{rest...}", s.spark)
	}
	if assets != nil {
		files := http.FileServerFS(assets)
		m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			b, err := fs.ReadFile(assets, "index.html")
			if err != nil {
				http.Error(w, "请先构建控制台", 503)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(bytes.Replace(b, []byte("<html "), []byte("<html data-studio=\"v3\" "), 1))
		})
		m.Handle("GET /assets/", files)
		m.Handle("GET /favicon.svg", files)
		m.Handle("GET /ReadyRec.svg", files)
		m.Handle("GET /ReadyRec-dark.svg", files)
		m.Handle("GET /studio-mark.png", files)
	}
	return s
}
func (s *Server) cookieName() string { return "rr_studio_" + digest(s.Host)[:12] }
func (s *Server) session(w http.ResponseWriter, r *http.Request) (login, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cookie, err := r.Cookie(s.cookieName())
	if err == nil {
		if l, ok := s.sessions[cookie.Value]; ok && time.Now().Before(l.expires) {
			return l, true
		}
	}
	core.Error(w, 401, "SESSION_REQUIRED", "请从本机启动器打开工作台。")
	return login{}, false
}
func (s *Server) grant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Proof string `json:"proof"`
	}
	if !core.Read(w, r, &body) {
		return
	}
	result, err := s.DB.ExecContext(r.Context(), "DELETE FROM links WHERE name=? AND expires>?", digest(s.Host+"/"+body.Proof), time.Now().Unix())
	if err != nil {
		core.Error(w, 503, "BUSY", "启动服务繁忙。")
		return
	}
	if n, _ := result.RowsAffected(); n != 1 {
		core.Error(w, 401, "INVALID_PROOF", "启动链接已失效，请重新打开。")
		return
	}
	s.mu.Lock()
	for id, l := range s.sessions {
		if time.Now().After(l.expires) {
			delete(s.sessions, id)
		}
	}
	id := random()
	l := login{random(), time.Now().Add(12 * time.Hour)}
	s.sessions[id] = l
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: id, Path: "/v3/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 43200})
	s.sessionJSON(w, l)
}
func (s *Server) sessionJSON(w http.ResponseWriter, l login) {
	core.JSON(w, 200, map[string]any{"history_only": s.HistoryOnly, "principal": "本机用户", "mode": "personal", "csrf": l.csrf})
}

var idKey = regexp.MustCompile("^[a-zA-Z0-9_-]{8,128}$")

// Even a successful idempotent replay must not turn a cached private
// prediction into a permanent read grant. Keep the intent key only.
func containsHiveSample(path string, raw []byte) bool {
	if !strings.Contains(path, "/spark/graph/runs") {
		return false
	}
	var result struct {
		Plan struct {
			Hive bool `json:"hive"`
		} `json:"plan"`
		Preview json.RawMessage `json:"preview"`
		Receipt json.RawMessage `json:"receipt"`
	}
	return json.Unmarshal(raw, &result) != nil || (result.Plan.Hive && (len(result.Preview) > 0 || len(result.Receipt) > 0))
}

// ServeHTTP 在命中历史回执前先校验会话、来源及项目状态。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	trace := core.ID("t")
	w.Header().Set("X-Trace-ID", trace)
	if r.Host != s.Host || r.URL.RawPath != "" || path.Clean(r.URL.Path) != r.URL.Path {
		core.Error(w, 403, "ORIGIN", "工作区地址不符。")
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/v3/") {
		s.Mux.ServeHTTP(w, r)
		return
	}
	write := r.Method != "GET" && r.Method != "HEAD"
	origin := r.Header.Get("Origin")
	if (origin != "" || write && !strings.HasPrefix(r.URL.Path, "/v3/endpoints/")) && origin != "http://"+s.Host {
		core.Error(w, 403, "ORIGIN", "请从工作台提交。")
		return
	}
	if s.HistoryOnly && r.URL.Path != "/v3/session" && (write || strings.HasPrefix(r.URL.Path, "/v3/endpoints/") || r.URL.Path == "/v3/capabilities" || strings.Contains(r.URL.Path, "/spark/v2/") || strings.Contains(r.URL.Path, "/spark/graph")) {
		core.Error(w, 403, "HISTORY_ONLY", "当前是历史副本，禁止提交作业、连接集群或交付。")
		return
	}
	if tail, found := strings.CutPrefix(r.URL.Path, "/v3/endpoints/"); found {
		// Endpoint credentials are retained for restoration, but may never
		// grant access to a project in the recycle bin.
		project, _, valid := strings.Cut(tail, "~")
		var item Project
		if !valid || s.Get(r.Context(), "", "project", project, &item) != nil {
			core.Error(w, 401, "INVALID_CREDENTIAL", "服务凭据无效或已轮换")
			return
		}
		s.Mux.ServeHTTP(w, r)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/v3/session" {
		s.grant(w, r)
		return
	}
	l, ok := s.session(w, r)
	if !ok {
		return
	}
	if write && subtle.ConstantTimeCompare([]byte(l.csrf), []byte(r.Header.Get("X-Studio-CSRF"))) != 1 {
		core.Error(w, 403, "CSRF", "请刷新页面后重新确认。")
		return
	}
	if r.URL.Path == "/v3/session" {
		if r.Method == "GET" {
			s.sessionJSON(w, l)
			return
		}
		if r.Method == "DELETE" {
			c, _ := r.Cookie(s.cookieName())
			s.mu.Lock()
			delete(s.sessions, c.Value)
			s.mu.Unlock()
			w.WriteHeader(204)
			return
		}
		w.WriteHeader(405)
		return
	}
	project := ""
	moving := false
	if tail, found := strings.CutPrefix(r.URL.Path, "/v3/projects/"); found {
		project, _, _ = strings.Cut(tail, "/")
		if write || strings.Contains(r.URL.Path, "/spark/v2/") {
			_, route := s.Mux.Handler(r)
			moving = route == deleteProject || route == restoreProject
			if !s.reserveProject(project, moving) {
				core.Error(w, 409, "PROJECT_BUSY", "项目正在处理其他操作，请稍后重试。")
				return
			}
			defer s.releaseProject(project)
		}
		// Moves check their expected source index inside the handler. This
		// lets a retry replay its acknowledgement after the index changed.
		var item Project
		if !moving && s.Get(r.Context(), "", "project", project, &item) != nil {
			core.Error(w, 404, "NOT_FOUND", "项目不存在。")
			return
		}
	}
	if !write {
		s.Mux.ServeHTTP(w, r)
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if !idKey.MatchString(key) {
		core.Error(w, 422, "INVALID_KEY", "缺少有效的操作号。")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	// Spark has its own durable action ledger. Preserve the original intent key.
	if strings.Contains(r.URL.Path, "/spark/v2/") {
		s.Mux.ServeHTTP(w, r)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		core.Error(w, 413, "TOO_LARGE", "请求过大或传输中断。")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	method := r.Method + " " + r.URL.RequestURI()
	action := r.Method + " " + s.pattern(r)
	k := digest(method + "\n" + key)
	d := fmt.Sprintf("%x", sha256.Sum256(body))
	if localMutation(action) {
		s.localWrite(w, r, mutation{k, d, project, action, trace})
		return
	}
	result, err := s.DB.ExecContext(r.Context(), "INSERT OR IGNORE INTO requests VALUES(?,?,0,NULL,?)", k, d, time.Now().UnixMicro())
	if err != nil {
		core.Error(w, 503, "BUSY", "操作登记失败。")
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		var old string
		var status int
		var b []byte
		if err = s.DB.QueryRowContext(r.Context(), "SELECT digest,status,result FROM requests WHERE key=?", k).Scan(&old, &status, &b); err != nil || old != d || status == 0 || b == nil || containsHiveSample(r.URL.Path, b) {
			core.Error(w, 409, "CHECK_INTENT", "该操作号已使用，请核对原任务。")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(b)
		return
	}
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Trace-ID", trace)
	s.Mux.ServeHTTP(rec, r)
	var cached []byte
	if strings.Contains(r.URL.Path, "/spark/graph/") && rec.Body.Len() < 1<<20 {
		// Return the original action acknowledgement after a lost response.
		cached = rec.Body.Bytes()
	}
	switch path.Base(r.URL.Path) {
	case "import", "schedules", "complete", "draft", "plan", "projects", "connections", "feature-versions", "snapshots", "compose", "flows", "uploads", "runs", "approval", "plans", "cancel", "reports":
		if rec.Body.Len() < 1<<20 {
			cached = rec.Body.Bytes()
		}
	}
	if len(cached) > 0 && containsHiveSample(r.URL.Path, cached) {
		cached = nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err == nil {
		defer tx.Rollback()
		_, err = tx.ExecContext(ctx, "UPDATE requests SET status=?,result=? WHERE key=?", rec.Code, cached, k)
		if err == nil {
			_, err = tx.ExecContext(ctx, "INSERT INTO audit(project,action,status,trace,at_us) VALUES(?,?,?,?,?)", project, action, rec.Code, trace, time.Now().UnixMicro())
		}
		if err == nil {
			err = tx.Commit()
		}
	}
	if err != nil {
		core.Error(w, 503, "VERIFY", "请核对操作记录，不要重复提交。")
		return
	}
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}
func (s *Server) pattern(r *http.Request) string {
	_, p := s.Mux.Handler(r)
	if _, b, ok := strings.Cut(p, " "); ok {
		return b
	}
	return p
}

// Project is an immutable personal workspace identity.
type Project struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created_at"`
}

func (s *Server) projects(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" || r.Method == "HEAD" {
		var list []Project
		kind := "project"
		if r.URL.Query().Get("deleted") == "true" {
			kind = deletedProject
		}
		if s.List(r.Context(), "", kind, &list) != nil {
			core.Error(w, 503, "READ", "项目列表暂不可用。")
			return
		}
		core.JSON(w, 200, map[string]any{"items": list, "as_of": time.Now().UTC(), "next_cursor": nil})
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !core.Read(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if len([]rune(name)) > 60 || name == "" || strings.ContainsAny(name, "\r\n\x00") {
		core.Error(w, 422, "NAME", "项目名称应为 1 至 60 个字符。")
		return
	}
	project := Project{core.ID("p"), name, time.Now().UTC()}
	if s.SaveResult(r.Context(), "", "project", project.ID, project, 201) != nil {
		core.Error(w, 503, "CREATE", "项目创建失败。")
		return
	}
	core.JSON(w, 201, project)
}
func (s *Server) summary(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("project_id")
	counts := map[string]int{}
	sparkKind := "spark_graph"
	if s.HistoryOnly {
		sparkKind = "spark_history"
	}
	rows, err := s.DB.QueryContext(r.Context(), "SELECT kind,count(*) FROM resources WHERE project=? AND kind IN ('snapshot','feature_version','run','release','delivery','report','hive_check',?) GROUP BY kind", p, sparkKind)
	if err != nil {
		core.Error(w, 503, "READ", "项目统计暂不可用。")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int
		if rows.Scan(&k, &n) == nil {
			if k == sparkKind {
				k = "spark_graph"
			}
			counts[k] = n
		}
	}
	core.JSON(w, 200, counts)
}
func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.QueryContext(r.Context(), "SELECT action,status,trace,at_us FROM audit WHERE project=? ORDER BY seq DESC LIMIT 100", r.PathValue("project_id"))
	if err != nil {
		core.Error(w, 503, "READ", "操作记录暂不可用。")
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var action, trace string
		var status int
		var stamp int64
		if rows.Scan(&action, &status, &trace, &stamp) == nil {
			items = append(items, map[string]any{"action": action, "status": status, "trace": trace, "at": time.UnixMicro(stamp).UTC()})
		}
	}
	core.JSON(w, 200, map[string]any{"items": items})
}
