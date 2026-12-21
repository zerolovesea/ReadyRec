package control

import (
	"net/http/httptest"
	"sync"
	"testing"

	"readyrec/internal/studio/delivery"
)

func TestFailedAuditRollsBackOperation(t *testing.T) {
	c := setup(t)
	c.auth(t)
	_, err := c.srv.DB.Exec("CREATE TRIGGER test_audit_abort BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT,'fault injection'); END")
	if err != nil {
		t.Fatal(err)
	}
	send := func() int { return c.do("POST", "/v3/projects", `{"name":"test"}`, "test_review_01").Code }
	if got := send(); got != 503 {
		t.Fatal(got)
	}
	check := func(want int) {
		t.Helper()
		var records, logs, requests int
		err := c.srv.DB.QueryRow("SELECT (SELECT count(*) FROM resources WHERE kind='project'),(SELECT count(*) FROM audit),(SELECT count(*) FROM requests)").Scan(&records, &logs, &requests)
		if err != nil || records != want || logs != want || requests != want {
			t.Fatal(records, logs, requests, err)
		}
	}
	check(0)
	if _, err = c.srv.DB.Exec("DROP TRIGGER test_audit_abort"); err != nil {
		t.Fatal(err)
	}
	if send() != 201 || send() != 201 {
		t.Fatal("retry")
	}
	check(1)
}

func TestConcurrentReleaseReplay(t *testing.T) {
	c := setup(t)
	c.auth(t)
	delivery.Register(c.srv.Mux, c.srv.Store)
	project := c.newWorkspaceProject(t, "project_test")
	path := "/v3/projects/" + project.ID + "/releases"
	const body = `{"name":"review","scene":"home","run_ids":["demo"],"top_k":2,"group_limit":2,"diversity":0,"format":"csv","filename":"demo"}`
	var results [8]*httptest.ResponseRecorder
	var group sync.WaitGroup
	for i := range results {
		group.Go(func() { results[i] = c.do("POST", path, body, "test_review_02") })
	}
	group.Wait()
	for _, rec := range results {
		if rec.Code != 201 || rec.Body.String() != results[0].Body.String() {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	if c.do("POST", path, "{}", "test_review_02").Code != 409 {
		t.Fatal("conflicting request body")
	}
	var n int
	if err := c.srv.DB.QueryRow("SELECT count(*) FROM resources WHERE kind='release'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
