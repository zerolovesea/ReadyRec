package data

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"readyrec/internal/dataset"
	"readyrec/internal/source"
)

func TestPersonalSourceConsent(t *testing.T) {
	db, mux := testService(t, "")
	a := service{store: db}
	key := []byte("test-session-only")
	reads := 0
	query := func(c source.PersonalSQL, _ context.Context, cols []string) (*dataset.Table, error) {
		if c.Username != "demo" || c.Password != "not-a-real-password" {
			t.Fatal("wrong credentials")
		}
		if cols == nil {
			return &dataset.Table{Columns: []string{"user_id", "score", "state"}}, nil
		}
		reads++
		if !slices.Equal(cols, []string{"user_id", "score"}) {
			t.Fatal("wrong projection", cols)
		}
		return &dataset.Table{Columns: cols, Rows: []dataset.Row{{Values: []dataset.Cell{{Value: "0007"}, {Value: "4"}}}}}, nil
	}
	test, read := a.personal(key, false, query), a.personal(key, true, query)
	send := func(fn http.HandlerFunc, project, session string, req sqlRequest, want int, dst any) {
		t.Helper()
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		form.WriteField("input", string(body))
		form.Close()
		r := httptest.NewRequest("POST", "/", &buf)
		r.SetPathValue("project_id", project)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.Header.Set("X-Studio-CSRF", session)
		w := httptest.NewRecorder()
		fn(w, r)
		if w.Code != want {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
		for _, bad := range []string{"not-a-real-password", "db.example.test", "private_view"} {
			if strings.Contains(w.Body.String(), bad) {
				t.Fatal("sensitive connection leaked")
			}
		}
		if dst != nil && json.Unmarshal(w.Body.Bytes(), dst) != nil {
			t.Fatal("invalid reply")
		}
	}
	req := sqlRequest{Connection: source.PersonalSQL{Driver: "mysql", Host: "db.example.test", Username: "demo", Password: "not-a-real-password", Relation: "private_view"}}
	send(test, "p", "session1", req, http.StatusOK, &req.Probe)
	if len(req.Probe.Columns) != 3 || req.Probe.Proof == "" || reads != 0 {
		t.Fatal("test should only return names")
	}
	req.Name = "ratings"
	req.Columns = []string{"user_id", "score"}
	send(read, "p", "session1", req, 422, nil)
	req.Authorized = true
	send(read, "other", "session1", req, 422, nil)
	send(read, "p", "session2", req, 422, nil)
	for _, mutate := range []func(*sqlRequest){
		func(v *sqlRequest) { v.Connection.Host = "other.example.test" },
		func(v *sqlRequest) { v.Connection.Password = "changed" },
		func(v *sqlRequest) { v.Connection.Relation = "other" },
		func(v *sqlRequest) { v.Name = "not/allowed" },
		func(v *sqlRequest) { v.Columns = []string{"score", "score"} },
		func(v *sqlRequest) { v.Columns = []string{"unseen"} },
		func(v *sqlRequest) { v.Probe.Columns = []string{"user_id", "score"} },
		func(v *sqlRequest) { v.Probe.Expires = 1; v.Probe.Proof = v.proof(key, "p", "session1") },
	} {
		clone := req
		mutate(&clone)
		send(read, "p", "session1", clone, 422, nil)
	}
	if reads != 0 {
		t.Fatal("unauthorized query")
	}
	var result plan
	send(read, "p", "session1", req, 201, &result)
	if reads != 1 || result.Delta.Inserted != 1 {
		t.Fatal(reads, result.Delta)
	}
	var snap Snapshot
	post(t, mux, "snapshots", map[string]string{"plan_id": result.ID, "digest": result.Digest}, 201, &snap)
	if len(snap.Tables) != 1 || snap.Tables[0].Source != "personal_sql" || snap.Tables[0].Origin != "mysql" || snap.Tables[0].Grant != nil {
		t.Fatal("unexpected source")
	}
	m, err := readTable(t.Context(), db, "p", snap.Tables[0])
	if err != nil || !slices.Equal(m.Rows[0], []string{"0007", "4"}) {
		t.Fatal(err, m)
	}
	req.Parent, req.Name, req.Independent = snap.ID, "ratings_copy", true
	var separate plan
	send(read, "p", "session1", req, 201, &separate)
	if s := separate.Snapshot; s.ParentID != snap.ID || s.Base != req.Name || len(s.Tables) != 1 || s.Tables[0].Origin != "mysql" {
		t.Fatal("independent SQL import inherited existing tables")
	}
	var n int
	if err := db.DB.QueryRow("SELECT count(*) FROM resources WHERE cast(body AS text) LIKE '%not-a-real-password%' OR cast(body AS text) LIKE '%private_view%'").Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected persisted credential", n, err)
	}
	post(t, mux, "connections/test", req, 422, nil)
}
