package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"readyrec/internal/studio/core"
	"strings"
	"testing"
)

type client struct {
	srv    *Server
	csrf   string
	cookie *http.Cookie
}

func setup(t *testing.T) *client {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	st, err := core.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &client{srv: New(st, "127.0.0.1:64331", nil, false, "")}
}
func (c *client) do(method, p, body, key string) *httptest.ResponseRecorder {
	u := "http://" + c.srv.Host
	req := httptest.NewRequest(method, u+p, strings.NewReader(body))
	req.Header.Set("Origin", u)
	req.Header.Set("X-Studio-CSRF", c.csrf)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	rec := httptest.NewRecorder()
	c.srv.ServeHTTP(rec, req)
	return rec
}
func (c *client) auth(t *testing.T) {
	t.Helper()
	u, err := LaunchURL(context.Background(), c.srv.Store, c.srv.Host)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(u)
	body := "{\"proof\":\"" + strings.TrimPrefix(parsed.Fragment, "launch=") + "\"}"
	rec := c.do("POST", "/v3/session", body, "")
	if rec.Code != 200 {
		t.Fatalf("handshake %d", rec.Code)
	}
	c.cookie = rec.Result().Cookies()[0]
	if !c.cookie.HttpOnly || c.cookie.SameSite != http.SameSiteStrictMode || c.cookie.Path != "/v3/" {
		t.Fatal("session cookie scope")
	}
	var data struct {
		CSRF string `json:"csrf"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &data) != nil || data.CSRF == "" {
		t.Fatal("csrf")
	}
	c.csrf = data.CSRF
	if r := c.do("POST", "/v3/session", body, ""); r.Code != 401 {
		t.Fatal("reusable proof")
	}
}
func TestSessionScope(t *testing.T) {
	c := setup(t)
	if r := c.do("GET", "/v3/projects", "", ""); r.Code != 401 {
		t.Fatal("bare access")
	}
	c.auth(t)
	if r := c.do("GET", "/v3/projects/p_unknown/summary", "", ""); r.Code != 404 {
		t.Fatal("missing project")
	}
	csrf := c.csrf
	c.csrf = ""
	if r := c.do("POST", "/v3/projects", "{}", "intent_1"); r.Code != 403 {
		t.Fatal("csrf")
	}
	c.csrf = csrf
	req := httptest.NewRequest("GET", "http://localhost/v3/projects", nil)
	req.AddCookie(c.cookie)
	w := httptest.NewRecorder()
	c.srv.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("unexpected host")
	}
	if r := c.do("DELETE", "/v3/session", "{}", ""); r.Code != 204 {
		t.Fatal(r.Code)
	}
	if r := c.do("GET", "/v3/session", "", ""); r.Code != 401 {
		t.Fatal("logout")
	}
}
func TestIntentAndProjectBoundary(t *testing.T) {
	c := setup(t)
	c.auth(t)
	newProject := func(k string) Project {
		b := "{\"name\":\"Movies\"}"
		r := c.do("POST", "/v3/projects", b, k)
		if r.Code != 201 {
			t.Fatal(r.Code, r.Body.String())
		}
		var p Project
		if json.Unmarshal(r.Body.Bytes(), &p) != nil {
			t.Fatal("project")
		}
		if another := c.do("POST", "/v3/projects", b, k); another.Code != 201 || r.Body.String() != another.Body.String() {
			t.Fatal("idempotency")
		}
		if diff := c.do("POST", "/v3/projects", "{}", k); diff.Code != 409 {
			t.Fatal("key reuse")
		}
		return p
	}
	a, b := newProject("project_A"), newProject("project_B")
	if a.ID == b.ID {
		t.Fatal("identity collision")
	}
	if err := c.srv.Create(context.Background(), a.ID, "run", "a", struct{}{}); err != nil {
		t.Fatal(err)
	}
	if r := c.do("GET", "/v3/projects/"+b.ID+"/summary", "", ""); r.Code != 200 || strings.Contains(r.Body.String(), "run") {
		t.Fatal("cross-project count")
	}
	if r := c.do("GET", "/v3/projects/"+a.ID+"/spark/v2/workspace", "", ""); r.Code != 503 {
		t.Fatal("no tunnel")
	}
}

func TestComposeIntentReplay(t *testing.T) {
	c := setup(t)
	c.auth(t)
	if err := c.srv.Create(t.Context(), "", "project", "p", Project{ID: "p"}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	c.srv.Mux.HandleFunc("POST /v3/projects/{project_id}/snapshots/compose", func(w http.ResponseWriter, _ *http.Request) {
		calls++
		core.JSON(w, 201, map[string]string{"id": "next"})
	})
	const path = "/v3/projects/p/snapshots/compose"
	const body = `{"parent_id":"s","tables":[{"snapshot_id":"s","name":"events"}]}`
	first := c.do("POST", path, body, "compose_1")
	retry := c.do("POST", path, body, "compose_1")
	changed := c.do("POST", path, strings.Replace(body, "events", "items", 1), "compose_1")
	if calls != 1 || first.Code != 201 || retry.Code != 201 || retry.Body.String() != first.Body.String() || changed.Code != 409 {
		t.Fatal("composition replay must return the original acknowledgement only for the original selection")
	}
}

func TestReadBackOmitsSamplesAndCannotCrossProjects(t *testing.T) {
	c := setup(t)
	c.auth(t)
	ctx := context.Background()
	for _, p := range []string{"p_alpha", "p_beta"} {
		if err := c.srv.Create(ctx, "", "project", p, Project{ID: p}); err != nil {
			t.Fatal(err)
		}
	}
	const raw = `{"delivery_id":"delivery_abc","row_count":1,"sql":"SELECT item_id FROM example WHERE delivery_id='delivery_abc' LIMIT 10","rows":[["private-value","b","1","popular","build_1","2","1998"]]}`
	if _, err := c.srv.recordCheck(ctx, "p_alpha", "deliveries/delivery_other/preview", strings.NewReader(raw)); err == nil {
		t.Fatal("mismatched receipt")
	}
	for _, broken := range []string{
		strings.Replace(raw, "LIMIT 10", "; DROP TABLE t LIMIT 10", 1),
		strings.Replace(raw, `"private-value",`, "", 1),
		strings.Replace(raw, "row_count\":1", "row_count\":0", 1),
		strings.Replace(raw, "row_count\":1", "row_count\":9", 1),
		raw + raw,
	} {
		if _, err := c.srv.recordCheck(ctx, "p_alpha", "deliveries/delivery_abc/preview", strings.NewReader(broken)); err == nil {
			t.Fatal("malformed receipt persisted")
		}
	}
	for range 2 {
		b, err := c.srv.recordCheck(ctx, "p_alpha", "deliveries/delivery_abc/preview", strings.NewReader(raw))
		if err != nil || string(b) != raw {
			t.Fatal(err)
		}
	}
	res := c.do("GET", "/v3/projects/p_alpha/spark/checks", "", "")
	if res.Code != 200 || strings.Count(res.Body.String(), "verified_at") != 1 || strings.Contains(res.Body.String(), "private-value") {
		t.Fatal(res.Body.String())
	}
	if other := c.do("GET", "/v3/projects/p_beta/spark/checks", "", ""); other.Code != 200 || strings.Contains(other.Body.String(), "delivery_abc") {
		t.Fatal(other.Body.String())
	}
}

func TestHistoricalScope(t *testing.T) {
	c := setup(t)
	c.srv.Store.HistoryOnly = true
	c.srv = New(c.srv.Store, c.srv.Host, nil, true, "")
	c.auth(t)
	if err := c.srv.Create(t.Context(), "", "project", "p_demo", Project{ID: "p_demo"}); err != nil {
		t.Fatal(err)
	}
	if err := c.srv.Create(t.Context(), "p_demo", "run", "r", map[string]string{"id": "r", "name": "test", "private": "hidden"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v3/projects", "/v3/projects/p_demo/spark/v2/workspace", "/v3/endpoints/p_demo~r/predict", "/v3/projects/p_demo/runs"} {
		if got := c.do("POST", path, "{}", "intent_example"); got.Code != 403 {
			t.Fatal(path, got.Code)
		}
	}
	got := c.do("GET", "/v3/projects/p_demo/history/run", "", "")
	if got.Code != 200 || strings.Contains(got.Body.String(), "hidden") || !strings.Contains(got.Body.String(), "test") {
		t.Fatal(got.Body.String())
	}
}

func TestRotatedGatewayRetainsBinding(t *testing.T) {
	c := setup(t)
	c.auth(t)
	ctx := t.Context()
	for _, p := range []string{"p_one", "p_two"} {
		if err := c.srv.Create(ctx, "", "project", p, Project{ID: p}); err != nil {
			t.Fatal(err)
		}
	}
	token := strings.Repeat("a", 64)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Path != "/v2/workspace" {
			t.Error("incorrect gateway request")
		}
		w.Write([]byte("{}"))
	}))
	defer upstream.Close()
	url, _ := url.Parse(upstream.URL)
	binding := digest("original")
	cfg := `{"port":` + url.Port() + `,"token":"` + token + `","binding":"` + binding + `"}`
	c.srv.GatewayFile = t.TempDir() + "/gateway.json"
	if err := os.WriteFile(c.srv.GatewayFile, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"p_one", "p_two"} {
		if c.do("GET", "/v3/projects/"+p+"/spark/v2/workspace", "", "").Code != 403 {
			t.Fatal("fresh workspace may not adopt a retained connection")
		}
	}
	if err := c.srv.Create(ctx, "", "gateway", binding, "p_one"); err != nil {
		t.Fatal(err)
	}
	if c.do("GET", "/v3/projects/p_two/spark/v2/workspace", "", "").Code != 403 {
		t.Fatal("foreign project")
	}
	if c.do("GET", "/v3/projects/p_one/spark/v2/workspace", "", "").Code != 200 {
		t.Fatal("owner failed to reconnect")
	}
}

func TestCachedHiveRows(t *testing.T) {
	const path = "/v3/projects/p/spark/graph/runs/id/publish"
	if !containsHiveSample(path, []byte(`{"plan":{"hive":true},"preview":[["private"]]}`)) ||
		!containsHiveSample(path, []byte(`{"plan":{"hive":true},"receipt":{"rows":[["private"]]}}`)) ||
		containsHiveSample(path, []byte(`{"plan":{"hive":true},"state":"training"}`)) ||
		containsHiveSample(path, []byte(`{"plan":{},"preview":[["public"]]}`)) {
		t.Fatal("unexpected sample cache decision")
	}
}
