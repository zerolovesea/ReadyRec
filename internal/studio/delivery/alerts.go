package delivery

import (
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"readyrec/internal/studio/core"
)

// Rule definitions are immutable. Every incident remains interpretable even
// after its rule is paused or superseded by another rule.
type ruleSpec struct {
	Name        string  `json:"name"`
	Owner       string  `json:"owner"`
	Scene       string  `json:"scene"`
	Release     string  `json:"release_id"`
	Metric      string  `json:"metric"`
	Compare     string  `json:"compare"`
	Threshold   float64 `json:"threshold"`
	Minimum     int     `json:"minimum"`
	Minutes     int     `json:"window_minutes"`
	Consecutive int     `json:"consecutive"`
	Cooldown    int     `json:"cooldown_minutes"`
}

func (v ruleSpec) valid(s *state) error {
	if strings.TrimSpace(v.Name) == "" || strings.TrimSpace(v.Owner) == "" || len(v.Name) > 180 || len(v.Owner) > 120 {
		return bad("填写规则名称和工作区内的负责人")
	}
	if v.Scene != "" && v.Release != "" || (v.Scene != "" || v.Release != "") && !slices.ContainsFunc(s.releases, func(x release) bool {
		return x.Generation > 0 && ((v.Scene != "" && v.Scene == x.Scene) || (v.Release != "" && v.Release == x.ID))
	}) {
		return bad("仅能监测本项目已发布的版本或场景")
	}
	if v.Minimum < 1 || v.Minimum > 1_000_000_000 || !slices.Contains([]int{1, 5, 15, 60, 1440}, v.Minutes) || v.Consecutive < 1 || v.Consecutive > 12 || v.Cooldown < 0 || v.Cooldown > 10080 {
		return bad("检查样本数、窗口长度、连续窗口数（1 至 12）和静默期（最多 7 天）")
	}
	if !slices.Contains([]string{"lt", "gt"}, v.Compare) || v.Threshold < 0 || v.Threshold > 1e9 || math.IsNaN(v.Threshold) {
		return bad("检查比较条件与非负阈值")
	}
	switch v.Metric {
	case "ctr", "conversion_rate", "empty_rate":
		if v.Threshold > 1 {
			return bad("比率阈值不能高于 100%")
		}
	case "p95_ms", "p99_ms", "revenue_per_impression":
	default:
		return bad("不支持此告警指标")
	}
	return nil
}

type reading struct {
	From    time.Time `json:"from"`
	Until   time.Time `json:"until"`
	Samples int       `json:"samples"`
	Value   *float64  `json:"value"`
	State   string    `json:"state"`
}
type incident struct {
	ID           string     `json:"id"`
	Opened       time.Time  `json:"opened_at"`
	Evidence     []reading  `json:"evidence"`
	Acknowledged *time.Time `json:"acknowledged_at,omitempty"`
	Note         string     `json:"note,omitempty"`
	Closed       *time.Time `json:"closed_at,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	Recovery     *reading   `json:"recovery,omitempty"`
}
type alertRule struct {
	ruleSpec
	ID         string     `json:"id"`
	Version    string     `json:"metric_version"`
	Enabled    bool       `json:"enabled"`
	Created    time.Time  `json:"created_at"`
	Changed    time.Time  `json:"changed_at"`
	Readings   []reading  `json:"readings"`
	State      string     `json:"state"`
	Streak     int        `json:"streak"`
	QuietUntil *time.Time `json:"quiet_until,omitempty"`
	History    []incident `json:"history"`
}
type signal struct {
	release                   string
	at                        time.Time
	clicked, converted, empty bool
	amount                    int64
	orders                    int
	latency                   int64
}
type evidence struct {
	scenes    map[string]string
	pending   map[string]int
	requests  []signal
	exposures []signal
}

// Match late feedback to its original exposure. Repeated clicks and multiple
// orders count as one converted/clicked exposure; order amounts remain additive.
// Exclude not-yet-observed events and anything outside the 24-hour attribution
// interval. Requests are not a substitute for impressions.
func observations(sources []release, requests []decision, events []event, now time.Time) evidence {
	in := evidence{scenes: map[string]string{}, pending: map[string]int{}}
	for _, x := range sources {
		if x.Generation > 0 {
			in.scenes[x.ID] = x.Scene
		}
	}
	for _, r := range requests {
		if r.Issued.Before(now) {
			in.requests = append(in.requests, signal{release: r.Release, at: r.Issued, empty: r.Size == 0, latency: r.LatencyUS})
		}
	}
	shown := map[string]*signal{}
	for _, e := range events {
		if e.Action != "impression" || !e.At.Before(now) {
			continue
		}
		v := shown[e.Impression]
		if v == nil || e.At.Before(v.at) {
			shown[e.Impression] = &signal{release: e.Release, at: e.At}
		}
	}
	for _, e := range events {
		v := shown[e.Impression]
		if v == nil && e.At.Before(now) {
			in.pending[e.Release]++
		}
		if v == nil || e.Release != v.release || !e.At.Before(now) || e.At.Before(v.at) || !e.At.Before(v.at.Add(24*time.Hour)) {
			continue
		}
		switch e.Action {
		case "click":
			v.clicked = true
		case "conversion":
			v.converted = true
			v.orders++
			v.amount += e.Amount
		}
	}
	for _, v := range shown {
		in.exposures = append(in.exposures, *v)
	}
	return in
}

func (v ruleSpec) sample(in evidence, now time.Time) []reading {
	// Adjacent half-open windows end at the evaluation instant. Repeated
	// refreshes do not advance a counter: every window needs distinct evidence.
	width := time.Duration(v.Minutes) * time.Minute
	out := make([]reading, v.Consecutive)
	delay := make([][]int64, v.Consecutive)
	total := make([]float64, v.Consecutive)
	for i := range out {
		end := now.Add(-time.Duration(i) * width)
		out[i] = reading{From: end.Add(-width), Until: end}
	}
	rows := in.exposures
	if v.Metric == "p95_ms" || v.Metric == "p99_ms" || v.Metric == "empty_rate" {
		rows = in.requests
	}
	for _, r := range rows {
		scene, ok := in.scenes[r.release]
		if !ok || (v.Release != "" && v.Release != r.release) || (v.Scene != "" && v.Scene != scene) || !r.at.Before(now) || r.at.Before(out[len(out)-1].From) {
			continue
		}
		i := int((now.Sub(r.at) - 1) / width)
		out[i].Samples++
		switch v.Metric {
		case "p95_ms", "p99_ms":
			delay[i] = append(delay[i], r.latency)
		case "revenue_per_impression":
			total[i] += float64(r.amount)
		default:
			if v.Metric == "ctr" && r.clicked || v.Metric == "conversion_rate" && r.converted || v.Metric == "empty_rate" && r.empty {
				total[i]++
			}
		}
	}
	for i := range out {
		p := &out[i]
		if p.Samples == 0 {
			p.State = "no_data"
			continue
		}
		value := total[i] / float64(p.Samples)
		if v.Metric == "revenue_per_impression" {
			value /= 100
		}
		if len(delay[i]) != 0 {
			slices.Sort(delay[i])
			q := 0.95
			if v.Metric == "p99_ms" {
				q = .99
			}
			value = float64(delay[i][int(math.Ceil(q*float64(p.Samples)))-1]) / 1000
		}
		p.Value = &value
		switch {
		case p.Samples < v.Minimum:
			p.State = "low_sample"
		case v.Compare == "lt" && value < v.Threshold || v.Compare == "gt" && value > v.Threshold:
			p.State = "breach"
		default:
			p.State = "normal"
		}
	}
	return out
}
func (a *alertRule) open() *incident {
	if len(a.History) > 0 && a.History[0].Closed == nil {
		return &a.History[0]
	}
	return nil
}
func (a *alertRule) evaluate(in evidence, now time.Time) {
	if !a.Enabled {
		return
	}
	a.Readings = a.sample(in, now)
	a.Streak = 0
	for _, b := range a.Readings {
		if b.State != "breach" {
			break
		}
		a.Streak++
	}
	latest := a.Readings[0]
	a.State = latest.State
	if a.QuietUntil != nil && !now.Before(*a.QuietUntil) {
		a.QuietUntil = nil
	}
	if current := a.open(); current != nil {
		// No evidence is not a recovery. Keep the incident and its original
		// acknowledgement on missing or low-volume traffic.
		if latest.State == "normal" {
			current.Closed = &now
			current.Reason = "recovered"
			current.Recovery = &latest
			if a.Cooldown > 0 {
				end := now.Add(time.Duration(a.Cooldown) * time.Minute)
				a.QuietUntil = &end
			}
		} else if latest.State == "breach" {
			a.State = "firing"
		}
		return
	}
	if a.Streak == 0 {
		return
	}
	if a.Streak < a.Consecutive {
		a.State = "pending"
		return
	}
	if a.QuietUntil != nil {
		a.State = "quiet"
		return
	}
	a.State = "firing"
	a.History = append([]incident{{ID: core.ID("incident"), Opened: now, Evidence: a.Readings}}, a.History...)
}

func alertList(s *state, w http.ResponseWriter, r *http.Request) error {
	var rules []alertRule
	if err := s.store.List(s.ctx, s.project, "alert_rule", &rules); err != nil {
		return err
	}
	now := time.Now().UTC()
	if r.Method == "POST" {
		if !core.Read(w, r, &struct{}{}) {
			return nil
		}
		if err := s.evaluateAlerts(rules, now); err != nil {
			return err
		}
	}
	var monitor map[string]any
	_ = s.store.Get(s.ctx, s.project, "alert_monitor", "last", &monitor)
	core.JSON(w, 200, map[string]any{"items": rules, "as_of": now, "background": monitor})
	return nil
}
func addAlert(s *state, w http.ResponseWriter, r *http.Request) error {
	var spec ruleSpec
	if !core.Read(w, r, &spec) {
		return nil
	}
	if err := spec.valid(s); err != nil {
		return err
	}
	now := time.Now().UTC()
	a := alertRule{ruleSpec: spec, ID: core.ID("alert"), Version: "delivery.v1", Enabled: true, Created: now, Changed: now, State: "waiting", History: []incident{}, Readings: []reading{}}
	if err := s.store.SaveResult(s.ctx, s.project, "alert_rule", a.ID, a, 201); err != nil {
		return err
	}
	core.JSON(w, 201, a)
	return nil
}
func updateAlert(s *state, w http.ResponseWriter, r *http.Request) error {
	var a alertRule
	if err := s.store.Get(s.ctx, s.project, "alert_rule", r.PathValue("id"), &a); err != nil {
		return err
	}
	now := time.Now().UTC()
	if strings.HasSuffix(r.URL.Path, "/ack") {
		var req struct {
			ID   string `json:"incident_id"`
			Note string `json:"note"`
		}
		if !core.Read(w, r, &req) {
			return nil
		}
		if strings.TrimSpace(req.Note) == "" || len(req.Note) > 1200 {
			return bad("请填写处置记录，最多 400 个汉字")
		}
		current := a.open()
		if current == nil || current.ID != req.ID || current.Acknowledged != nil {
			return conflict("本次事件已恢复、已确认或事件号不一致，请刷新后核对")
		}
		current.Acknowledged = &now
		current.Note = req.Note
	} else {
		var req struct {
			Enabled  *bool     `json:"enabled"`
			Expected time.Time `json:"expected_changed_at"`
			Incident string    `json:"incident_id"`
		}
		if !core.Read(w, r, &req) {
			return nil
		}
		current := a.open()
		if req.Enabled == nil || *req.Enabled == a.Enabled || !req.Expected.Equal(a.Changed) || (current != nil && current.ID != req.Incident) || (current == nil && req.Incident != "") {
			return conflict("请核对最新的规则和活跃事件")
		}
		a.Enabled = *req.Enabled
		a.State = "waiting"
		if !a.Enabled {
			a.State = "disabled"
			if current != nil {
				current.Closed = &now
				current.Reason = "disabled"
			}
		}
		a.Changed = now
		a.Streak = 0
		a.Readings = []reading{}
	}
	if err := s.store.SaveResult(s.ctx, s.project, "alert_rule", a.ID, a, 200); err != nil {
		return err
	}
	core.JSON(w, 200, a)
	return nil
}

func (s *state) evaluateAlerts(rules []alertRule, now time.Time) error {
	var reqs []decision
	var events []event
	if err := s.store.List(s.ctx, s.project, "decision", &reqs); err != nil {
		return err
	}
	if err := s.store.List(s.ctx, s.project, "feedback", &events); err != nil {
		return err
	}
	in := observations(s.releases, reqs, events, now)
	for i := range rules {
		a := &rules[i]
		if !a.Enabled {
			continue
		}
		a.evaluate(in, now)
		if err := s.store.Put(s.ctx, s.project, "alert_rule", a.ID, a); err != nil {
			return err
		}
	}
	return nil
}
