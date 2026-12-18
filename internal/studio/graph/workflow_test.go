package graph

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"readyrec/internal/studio/core"
)

func workflowFixture(t *testing.T) *service {
	t.Helper()
	st, err := core.Open(t.TempDir() + "/store")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &service{ctx: t.Context(), st: st}
}

func readWorkflow(t *testing.T, s *service, project string) workflow {
	t.Helper()
	req := httptest.NewRequest("GET", "/", nil)
	req.SetPathValue("project_id", project)
	w := httptest.NewRecorder()
	s.workflow(w, req)
	var got workflow
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatal(w.Body.String())
	}
	return got
}

func TestWorkflowFollowsCurrentSnapshot(t *testing.T) {
	s := workflowFixture(t)
	save := func(kind, id, body string) {
		t.Helper()
		if err := s.st.Create(t.Context(), "p_a", kind, id, json.RawMessage(body)); err != nil {
			t.Fatal(err)
		}
	}
	read := func() workflow {
		t.Helper()
		return readWorkflow(t, s, "p_a")
	}
	if read().Data != nil {
		t.Fatal("empty project")
	}
	save("snapshot", "a", `{"base":"a","tables":[{"name":"a","rows":12,"source":"file"}]}`)
	save("feature_version", "f", `{"name":"calc","columns":["price"],"snapshot_id":"a","rows":10}`)
	save("run", "r", `{"name":"model","state":"succeeded","feature_version":"f","approved":true}`)
	save("release", "v", `{"name":"service","state":"active","run_ids":["r"],"online":true}`)
	save("release", "x", `{"name":"unrelated","state":"active","run_ids":["old"]}`)
	if got := read(); got.Data.Rows != 12 || got.Features.Size != 1 || got.Model.ID != "r" || got.Release.ID != "v" || !got.Release.Online {
		t.Fatal(got)
	}
	save("spark_graph", "g", `{"state":"predicted","plan":{"config":{"name":"cluster","feature_version":"f"}}}`)
	if got := read(); got.Model.ID != "g" || got.Release != nil {
		t.Fatal(got)
	}
	save("snapshot", "b", `{"base":"b","tables":[{"name":"b","rows":123,"source":"file"},{"name":"c","rows":23,"source":"file"}]}`)
	if got := read(); got.Data.ID != "b" || got.Data.Unlinked != 1 || got.Features != nil || got.Model != nil || got.Release != nil {
		t.Fatal(got)
	}
}

func TestWorkflowDeliveryFollowsActiveGeneration(t *testing.T) {
	s := workflowFixture(t)
	put := func(project, kind, id string, body any) {
		t.Helper()
		if err := s.st.Put(t.Context(), project, kind, id, body); err != nil {
			t.Fatal(err)
		}
	}
	put("p_a", "snapshot", "a", json.RawMessage(`{"base":"a","tables":[{"name":"a","rows":12}]}`))
	put("p_a", "feature_version", "f", json.RawMessage(`{"name":"features","columns":["rating"],"snapshot_id":"a","rows":10}`))
	put("p_a", "run", "r", json.RawMessage(`{"name":"model","state":"succeeded","feature_version":"f","approved":true}`))
	release := map[string]any{
		"name": "batch", "scene": "home", "run_ids": []string{"other", "r"}, "generation": 1,
		"state": "active", "online": false, "valid_until": time.Now().Add(time.Hour),
		"block_digest": hash([]byte(`{"Subjects":{},"Items":{}}`)),
	}
	save := func() { put("p_a", "release", "v", release) }
	check := func(state string, online, delivered bool) {
		t.Helper()
		got := readWorkflow(t, s, "p_a").Release
		if got == nil || got.ID != "v" || got.State != state || got.Online != online || got.Delivered != delivered {
			t.Fatalf("want state=%s online=%t delivered=%t, got %+v", state, online, delivered, got)
		}
	}
	save()
	check("active", false, false)
	receipt := json.RawMessage(`{"release_id":"v","generation":1,"state":"committed"}`)
	put("p_b", "delivery", "foreign", receipt)
	put("p_b", "release", "v", json.RawMessage(`{"scene":"home","generation":5}`))
	put("p_a", "release", "other", json.RawMessage(`{"scene":"search","generation":5,"run_ids":["old"]}`))
	put("p_a", "delivery", "other", json.RawMessage(`{"release_id":"other","generation":1,"state":"committed"}`))
	put("p_a", "delivery", "void", json.RawMessage(`{"release_id":"v","generation":1,"state":"invalidated"}`))
	check("active", false, false)
	put("p_a", "delivery", "current", receipt)
	check("active", false, true)
	release["generation"], release["state"] = 2, "paused"
	save()
	check("paused", false, false)
	release["generation"], release["state"], release["online"] = 3, "active", true
	save()
	check("active", true, false)
	put("p_a", "delivery", "resumed", json.RawMessage(`{"release_id":"v","generation":3,"state":"committed"}`))
	check("active", true, true)
	release["valid_until"] = time.Now().Add(-time.Minute)
	save()
	check("invalidated", true, false)
	release["valid_until"] = time.Now().Add(time.Hour)
	save()
	put("p_b", "block", "foreign", json.RawMessage(`{"kind":"item","fingerprint":"x"}`))
	check("active", true, true)
	put("p_a", "block", "block", json.RawMessage(`{"kind":"subject","fingerprint":"y"}`))
	check("invalidated", true, false)
	release["block_digest"] = hash([]byte(`{"Subjects":{"y":true},"Items":{}}`))
	save()
	check("active", true, true)
	put("p_a", "release", "new", json.RawMessage(`{"scene":"home","generation":4,"state":"active","run_ids":["old"]}`))
	check("retired", true, false)
}
