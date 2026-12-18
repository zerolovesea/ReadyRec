package sparkrefresh

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"readyrec/internal/warehouse"
)

// Options 来自受信定时器。Token 仅取自运行环境，不写进任务或输出。
type Options struct {
	Addr, Token, Config, Profile, Task, Day, Until string
}

// Summary 只允许续跑和提请人工审核所需的字段进入日志。
type Summary struct {
	Day       string `json:"day"`
	Stage     string `json:"stage"`
	Status    string `json:"status"`
	Dataset   string `json:"dataset_id"`
	Model     string `json:"model_id,omitempty"`
	Approval  string `json:"approval,omitempty"`
	Build     string `json:"build_id,omitempty"`
	Processed int64  `json:"processed,omitempty"`
	Rows      int64  `json:"rows,omitempty"`
}

// Run 只执行一次指定业务日的全量操作。审批与发布由人工进行。
func Run(ctx context.Context, o Options) (Summary, error) {
	c, err := local(o.Addr, o.Token)
	if err != nil {
		return Summary{}, err
	}
	defer c.h.CloseIdleConnections()
	return c.run(ctx, o, time.Now)
}

func (c client) run(ctx context.Context, o Options, now func() time.Time) (Summary, error) {
	var out Summary
	if o.Until != "prepare" && o.Until != "fit" && o.Until != "predict" {
		return out, errors.New("刷新阶段只能选择 prepare、fit 或 predict")
	}
	r, err := load(ctx, o, now())
	if err != nil {
		return out, err
	}
	c.beforePost = func(ctx context.Context) error { return r.unchanged(ctx, now()) }
	workspace := func() (object, error) {
		w, err := c.request(ctx, "workspace", "", nil)
		if err != nil {
			return nil, err
		}
		live := nested(w["live"])
		if hash(w["spark"]) != hash(r.workspace) || live == nil || live["projection_invalidated"] == true {
			return nil, errDrift
		}
		return w, nil
	}
	submit := func(stage string, route route, body object, inputs ...any) (object, error) {
		if _, err := workspace(); err != nil {
			return nil, err
		}
		key := hash([]any{r.version, stage, body, inputs})
		result, err := c.job(ctx, route, key, body)
		if err != nil {
			return nil, err
		}
		return result, r.unchanged(ctx, now())
	}
	ds, err := submit("prepare", dataRoute, r.prepare)
	if err != nil {
		return out, err
	}
	counts := nested(ds["counts"])
	if hash(ds["source"]) != hash(r.prepare["source"]) || !hexDigest.MatchString(text(ds["digest"])) ||
		ds["feature_digest"] != r.digests["feature"] || count(counts["targets"]) != r.targets || count(counts["features.user"]) != r.targets ||
		count(counts["features.item"]) != r.items || count(counts["facts"]) < 0 || count(counts["facts"]) > r.events ||
		count(counts["exclusions"]) < 0 || count(counts["exclusions"]) > count(counts["facts"]) {
		return out, errResponse
	}
	out = Summary{Day: r.day, Status: "ready", Stage: "prepare", Dataset: text(ds["dataset_id"])}
	if o.Until == "prepare" {
		return out, nil
	}
	plan := maps.Clone(r.plan)
	plan["dataset_id"] = out.Dataset
	fit := object{"kind": "production", "plan": plan, "training_cutoff": r.at, "evaluation_k": r.strategy.TopK}
	m, err := submit("fit", modelRoute, fit, ds["digest"])
	if err != nil {
		return out, err
	}
	out.Stage, out.Model, out.Approval = "fit", text(m["model_id"]), text(m["approval"])
	if !r.model(m, out) {
		return out, errResponse
	}
	switch out.Approval {
	case "pending":
		out.Status = "awaiting_approval"
		return out, nil
	case "approved":
	default:
		return out, errors.New("当天模型审批已失效，不能继续批推")
	}
	if o.Until == "fit" {
		return out, nil
	}
	// 只能沿用本次幂等拟合返回的模型。前后复核审批和封存摘要，
	// 不以更新的模型、工作区列表或旧的客户端状态替换它。
	check := func() error {
		got, err := c.request(ctx, "models/"+out.Model, "", nil)
		if err != nil {
			return err
		}
		if !r.model(got, out) || got["digest"] != m["digest"] || got["training_digest"] != m["training_digest"] || got["approval"] != "approved" {
			return errors.New("模型审批或封存证据变化，不能继续批推")
		}
		return nil
	}
	if err = check(); err != nil {
		return out, err
	}
	predict := object{"dataset_id": out.Dataset, "model_id": out.Model, "as_of": r.at, "scenes": []string{"home"}, "top_k": r.strategy.TopK}
	b, err := submit("predict", buildRoute, predict, ds["digest"], m["digest"], m["training_digest"])
	if err != nil {
		return out, err
	}
	if err = check(); err != nil {
		return out, err
	}
	out.Build = text(b["build_id"])
	if !r.build(b, &out) {
		return out, errResponse
	}
	w, err := workspace()
	if err != nil {
		return out, err
	}
	live := nested(w["live"])
	if w["publishable_id"] != out.Build && (live["active_id"] != out.Build || live["catalog_id"] != out.Build) {
		return out, errors.New("名单已失效、被替代或已退役，请在工作区核验")
	}
	out.Stage = "predict"
	return out, r.unchanged(ctx, now())
}

func (r *recipe) model(job object, out Summary) bool {
	return job["status"] == "ready" && job["kind"] == "production" && job["model_id"] == out.Model && job["dataset_id"] == out.Dataset &&
		job["training_cutoff"] == r.at && job["feature_digest"] == r.digests["feature"] && sameStrategy(job, r.strategy) &&
		hexDigest.MatchString(text(job["digest"])) && hexDigest.MatchString(text(job["training_digest"]))
}

func sameStrategy(job object, want warehouse.Strategy) bool {
	var got warehouse.Strategy
	return json.Unmarshal(canonical(job["strategy"]), &got) == nil && got == want
}

func (r *recipe) build(job object, out *Summary) bool {
	rows, ok := job["coverage"].([]any)
	if !ok || len(rows) != 1 || !sameStrategy(job, r.strategy) || job["model_id"] != out.Model || job["dataset_id"] != out.Dataset ||
		job["catalog_complete"] != true || job["catalog_digest"] != r.catalog {
		return false
	}
	c := nested(rows[0])
	n, full, empty, short, cold, total := count(c["processed"]), count(c["nonempty"]), count(c["empty"]), count(c["short"]), count(c["cold"]), count(c["rows"])
	k := int64(r.strategy.TopK)
	if c["scene"] != "home" || n != r.targets || full < 0 || full > n || empty != n-full || short < 0 || short > full || cold < 0 || cold > n ||
		n > 2147483647 || total < (full-short)*k+short || total > full*k-short {
		return false
	}
	out.Processed, out.Rows = n, total
	return true
}
