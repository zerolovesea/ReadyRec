package control

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (c *client) newWorkspaceProject(t *testing.T, key string) Project {
	t.Helper()
	response := c.do("POST", "/v3/projects", `{"name":"阅读平台"}`, key)
	var p Project
	if response.Code != 201 || json.Unmarshal(response.Body.Bytes(), &p) != nil || p.ID == "" {
		t.Fatal(response.Code, response.Body)
	}
	return p
}

func TestProjectRecycleBin(t *testing.T) {
	c := setup(t)
	c.auth(t)
	first := c.newWorkspaceProject(t, "create_one")
	second := c.newWorkspaceProject(t, "create_two")
	base := "/v3/projects/" + first.ID
	list := func(query string, expected ...Project) {
		t.Helper()
		res := c.do("GET", "/v3/projects"+query, "", "")
		var out struct{ Items []Project }
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || out.Items == nil || len(out.Items) != len(expected) {
			t.Fatal(res.Code, res.Body)
		}
		for i, p := range expected {
			if out.Items[i] != p {
				t.Errorf("unexpected project listing: %v", out.Items)
			}
		}
	}
	st := c.srv.Store
	ctx := t.Context()
	if err := st.Create(ctx, first.ID, "snapshot", "snap_a", map[string]string{"name": "history"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Create(ctx, "", "gateway", "binding", first.ID); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(st.Dir(first.ID), "local.data")
	if err := os.WriteFile(artifact, []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	c.srv.Mux.HandleFunc("GET /v3/endpoints/{endpoint}/test", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(204)
	})
	endpoint := "/v3/endpoints/" + first.ID + "~service/test"
	list("", second, first)
	list("?deleted=true")
	if c.do("GET", endpoint, "", "").Code != 204 {
		t.Fatal("endpoint is unavailable before deletion")
	}
	for i := range 2 {
		got := c.do("DELETE", base, "{}", "move_first")
		var item Project
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &item) != nil || item != first {
			t.Fatal(i, got.Code, got.Body)
		}
	}
	list("", second)
	list("?deleted=true", first)
	if got := c.do("GET", base+"/summary", "", ""); got.Code != 404 {
		t.Fatal(got.Code, got.Body)
	}
	if got := c.do("POST", base+"/runs", "{}", "move_first"); got.Code != 404 {
		t.Fatal(got.Code, got.Body)
	}
	if got := c.do("GET", endpoint, "", ""); got.Code != 401 {
		t.Fatal("endpoint bypassed project archive", got.Code)
	}
	if got := c.do("DELETE", base, "{}", "move_twice"); got.Code != 404 {
		t.Fatal(got.Code, got.Body)
	}
	if got := c.do("DELETE", "/v3/projects/"+second.ID, "", "move_second"); got.Code != 200 {
		t.Fatal(got.Code, got.Body)
	}
	list("")
	list("?deleted=true", second, first)
	for i := range 2 {
		got := c.do("POST", base+"/restore", "{}", "restore_one")
		var item Project
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &item) != nil || item != first {
			t.Fatal(i, got.Code, got.Body)
		}
	}
	list("", first)
	list("?deleted=true", second)
	if got := c.do("GET", base+"/summary", "", ""); got.Code != 200 || !strings.Contains(got.Body.String(), `"snapshot":1`) {
		t.Fatal(got.Code, got.Body)
	}
	if b, err := os.ReadFile(artifact); err != nil || string(b) != "retained" {
		t.Fatal("project artifacts were modified")
	}
	var owner string
	if st.Get(ctx, "", "gateway", "binding", &owner) != nil || owner != first.ID {
		t.Fatal("gateway ownership changed")
	}
	audit := c.do("GET", base+"/audit", "", "").Body.String()
	if strings.Count(audit, restoreProject) != 1 || strings.Count(audit, deleteProject) != 2 {
		t.Fatal("missing or duplicate audit events", audit)
	}
}

func TestProjectMoveProtection(t *testing.T) {
	c := setup(t)
	c.auth(t)
	p := c.newWorkspaceProject(t, "protect_one")
	base := "/v3/projects/" + p.ID
	if got := c.do("DELETE", base, `{"project_id":"other"}`, "wrong_body"); got.Code != 422 {
		t.Fatal(got.Code, got.Body)
	}
	if got := c.do("POST", base+"/restore", "{}", "not_in_bin"); got.Code != 404 {
		t.Fatal(got.Code, got.Body)
	}
	if got := c.do("DELETE", base, "{}", ""); got.Code != 422 {
		t.Fatal(got.Code, got.Body)
	}
	c.srv.HistoryOnly = true
	if got := c.do("DELETE", base, "{}", "in_history"); got.Code != 403 {
		t.Fatal(got.Code, got.Body)
	}
	c.srv.HistoryOnly = false
	c.csrf = "invalid"
	if got := c.do("DELETE", base, "{}", "wrong_csrf"); got.Code != 403 {
		t.Fatal(got.Code, got.Body)
	}
	c.cookie = nil
	if got := c.do("DELETE", base, "{}", "no_session"); got.Code != 401 {
		t.Fatal(got.Code, got.Body)
	}
}

func TestProjectDeletionBlockers(t *testing.T) {
	for _, tc := range []struct {
		kind string
		raw  string
	}{
		{"run", `{"state":"queued"}`},
		{"run", `{"state":"validating"}`},
		{"spark_graph", `{"state":"predicting"}`},
		{"spark_graph", `{"state":"unknown"}`},
		{"batch_run", `{"state":"running"}`},
		{"schedule", `{"state":"armed"}`},
		{"alert_rule", `{"enabled":true}`},
		{"event_consumer", `{"paused":false,"last_seq":9,"committed_seq":3}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			c := setup(t)
			c.auth(t)
			p := c.newWorkspaceProject(t, "new_busy")
			if err := c.srv.Create(t.Context(), p.ID, tc.kind, "task", json.RawMessage(tc.raw)); err != nil {
				t.Fatal(err)
			}
			base := "/v3/projects/" + p.ID
			if got := c.do("DELETE", base, "{}", "busy_delete"); got.Code != 409 || !strings.Contains(got.Body.String(), "PROJECT_BUSY") {
				t.Fatal(got.Code, got.Body)
			}
			if got := c.do("GET", base+"/summary", "", ""); got.Code != 200 {
				t.Fatal("busy project disappeared", got.Code)
			}
		})
	}
}

func TestProjectMoveUsesEffectiveOnlineRoute(t *testing.T) {
	c := setup(t)
	c.auth(t)
	p := c.newWorkspaceProject(t, "new_online")
	base := "/v3/projects/" + p.ID
	add := func(id, scene, state string, generation int, online bool, valid time.Duration) {
		t.Helper()
		if err := c.srv.Create(t.Context(), p.ID, "release", id, map[string]any{
			"id": id, "scene": scene, "state": state, "online": online, "generation": generation,
			"valid_until":  time.Now().Add(valid),
			"block_digest": digest(`{"Subjects":{},"Items":{}}`),
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("online", "feed", "active", 1, true, time.Hour)
	if got := c.do("DELETE", base, "{}", "delete_live"); got.Code != 409 || !strings.Contains(got.Body.String(), "在线服务") {
		t.Fatal(got.Code, got.Body)
	}
	add("paused", "feed", "paused", 2, true, time.Hour)
	add("expired", "archive", "active", 1, true, -time.Hour)
	add("files", "offline", "active", 1, false, time.Hour)
	if got := c.do("DELETE", base, "{}", "delete_safe"); got.Code != 200 {
		t.Fatal(got.Code, got.Body)
	}
}

func TestProjectMoveDuringSubmission(t *testing.T) {
	c := setup(t)
	c.auth(t)
	first := c.newWorkspaceProject(t, "submit_one")
	second := c.newWorkspaceProject(t, "submit_two")
	base := "/v3/projects/" + first.ID
	started, finish := make(chan struct{}), make(chan struct{})
	c.srv.Mux.HandleFunc("POST /v3/projects/{project_id}/submit", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-finish
		w.WriteHeader(202)
	})
	done := make(chan int, 1)
	go func() { done <- c.do("POST", base+"/submit", "{}", "submit_op").Code }()
	<-started
	busy := c.do("DELETE", base, "{}", "delete_one")
	free := c.do("DELETE", "/v3/projects/"+second.ID, "{}", "delete_two")
	close(finish)
	if <-done != 202 || busy.Code != 409 || free.Code != 200 {
		t.Fatal("project admission", busy.Code, free.Code)
	}
	if got := c.do("DELETE", base, "{}", "delete_one"); got.Code != 200 {
		t.Fatal(got.Code, got.Body)
	}
}
