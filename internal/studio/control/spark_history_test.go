package control

import (
	"strings"
	"testing"

	"readyrec/internal/studio/archive"
)

func TestSparkHistoryProjectScope(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	for _, p := range []string{"p_a", "p_b"} {
		if err := c.srv.Create(ctx, "", "project", p, Project{ID: p}); err != nil {
			t.Fatal(err)
		}
		entry := archive.SparkHistory{ID: "g_same", State: "published", Algorithm: "rank_lr", Rows: 100000, Name: p + "-model", Metrics: map[string]float64{"train/loss": .1}}
		if err := c.srv.Create(ctx, p, "spark_history", "g_same", entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.srv.Create(ctx, "p_a", "spark_graph", "g_raw", map[string]any{"receipt": "hidden"}); err != nil {
		t.Fatal(err)
	}
	c.auth(t)
	const base = "/v3/projects/p_a"
	if got := c.do("GET", base+"/history/spark_graph", "", ""); got.Code != 404 {
		t.Fatal("live history accessible", got.Code)
	}
	if got := c.do("GET", base+"/summary", "", ""); got.Code != 200 || !strings.Contains(got.Body.String(), `"spark_graph":1`) {
		t.Fatal(got.Body.String())
	}
	if got := c.do("GET", "/v3/projects/p_b/summary", "", ""); got.Code != 200 || strings.Contains(got.Body.String(), "spark_graph") {
		t.Fatal(got.Body.String())
	}
	c.srv.Store.HistoryOnly = true
	c.srv = New(c.srv.Store, c.srv.Host, nil, false, "")
	c.auth(t)
	got := c.do("GET", base+"/history/spark_graph", "", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), "p_a-model") || strings.Contains(got.Body.String(), "p_b-model") || strings.Contains(got.Body.String(), "hidden") {
		t.Fatal(got.Body.String())
	}
	if got := c.do("GET", base+"/summary", "", ""); got.Code != 200 || !strings.Contains(got.Body.String(), `"spark_graph":1`) {
		t.Fatal(got.Body.String())
	}
	for _, q := range []string{"/spark/graph", "/spark/graph/runs/g_same"} {
		if got := c.do("GET", base+q, "", ""); got.Code != 403 {
			t.Fatal(q, got.Code)
		}
	}
	if got := c.do("POST", base+"/spark/graph/runs", "{}", "intent_history"); got.Code != 403 {
		t.Fatal(got.Code)
	}
	if got := c.do("GET", base+"/history/spark_history", "", ""); got.Code != 404 {
		t.Fatal(got.Code)
	}
	if err := c.srv.Create(ctx, "p_a", "spark_history", "g_corrupt", map[string]any{"receipt": "hidden"}); err != nil {
		t.Fatal(err)
	}
	if got := c.do("GET", base+"/history/spark_graph", "", ""); got.Code != 503 || strings.Contains(got.Body.String(), "hidden") {
		t.Fatal(got.Body.String())
	}
}
