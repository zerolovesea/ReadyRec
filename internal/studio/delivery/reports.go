package delivery

import (
	"database/sql"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"readyrec/internal/studio/core"
)

type observation struct {
	ID         string    `json:"event_id"`
	Action     string    `json:"action"`
	Request    string    `json:"request_id"`
	Delivery   string    `json:"delivery_id"`
	Impression string    `json:"impression_id"`
	Item       string    `json:"item_id"`
	Position   int       `json:"position"`
	At         time.Time `json:"event_time"`
	Subject    string    `json:"query_key"`
	Order      string    `json:"order_id"`
	Amount     int64     `json:"amount_cents"`
}
type event struct {
	ID         string    `json:"id"`
	Release    string    `json:"release_id"`
	Impression string    `json:"impression"`
	Signature  string    `json:"signature"`
	Action     string    `json:"action"`
	Order      string    `json:"order,omitempty"`
	Amount     int64     `json:"amount_cents,omitempty"`
	At         time.Time `json:"at"`
}
type reportConfig struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Dimension string   `json:"dimension"`
	Scene     string   `json:"scene"`
	Metrics   []string `json:"metrics"`
	Interval  int      `json:"interval"`
	Minimum   int      `json:"minimum"`
	CTRFloor  float64  `json:"ctr_floor"`
}

func feedback(s *state, w http.ResponseWriter, r *http.Request) error {
	var o observation
	if !core.Read(w, r, &o) {
		return nil
	}
	endpoint := r.PathValue("endpoint") != ""
	if o.At.IsZero() && !endpoint {
		o.At = time.Now().UTC()
	}
	if strings.TrimSpace(o.ID) == "" || len(o.ID) > 160 || strings.TrimSpace(o.Impression) == "" || len(o.Impression) > 160 || o.Position < 1 || o.Position > 100 || !slices.Contains([]string{"impression", "click", "conversion"}, o.Action) || o.At.IsZero() || o.At.After(time.Now().UTC().Add(time.Minute)) || (o.Request == "") == (o.Delivery == "") {
		return bad("请填写事件号、展示号、动作、决策或交付号与实际位置")
	}
	if (o.Action == "conversion" && (strings.TrimSpace(o.Order) == "" || o.Amount < 0 || o.Amount > 1_000_000_000_000)) || (o.Action != "conversion" && (o.Order != "" || o.Amount != 0)) {
		return bad("成交事件须提供订单号和有效的人民币分金额")
	}
	var id, subject string
	var generation, limit int
	var issued time.Time
	if o.Delivery != "" {
		if endpoint {
			return bad("接口凭据不能上报文件交付反馈")
		}
		var d receipt
		if err := s.store.Get(s.ctx, s.project, "delivery", o.Delivery, &d); err != nil {
			return err
		}
		id, subject, generation, issued, limit = d.Release, hash([]byte(o.Subject)), d.Generation, d.Created, 100
		if s.receiptState(d).State != "committed" {
			return unavailable()
		}
	} else {
		var d decision
		if err := s.store.Get(s.ctx, s.project, "decision", o.Request, &d); err != nil {
			return err
		}
		if d.Client != client(r) || endpoint && d.Release != r.PathValue("id") {
			return sql.ErrNoRows
		}
		id, subject, generation, issued, limit = d.Release, d.SubjectHash, d.Generation, d.Issued, d.Size
	}
	x, err := s.find(id)
	if err != nil {
		return err
	}
	if x.State != "active" || x.Generation != generation || o.Position > limit || o.At.Before(issued.Add(-time.Second)) || o.At.After(x.Until) {
		return bad("请核对反馈时间、位置与当前发布代次")
	}
	data, err := s.loadData(x, false)
	if err != nil {
		return err
	}
	var hit bool
	for k, items := range data {
		if hash([]byte(k)) == subject {
			hit = o.Position <= len(items) && items[o.Position-1].Item == o.Item
			break
		}
	}
	if !hit {
		return bad("反馈物品或展示位置与实际决策不一致")
	}
	e := event{ID: digest([]string{client(r), o.ID}), Release: id, Impression: digest([]string{client(r), o.Impression}), Signature: digest([]any{o.Request, o.Delivery, subject, o.Position, o.Item}), Action: o.Action, At: o.At, Amount: o.Amount}
	if o.Order != "" {
		e.Order = digest([]string{client(r), o.Order})
	}
	var events []event
	if err = s.store.List(s.ctx, s.project, "feedback", &events); err != nil {
		return err
	}
	exposed := false
	for _, prev := range events {
		if prev.ID == e.ID {
			if prev.Signature != e.Signature || prev.Impression != e.Impression || prev.Action != e.Action || prev.Amount != e.Amount || prev.Order != e.Order {
				return conflict("该事件号已绑定其他内容")
			}
			core.JSON(w, 200, map[string]string{"state": "duplicate"})
			return nil
		}
		if e.Order != "" && e.Order == prev.Order {
			return conflict("订单号已登记")
		}
		if prev.Impression == e.Impression {
			if prev.Signature != e.Signature {
				return conflict("展示号已绑定其他决策、主体或物品")
			}
			exposed = exposed || prev.Action == "impression"
		}
	}
	if err = s.store.Create(s.ctx, s.project, "feedback", e.ID, e); err != nil {
		return err
	}
	status := "accepted"
	if !exposed && o.Action != "impression" {
		status = "pending"
	}
	core.JSON(w, 200, map[string]string{"state": status})
	return nil
}

type summary struct {
	ID             string   `json:"release_id"`
	Name           string   `json:"name"`
	Scene          string   `json:"scene"`
	State          string   `json:"state"`
	Generation     int      `json:"generation"`
	Requests       int      `json:"requests"`
	Empty          int      `json:"empty"`
	P95            float64  `json:"p95_ms"`
	P99            float64  `json:"p99_ms"`
	Subjects       int      `json:"subjects"`
	Rows           int      `json:"rows"`
	Impressions    int      `json:"impressions"`
	Clicked        int      `json:"clicked"`
	Pending        int      `json:"pending"`
	Orders         int      `json:"orders"`
	Amount         int64    `json:"amount_cents"`
	CTR            *float64 `json:"ctr"`
	Converted      int      `json:"converted"`
	ConversionRate *float64 `json:"conversion_rate"`
	Revenue        *float64 `json:"revenue_per_impression"`
	EmptyRate      *float64 `json:"empty_rate"`
}

func summarize(sources []release, in evidence) []summary {
	idx := map[string]int{}
	var out = []summary{}
	for _, x := range sources {
		if x.Generation == 0 {
			continue
		}
		idx[x.ID] = len(out)
		out = append(out, summary{ID: x.ID, Name: x.Name, Scene: x.Scene, State: x.State, Generation: x.Generation, Subjects: x.Subjects, Rows: x.Rows})
	}
	times := map[string][]int64{}
	for _, d := range in.requests {
		if j, ok := idx[d.release]; ok {
			out[j].Requests++
			if d.empty {
				out[j].Empty++
			}
			times[d.release] = append(times[d.release], d.latency)
		}
	}
	for _, e := range in.exposures {
		if j, ok := idx[e.release]; ok {
			out[j].Impressions++
			if e.clicked {
				out[j].Clicked++
			}
			if e.converted {
				out[j].Converted++
			}
			out[j].Orders += e.orders
			out[j].Amount += e.amount
		}
	}
	for i := range out {
		a := &out[i]
		a.Pending = in.pending[a.ID]
		if a.Impressions > 0 {
			v := float64(a.Clicked) / float64(a.Impressions)
			a.CTR = &v
			c := float64(a.Converted) / float64(a.Impressions)
			a.ConversionRate = &c
			rev := float64(a.Amount) / float64(a.Impressions) / 100
			a.Revenue = &rev
		}
		samples := times[a.ID]
		if len(samples) > 0 {
			empty := float64(a.Empty) / float64(a.Requests)
			a.EmptyRate = &empty
			slices.Sort(samples)
			quantile := func(q float64) float64 { return float64(samples[int(math.Ceil(q*float64(len(samples))))-1]) / 1000 }
			a.P95 = quantile(.95)
			a.P99 = quantile(.99)
		}
	}
	return out
}
func reports(s *state, w http.ResponseWriter, r *http.Request) error {
	var requests []decision
	var events []event
	var layouts []reportConfig
	if err := s.store.List(s.ctx, s.project, "decision", &requests); err != nil {
		return err
	}
	if err := s.store.List(s.ctx, s.project, "feedback", &events); err != nil {
		return err
	}
	if err := s.store.List(s.ctx, s.project, "report", &layouts); err != nil {
		return err
	}
	var alerts int
	if err := s.store.DB.QueryRowContext(s.ctx, "SELECT COUNT(*) FROM resources WHERE project=? AND kind='alert_rule'", s.project).Scan(&alerts); err != nil {
		return err
	}
	now := time.Now().UTC()
	in := observations(s.releases, requests, events, now)
	var watermark *time.Time
	for _, e := range events {
		if e.At.Before(now) && (watermark == nil || e.At.After(*watermark)) {
			watermark = &e.At
		}
	}
	core.JSON(w, 200, map[string]any{"items": summarize(s.releases, in), "layouts": layouts, "alert_rules": alerts, "as_of": now, "last_event_at": watermark})
	return nil
}
func saveReport(s *state, w http.ResponseWriter, r *http.Request) error {
	var v reportConfig
	if !core.Read(w, r, &v) {
		return nil
	}
	if strings.TrimSpace(v.Name) == "" || len(v.Name) > 120 || !slices.Contains([]string{"scene", "release"}, v.Dimension) || len(v.Metrics) == 0 || len(v.Metrics) > 16 || v.Scene != "" && !sceneID.MatchString(v.Scene) || v.CTRFloor < 0 || v.CTRFloor > 1 || v.Minimum < 1 || !slices.Contains([]int{0, 5, 30, 60}, v.Interval) {
		return bad("请检查报表名称、维度、刷新周期、最少样本数和 CTR 阈值")
	}
	fields := []string{"subjects", "rows", "requests", "empty", "p95_ms", "p99_ms", "impressions", "clicked", "ctr", "pending", "orders", "amount_cents", "converted", "conversion_rate", "revenue_per_impression", "empty_rate"}
	for i, m := range v.Metrics {
		if !slices.Contains(fields, m) || slices.Contains(v.Metrics[:i], m) || v.Dimension == "scene" && (m == "p95_ms" || m == "p99_ms") {
			return bad("请选择不重复的有效指标。延迟分位数仅支持按版本查看")
		}
	}
	if v.ID == "" {
		v.ID = core.ID("report")
	} else {
		var old reportConfig
		if err := s.store.Get(s.ctx, s.project, "report", v.ID, &old); errors.Is(err, sql.ErrNoRows) {
			return conflict("报表已移除")
		} else if err != nil {
			return err
		}
	}
	if err := s.store.SaveWithResponse(s.ctx, s.project, "report", v.ID, v, true, 201, v); err != nil {
		return err
	}
	core.JSON(w, 201, v)
	return nil
}
