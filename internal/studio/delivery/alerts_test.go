package delivery

import (
	"fmt"
	"math"
	"net/http"
	"sync"
	"testing"
	"time"
)

func testRule() ruleSpec {
	return ruleSpec{Name: "首页点击", Owner: "算法组", Scene: "home", Metric: "ctr", Compare: "lt", Threshold: .5, Minimum: 2, Minutes: 5, Consecutive: 1, Cooldown: 30}
}
func TestAlertRefreshRealFeedbackAndAck(t *testing.T) {
	f := setup(t)
	x := f.publish()
	var d prediction
	f.call("POST", root+"/releases/"+x.ID+"/predict", map[string]any{"subject_ref": "001", "scene": "home", "top_k": 1}, 200, &d)
	var rule alertRule
	f.call("POST", root+"/alerts", testRule(), 201, &rule)
	var summary struct {
		Count int `json:"alert_rules"`
	}
	f.call("GET", root+"/reports", nil, 200, &summary)
	if summary.Count != 1 {
		t.Fatal(summary)
	}
	load := func(want string) alertRule {
		t.Helper()
		var result struct{ Items []alertRule }
		f.call("POST", root+"/alerts/evaluate", struct{}{}, 200, &result)
		if len(result.Items) != 1 || result.Items[0].State != want {
			t.Fatalf("expected %s got %+v", want, result)
		}
		return result.Items[0]
	}
	if initial := load("no_data"); initial.Readings[0].Value != nil || initial.open() != nil {
		t.Fatal("prediction used as impression")
	}
	e := observation{Action: "impression", ID: "e-0", Impression: "i-0", Request: d.ID, Position: 1, Item: "a", At: time.Now().UTC()}
	f.call("POST", root+"/feedback", e, 200, nil)
	if a := load("low_sample"); a.open() != nil {
		t.Fatal(a)
	}
	e.ID = "e-1"
	e.Impression = "i-1"
	f.call("POST", root+"/feedback", e, 200, nil)
	var wg sync.WaitGroup
	status := make(chan int, 5)
	for range cap(status) {
		wg.Add(1)
		go func() { defer wg.Done(); status <- f.request("POST", root+"/alerts/evaluate", struct{}{}).Code }()
	}
	wg.Wait()
	close(status)
	for code := range status {
		if code != 200 {
			t.Fatal(code)
		}
	}
	rule = load("firing")
	fire := rule.open()
	if fire == nil || len(rule.History) != 1 || fire.Evidence[0].Samples != 2 {
		t.Fatal(rule)
	}
	path := "/alerts/" + rule.ID
	ack := map[string]string{"incident_id": fire.ID, "note": "模型负责人正在核查曝光日志"}
	f.call("PUT", "/v3/projects/p_other"+path+"/ack", ack, 404, nil)
	f.call("PUT", root+path+"/ack", map[string]string{"incident_id": "stale", "note": "无效"}, 409, nil)
	f.call("PUT", root+path+"/ack", ack, 200, nil)
	f.call("PUT", root+path+"/ack", ack, 409, nil)
	// A handler restart must preserve the same open incident.
	f.mux = http.NewServeMux()
	f.app.register(f.mux)
	if a := load("firing"); a.open().ID != fire.ID || a.open().Acknowledged == nil || a.open().Note != ack["note"] {
		t.Fatal(a)
	}
	e.Action = "click"
	e.ID = "e-2"
	f.call("POST", root+"/feedback", e, 200, nil)
	a := load("normal")
	if a.open() != nil || a.QuietUntil == nil || a.History[0].Closed == nil || a.History[0].Reason != "recovered" || *a.History[0].Recovery.Value != .5 {
		t.Fatal(a)
	}
	e.Action = "impression"
	e.ID = "e-3"
	e.Impression = "i-3"
	f.call("POST", root+"/feedback", e, 200, nil)
	if a := load("quiet"); a.open() != nil || len(a.History) != 1 {
		t.Fatal(a)
	}
	var list struct{ Items []alertRule }
	f.call("GET", root+"/alerts", nil, 200, &list)
	if list.Items[0].History[0].Note != ack["note"] {
		t.Fatal(list)
	}
}
func TestRuleScopeAndPauseDoesNotClaimRecovery(t *testing.T) {
	f := setup(t)
	x := f.publish()
	spec := testRule()
	cases := []func(*ruleSpec){
		func(r *ruleSpec) { r.Minimum = 0 },
		func(r *ruleSpec) { r.Cooldown = -1 },
		func(r *ruleSpec) { r.Consecutive = 13 },
		func(r *ruleSpec) { r.Threshold = 1.1 },
		func(r *ruleSpec) { r.Scene = "missing" },
		func(r *ruleSpec) { r.Release = x.ID },
		func(r *ruleSpec) { r.Metric = "sql" },
		func(r *ruleSpec) { r.Owner = " " },
	}
	for i, mutate := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) { v := spec; mutate(&v); f.call("POST", root+"/alerts", v, 422, nil) })
	}
	f.call("POST", root+"/alerts", map[string]string{"destination": "https://example.org"}, 422, nil)
	spec.Release = x.ID
	spec.Scene = ""
	spec.Metric = "empty_rate"
	spec.Minimum = 1
	f.call("POST", root+"/alerts", spec, 201, nil)
	f.call("POST", root+"/releases/"+x.ID+"/predict", map[string]any{"subject_ref": "001", "scene": "home", "top_k": 1}, 200, nil)
	var list struct{ Items []alertRule }
	f.call("POST", root+"/alerts/evaluate", struct{}{}, 200, &list)
	a := list.Items[0]
	body := map[string]any{"enabled": false, "expected_changed_at": a.Changed}
	path := root + "/alerts/" + a.ID + "/status"
	f.call("PUT", path, body, 409, nil)
	body["incident_id"] = a.open().ID
	var paused alertRule
	f.call("PUT", path, body, 200, &paused)
	if paused.Enabled || paused.State != "disabled" || paused.History[0].Reason != "disabled" || paused.History[0].Recovery != nil {
		t.Fatal(paused)
	}
	body["enabled"] = true
	delete(body, "incident_id")
	f.call("PUT", path, body, 409, nil)
	body["expected_changed_at"] = paused.Changed
	var active alertRule
	f.call("PUT", path, body, 200, &active)
	if !active.Enabled || active.State != "waiting" || len(active.History) != 1 {
		t.Fatal(active)
	}
}
func TestAdjacentWindowsAndCooldownBoundaries(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	a := alertRule{ruleSpec: testRule(), Enabled: true}
	a.Consecutive = 2
	a.Minimum = 1
	evidenceAt := func(at time.Time) evidence {
		return evidence{scenes: map[string]string{"a": "home", "b": "other"}, exposures: []signal{
			{release: "a", at: at.Add(-5 * time.Minute)}, {release: "a", at: at}, {release: "b", at: at.Add(-7 * time.Minute)},
		}}
	}
	pair := func(at time.Time) evidence {
		v := evidenceAt(at)
		v.exposures = append(v.exposures, signal{release: "a", at: at.Add(-10 * time.Minute)})
		return v
	}
	for range 5 {
		a.evaluate(evidenceAt(now), now)
	}
	if a.State != "pending" || a.Streak != 1 || a.open() != nil {
		t.Fatalf("repeated refresh advanced windows: %+v", a)
	}
	a.evaluate(pair(now), now)
	if a.open() == nil || a.Streak != 2 || a.Readings[0].Samples != 1 || a.Readings[1].Samples != 1 {
		t.Fatal(a)
	}
	a.evaluate(evidence{}, now)
	if a.open() == nil || a.State != "no_data" {
		t.Fatal(a)
	}
	missing := pair(now)
	missing.exposures[0].clicked = true
	a.evaluate(missing, now)
	if a.open() != nil || a.QuietUntil == nil || *a.History[0].Evidence[0].Value != 0 {
		t.Fatal(a)
	}
	end := *a.QuietUntil
	a.evaluate(pair(end.Add(-1)), end.Add(-1))
	if a.State != "quiet" || len(a.History) != 1 {
		t.Fatal(a)
	}
	a.evaluate(pair(end), end)
	if a.State != "firing" || len(a.History) != 2 || a.History[0].ID == a.History[1].ID {
		t.Fatal(a)
	}
}
func TestLateConversionAttributionAndLatencyQuantiles(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	shown := now.Add(-time.Minute)
	req := []decision{}
	for i := range 100 {
		req = append(req, decision{Release: "a", Size: i % 2, LatencyUS: int64(i+1) * 1000, Issued: shown})
	}
	events := []event{
		{Release: "a", Impression: "m", Action: "click", At: shown.Add(time.Second)},
		{Release: "a", Impression: "m", Action: "click", At: shown.Add(time.Second * 2)},
		{Release: "a", Impression: "m", Action: "conversion", At: shown.Add(time.Second), Amount: 123},
		{Release: "a", Impression: "m", Action: "conversion", At: shown.Add(time.Second), Amount: 200},
		{Release: "a", Impression: "m", Action: "conversion", At: now.Add(time.Second), Amount: 211},
		{Release: "a", Impression: "m", Action: "impression", At: shown},
		{Release: "a", Impression: "m", Action: "impression", At: shown},
		{Release: "a", Impression: "n", Action: "impression", At: shown},
		{Release: "a", Impression: "n", Action: "conversion", At: shown.Add(-time.Second), Amount: 212},
	}
	in := observations([]release{{plan: validPlan(), ID: "a", Generation: 1}}, req, events, now)
	row := summarize([]release{{plan: validPlan(), ID: "a", Generation: 1}}, in)[0]
	if row.Impressions != 2 || row.Orders != 2 || row.Amount != 323 || row.Converted != 1 || *row.ConversionRate != .5 || *row.CTR != .5 || *row.EmptyRate != .5 || *row.Revenue != 1.615 {
		t.Fatalf("report totals differ from alert samples: %+v", row)
	}
	spec := testRule()
	for metric, want := range map[string]float64{"ctr": .5, "empty_rate": .5, "conversion_rate": .5, "revenue_per_impression": 1.615, "p95_ms": 95, "p99_ms": 99} {
		spec.Metric = metric
		v := spec.sample(in, now)[0]
		if v.Value == nil || math.Abs(*v.Value-want) > 1e-9 {
			t.Fatalf("%s expected %v got %+v", metric, want, v)
		}
	}
}
