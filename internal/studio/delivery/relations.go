package delivery

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
	"slices"
	"strconv"
	"strings"
	"time"
)

// tableSpec points at a sealed table or a sealed multi-table join. It contains
// no source cells, credentials, executable SQL, or user-selected file paths.
type tableSpec struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Snapshot  string `json:"snapshot_id"`
	Table     string `json:"table"`
	Reference string `json:"reference_id"`
	Dimension string `json:"dimension"`
	Field     string `json:"field"`
	Measure   string `json:"measure"`
	Minimum   int    `json:"minimum"`
	Limit     int    `json:"limit"`
}
type bucket struct {
	Name        string   `json:"name"`
	MissingName bool     `json:"missing_name"`
	N           int      `json:"n"`
	Missing     int      `json:"missing"`
	Value       *float64 `json:"value"`
	Baseline    *float64 `json:"baseline"`
}
type tally struct {
	bucket
	sum      float64
	min      float64
	max      float64
	distinct map[string]bool
}
type reportResult struct {
	ID             string    `json:"id"`
	Groups         []bucket  `json:"items"`
	Total          int       `json:"total"`
	ReferenceTotal int       `json:"reference_total"`
	Missing        int       `json:"missing"`
	Visible        int       `json:"visible"`
	Suppressed     int       `json:"suppressed"`
	Drift          *float64  `json:"drift"`
	At             time.Time `json:"as_of"`
}
type reportRun struct {
	ID     string    `json:"id"`
	Spec   tableSpec `json:"spec"`
	Digest string    `json:"digest"`
	At     time.Time `json:"as_of"`
}

func (s tableSpec) check() error {
	if strings.TrimSpace(s.Name) == "" || len(s.Name) > 120 || s.Snapshot == "" || s.Reference == s.Snapshot || s.Limit < 1 || s.Limit > 100 || s.Minimum < 1 || !slices.Contains([]string{"count", "mean", "sum", "min", "max", "distinct", "missing"}, s.Measure) {
		return bad("请核对报表名称、快照、聚合方式、最小分组样本和上限")
	}
	if s.Measure != "count" && s.Field == "" {
		return bad("请选择需要汇总的字段")
	}
	if s.Measure == "count" && s.Field != "" {
		return bad("计数不需要指标字段")
	}
	return nil
}
func (s tableSpec) roll(ctx context.Context, columns []string, rows [][]string) (map[string]*tally, int, error) {
	d := slices.Index(columns, s.Dimension)
	m := slices.Index(columns, s.Field)
	if s.Dimension != "" && d < 0 || s.Field != "" && m < 0 {
		return nil, 0, bad("字段在所选快照中不存在，请重新映射维度和指标")
	}
	groups := map[string]*tally{}
	missing := 0
	for i, row := range rows {
		if i%512 == 0 && ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		k := "全部"
		if d >= 0 {
			k = row[d]
		}
		a := groups[k]
		if a == nil {
			if len(k) > 256 || len(groups) >= 20000 {
				return nil, 0, bad("分组键过长或超过 20,000 个分组，请改用较低基数的维度")
			}
			a = &tally{bucket: bucket{Name: k, MissingName: k == ""}}
			if s.Measure == "distinct" {
				a.distinct = map[string]bool{}
			}
			groups[k] = a
		}
		a.N++
		if s.Measure == "count" {
			continue
		}
		value := strings.TrimSpace(row[m])
		if value == "" {
			a.Missing++
			missing++
			continue
		}
		if s.Measure == "missing" {
			continue
		}
		if s.Measure == "distinct" {
			a.distinct[row[m]] = true
			continue
		}
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || math.IsInf(a.sum+n, 0) {
			return nil, 0, bad("数值聚合遇到非数值或超出范围的记录，无法计算")
		}
		if a.N-a.Missing == 1 {
			a.min = n
			a.max = n
		}
		a.sum += n
		a.min = min(a.min, n)
		a.max = max(a.max, n)
	}
	for _, g := range groups {
		ok := g.N - g.Missing
		switch s.Measure {
		case "count":
			v := float64(g.N)
			g.Value = &v
		case "mean":
			if ok > 0 {
				v := g.sum / float64(ok)
				g.Value = &v
			}
		case "sum":
			if ok > 0 {
				g.Value = &g.sum
			}
		case "min":
			if ok > 0 {
				g.Value = &g.min
			}
		case "max":
			if ok > 0 {
				g.Value = &g.max
			}
		case "distinct":
			v := float64(len(g.distinct))
			g.Value = &v
		case "missing":
			v := float64(g.Missing) / float64(g.N)
			g.Value = &v
		}
		g.distinct = nil
	}
	return groups, missing, nil
}

func (s tableSpec) calculate(ctx context.Context, db *core.Store, p string) (reportResult, error) {
	var result reportResult
	if err := s.check(); err != nil {
		return result, err
	}
	load := func(id string) (map[string]*tally, int, int, error) {
		fields, rows, err := data.Relation(ctx, db, p, id, s.Table)
		if err != nil {
			return nil, 0, 0, bad("无法核实关联快照、表或读取权限，请在数据关联页面重新检查")
		}
		groups, missing, err := s.roll(ctx, fields, rows)
		return groups, len(rows), missing, err
	}
	groups, n, missing, err := load(s.Snapshot)
	if err != nil {
		return result, err
	}
	result.Total = n
	result.Missing = missing
	result.Groups = []bucket{}
	var ref map[string]*tally
	if s.Reference != "" {
		ref, result.ReferenceTotal, _, err = load(s.Reference)
		if err != nil {
			return result, err
		}
		if s.Dimension != "" && result.ReferenceTotal > 0 && n > 0 {
			// Total variation distance also counts categories seen in one split only.
			var drift float64
			keys := make([]string, 0, len(groups)+len(ref))
			for key := range groups {
				keys = append(keys, key)
			}
			for key := range ref {
				if groups[key] == nil {
					keys = append(keys, key)
				}
			}
			slices.Sort(keys)
			for _, key := range keys {
				var x, y float64
				if a := groups[key]; a != nil {
					x = float64(a.N) / float64(n)
				}
				if b := ref[key]; b != nil {
					y = float64(b.N) / float64(result.ReferenceTotal)
				}
				drift += math.Abs(x-y) / 2
			}
			result.Drift = &drift
		}
	}
	for key, a := range groups {
		if a.N < s.Minimum {
			result.Suppressed++
			continue
		}
		if b := ref[key]; b != nil && b.N >= s.Minimum {
			a.Baseline = b.Value
		}
		result.Groups = append(result.Groups, a.bucket)
	}
	slices.SortFunc(result.Groups, func(a, b bucket) int {
		if c := cmp.Compare(b.N, a.N); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	result.Visible = len(result.Groups)
	result.Groups = result.Groups[:min(s.Limit, len(result.Groups))]
	return result, nil
}

func registerReports(m *http.ServeMux, s *core.Store) {
	const root = "/v3/projects/{project_id}/"
	slots := make(chan struct{}, 2)
	m.HandleFunc("GET "+root+"relation-reports", func(w http.ResponseWriter, r *http.Request) {
		var items []tableSpec
		if err := s.List(r.Context(), r.PathValue("project_id"), "relation_report", &items); err != nil {
			respond(w, err)
			return
		}
		core.JSON(w, 200, map[string]any{"items": items})
	})
	action := func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			core.Error(w, 429, "REPORT_LIMIT", "本机报表并发已满，请稍后重试")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		p := r.PathValue("project_id")
		var run reportRun
		if r.Method == "GET" {
			if err := s.Get(ctx, p, "report_run", r.PathValue("id"), &run); err != nil {
				respond(w, err)
				return
			}
		} else if !core.Read(w, r, &run.Spec) {
			return
		}
		if strings.HasSuffix(r.URL.Path, "relation-reports") {
			if run.Spec.ID != "" {
				respond(w, bad("请以新版本保存报表"))
				return
			}
			if _, err := run.Spec.calculate(ctx, s, p); err != nil {
				respond(w, err)
				return
			}
			run.Spec.ID = core.ID("report")
			if err := s.Create(ctx, p, "relation_report", run.Spec.ID, run.Spec); err != nil {
				respond(w, err)
				return
			}
			core.JSON(w, 201, run.Spec)
			return
		}
		result, err := run.Spec.calculate(ctx, s, p)
		if err != nil {
			respond(w, err)
			return
		}
		sig := digest(result)
		if r.Method == "GET" {
			if run.Digest != sig {
				respond(w, conflict("授权数据或快照已改变，不能重新展示旧结果"))
				return
			}
		} else {
			run.ID = core.ID("report_run")
			run.Digest = sig
			run.At = time.Now().UTC()
			if err = s.Create(ctx, p, "report_run", run.ID, run); err != nil {
				respond(w, err)
				return
			}
		}
		result.ID = run.ID
		result.At = run.At
		core.JSON(w, 200, result)
	}
	m.HandleFunc("POST "+root+"relation-reports", action)
	m.HandleFunc("POST "+root+"report-runs", action)
	m.HandleFunc("GET "+root+"report-runs/{id}", action)
}
