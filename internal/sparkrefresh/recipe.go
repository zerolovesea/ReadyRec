package sparkrefresh

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
	_ "time/tzdata"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"readyrec/docs/reference"
	"readyrec/internal/dataset/history"
	"readyrec/internal/engine/course"
	"readyrec/internal/warehouse"
)

var (
	// ErrInput 表示本次业务窗口尚无完整、可复核的上游证据。
	ErrInput  = errors.New("本批五路历史输入、水位或预算未就绪，请核实后按原业务日重试")
	errRecipe = errors.New("请核对课程配方、业务日、授权期及 Spark 登记")
	errDrift  = errors.New("工作区授权、配方或输入发生变化，刷新停止")
)

type recipe struct {
	day, at, version         string
	prepare, plan, workspace object
	strategy                 warehouse.Strategy
	expires                  time.Time
	files, digests           map[string]string
	targets, items, events   int64
	catalog                  string
}

func count(v any) int64 {
	n, ok := v.(json.Number)
	x, err := n.Int64()
	if !ok || err != nil || x < 0 {
		return -1
	}
	return x
}

func instant(v any) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, text(v))
	return t
}

func (r *recipe) unchanged(ctx context.Context, now time.Time) error {
	if !r.expires.After(now) {
		return errDrift
	}
	for name, path := range r.files {
		d, err := warehouse.MetadataDigest(ctx, path)
		if err != nil || d != r.digests[name] {
			return errDrift
		}
	}
	return nil
}

// 只取部署节点的小型元数据。源数据 SHA、记录数、历史可见性及授权由服务端
// 注册时和封存时复验。定时器没有访问原始用户表、结果分片或控制库的需要。
func load(ctx context.Context, o Options, now time.Time) (*recipe, error) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return nil, errRecipe
	}
	if o.Day == "" {
		o.Day = now.In(zone).Format(time.DateOnly)
	}
	start, err := time.ParseInLocation(time.DateOnly, o.Day, zone)
	if err != nil || start.After(now) {
		return nil, errRecipe
	}
	r := &recipe{day: o.Day, digests: map[string]string{}, files: map[string]string{"config": o.Config, "profile": o.Profile}}
	if o.Task != "" {
		r.files["task"] = o.Task
	}
	for name, path := range r.files {
		d, err := warehouse.MetadataDigest(ctx, path)
		if err != nil {
			return nil, errRecipe
		}
		r.digests[name] = d
	}
	cmd, err := warehouse.OpenCommands(o.Config)
	cfg := cmd.Config
	if err != nil || !filepath.IsAbs(cfg.Root) || !cfg.Expires.After(now) {
		return nil, errRecipe
	}
	profile, err := warehouse.ReadObject(o.Profile)
	if err != nil || len(profile) != 8 || text(profile["name"]) == "" || text(profile["sink_id"]) == "" {
		return nil, errRecipe
	}
	r.prepare, r.plan = nested(profile["prepare"]), nested(profile["plan"])
	var prep history.Prepare
	if json.Unmarshal(canonical(r.prepare), &prep) != nil || prep.Validate() != nil {
		return nil, errRecipe
	}
	s, e := prep.Source, prep.Execution
	r.at = text(nested(r.prepare["source"])["as_of"])
	r.expires = s.Until
	if s.Evidence != "historical" || s.Domain != "course" || s.Entity != "subject" || s.Key != "subject" || s.Driver != "spark_sql" ||
		s.Days != 90 || !s.Until.After(now) || s.At.After(now) || s.At.In(zone).Format(time.DateOnly) != r.day ||
		s.Grant != cfg.Grant || s.Watermark != profile["input_ref"] || !idPattern.MatchString(s.Batch) ||
		e.Features != "spark" || e.Fit != "spark" || e.Score != "spark" || e.Budget != profile["budget_ref"] || e.Buckets < 1 {
		return nil, errRecipe
	}
	for name, ref := range map[string]string{
		"grant": cfg.Grant, "scope": cfg.FullScope, "feature": cfg.Feature, "budget": e.Budget, "plan": text(profile["plan_ref"]), "input": s.Watermark,
	} {
		if !idPattern.MatchString(ref) {
			return nil, errRecipe
		}
		path := filepath.Join(cfg.Root, ref)
		d, err := warehouse.MetadataDigest(ctx, path)
		if err != nil {
			return nil, ErrInput
		}
		r.files[name], r.digests[name] = path, d
	}
	grant, err := warehouse.ReadObject(r.files["grant"])
	expiry := instant(grant["valid_until"])
	if cfg.Expires.Before(expiry) {
		expiry = cfg.Expires
	}
	purpose := text(grant["purpose"])
	if err != nil || len(grant) != 3 || grant["domain"] != "course" || !expiry.Equal(r.expires) ||
		purpose != "public_replay" && (purpose != "recommendation" || !s.At.Equal(start)) {
		return nil, errRecipe
	}
	base, err := warehouse.ReadObject(r.files["plan"])
	if err != nil || len(base) != 7 || base["template"] != "course_home_v1" || base["domain"] != "course" ||
		base["training_cutoff"] != r.at || base["as_of"] != r.at || base["grant_ref"] != cfg.Grant ||
		base["scope_ref"] != cfg.FullScope || base["feature_ref"] != cfg.Feature {
		return nil, errRecipe
	}
	if err = r.checkInput(s.At, e.Buckets); err != nil {
		return nil, err
	}
	r.workspace = object{"name": profile["name"], "prepare": r.prepare, "plan": r.plan, "queue": cfg.Queue, "sink_id": profile["sink_id"], "business_date": r.day, "purpose": purpose}
	name, k := text(profile["name"]), 20
	if o.Task != "" {
		task, err := warehouse.ReadObject(o.Task)
		if err != nil || !validTask(task) {
			return nil, errRecipe
		}
		for _, key := range []string{"source", "features", "samples", "execution"} {
			if hash(task[key]) != hash(r.prepare[key]) {
				return nil, errRecipe
			}
		}
		output, schedule := nested(task["output"]), nested(task["schedule"])
		if task["scene"] != "home" || output["business_date"] != r.day || output["sink_id"] != profile["sink_id"] ||
			output["mode"] != "append" || output["by"] != "subject" ||
			schedule["zone"] != "Asia/Shanghai" || schedule["publish"] != "manual" {
			return nil, errRecipe
		}
		name, k = text(task["name"]), int(count(task["top_k"]))
		plan := nested(task["model_plan"])
		plan["dataset_id"] = r.plan["dataset_id"]
		r.plan = plan
	}
	var fit course.Fit
	fit.Kind, fit.Cutoff, fit.K = "production", s.At, k
	if json.Unmarshal(canonical(r.plan), &fit.Plan) != nil || !fit.Plan.Split.Complete.Equal(s.At) ||
		len(fit.Plan.Scenes) != 1 || fit.Validate(prep) != nil {
		return nil, errRecipe
	}
	r.strategy = deriveStrategy(fit)
	if !r.strategy.Valid() || !matchesPlan(nested(profile["plan"]), r.plan, r.strategy) {
		return nil, errRecipe
	}
	if err = r.unchanged(ctx, now); err != nil {
		return nil, err
	}
	// 模板按实际计算参数规范化。缩进、占位数据集编号和定时器选项不产生新作业。
	var evidence []string
	for _, name := range []string{"plan", "budget", "grant", "feature", "input", "scope"} {
		evidence = append(evidence, r.digests[name])
	}
	r.version = hash([]any{"spark-refresh-v1", s.Domain, name, r.day, r.workspace, r.plan, k, evidence})
	return r, nil
}

// matchesPlan 只允许工作台已开放的历史长度、召回路和预算变化。
// 变更训练目标、范围、时间切分或模型版本须先重新登记。
func matchesPlan(base, proposed object, strategy warehouse.Strategy) bool {
	var want object
	if json.Unmarshal(canonical(base), &want) != nil {
		return false
	}
	history := nested(want["history"])
	home := nested(nested(want["scenes"])["home"])
	routes, _ := home["recall"].([]any)
	if history == nil || len(routes) != 2 {
		return false
	}
	history["max_sessions"], history["max_items"] = strategy.MaxSessions, strategy.MaxItems
	home["pool_size"], home["max_per_group"], home["fallback_limit"] = strategy.PoolSize, strategy.MaxPerGroup, strategy.FallbackLimit
	switch strategy.Algorithm {
	case "hybrid":
		home["recall_limits"] = []int{strategy.CFLimit, strategy.ContentLimit}
	case "item_cf":
		home["recall"], home["recall_limits"] = routes[:1], []int{strategy.CFLimit}
	case "content":
		home["recall"], home["recall_limits"] = routes[1:], []int{strategy.ContentLimit}
	case "popular":
		home["recall"], home["recall_limits"] = []string{"popular"}, []int{strategy.FallbackLimit}
	}
	return hash(want) == hash(proposed)
}

func (r *recipe) checkInput(at time.Time, buckets int) error {
	input, err := warehouse.ReadObject(r.files["input"])
	if err != nil || len(input) != 5 {
		return ErrInput
	}
	scope, err := warehouse.ReadObject(r.files["scope"])
	if err != nil || len(scope) != 2 {
		return ErrInput
	}
	budget, err := warehouse.ReadObject(r.files["budget"])
	if err != nil || count(budget["max_buckets"]) < int64(buckets) || count(budget["max_popular_pairs"]) < 1 {
		return ErrInput
	}
	seen := map[string]bool{}
	for _, role := range []string{"subjects", "catalog", "interactions", "subject_history", "catalog_history"} {
		file := nested(input[role])
		ref, rows := text(file["ref"]), count(file["rows"])
		from := instant(file["from"])
		if len(file) != 6 || !idPattern.MatchString(ref) || seen[ref] || rows < 1 || rows > count(budget["max_rows"]) ||
			!hexDigest.MatchString(text(file["sha256"])) || from.IsZero() || from.After(at.AddDate(0, 0, -90)) ||
			!instant(file["complete_through"]).Equal(at) || !instant(file["received_at"]).Equal(at) {
			return ErrInput
		}
		// 缺片时不消耗当天幂等键。此处只查文件属性，内容仍由受信服务验证。
		info, err := os.Lstat(filepath.Join(filepath.Dir(r.files["input"]), ref))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return ErrInput
		}
		seen[ref] = true
		switch role {
		case "subjects":
			if file["sha256"] != scope["subjects_digest"] || rows != count(scope["rows"]) {
				return ErrInput
			}
			r.targets = rows
		case "catalog":
			r.catalog, r.items = text(file["sha256"]), rows
		case "interactions":
			r.events = rows
		}
	}
	return nil
}

// 解析公开模板只使用二进制内置的 Schema，不接受任务指向的校验来源。
func validTask(task object) bool {
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	const root = "https://readyrec.invalid/api/"
	for _, name := range []string{"model-plan.schema.json", "course-task.schema.json"} {
		data, err := reference.Assets.ReadFile("api/" + name)
		var doc object
		if err != nil || json.Unmarshal(data, &doc) != nil || c.AddResource(root+name, doc) != nil {
			return false
		}
	}
	schema, err := c.Compile(root + "course-task.schema.json")
	return err == nil && schema.Validate(task) == nil
}

func deriveStrategy(f course.Fit) warehouse.Strategy {
	scene := f.Plan.Scenes["home"]
	h := f.Plan.History
	s := warehouse.Strategy{TopK: f.K, MaxSessions: h.Sessions, MaxItems: h.Items, MaxPerGroup: scene.MaxGroup, PoolSize: scene.Pool, FallbackLimit: scene.FallbackLimit}
	if scene.Fallback != "popular" || len(scene.Recall) != len(scene.Limits) {
		return s
	}
	switch {
	case len(scene.Recall) == 2 && scene.Recall[0].Name == "item_cf" && scene.Recall[1].Name == "content":
		s.Algorithm, s.CFLimit, s.ContentLimit = "hybrid", scene.Limits[0], scene.Limits[1]
	case len(scene.Recall) == 1:
		s.Algorithm = scene.Recall[0].Name
		switch s.Algorithm {
		case "popular":
			if scene.Limits[0] != s.FallbackLimit {
				return warehouse.Strategy{}
			}
		case "item_cf":
			s.CFLimit = scene.Limits[0]
		case "content":
			s.ContentLimit = scene.Limits[0]
		}
	}
	return s
}
