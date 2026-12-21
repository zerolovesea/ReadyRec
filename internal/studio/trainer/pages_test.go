package trainer

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestRunPages(t *testing.T) {
	s, mux := setup(t)
	insert := func(p, id string) {
		t.Helper()
		run := Run{ID: id, Logs: []string{"training log"}, Metrics: map[string][]float64{"train/loss": {1, 0.5}, "test/loss": {0.6}}, Cohort: "a"}
		if err := s.Create(t.Context(), p, "run", id, run); err != nil {
			t.Fatal(err)
		}
	}
	insert("p", "a")
	insert("p", "c")
	insert("p", "b")
	insert("other", "d")
	if _, err := s.DB.Exec("UPDATE resources SET created_us=1 WHERE kind='run'"); err != nil {
		t.Fatal(err)
	}
	get := func(query string, code int) ([]Run, string) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/v3/projects/p/runs?"+query, nil))
		if w.Code != code {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body)
		}
		var page struct {
			Items []Run
			Next  string `json:"next_cursor"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page.Items, page.Next
	}
	items, next := get("limit=2", 200)
	if len(items) != 2 || items[0].ID != "c" || next != "b" || len(items[0].Logs) != 0 || len(items[0].Metrics) != 1 {
		t.Fatal(items, next)
	}
	insert("p", "e")
	items, next = get("cursor="+next, 200)
	if len(items) != 1 || items[0].ID != "a" || next != "" {
		t.Fatal(items, next)
	}
	items, _ = get("ids=a,c", 200)
	if len(items) != 2 || len(items[0].Metrics["train/loss"]) != 2 || len(items[0].Logs) != 0 {
		t.Fatal(items)
	}
	for _, q := range []string{"limit=0", "limit=201", "limit=abc", "cursor=d", "ids=d", "ids=a&limit=1"} {
		get(q, 400)
	}
}
