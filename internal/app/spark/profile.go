package spark

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"time"
	"unicode/utf8"

	"readyrec/internal/dataset/history"
	"readyrec/internal/engine/course"
	"readyrec/internal/warehouse"
)

// Profile 对外只展示模板、用途、日期及逻辑目标，输入文件和审核账号留在提交节点。
type Profile struct {
	Name      string          `json:"name"`
	Prepare   json.RawMessage `json:"prepare"`
	Plan      json.RawMessage `json:"plan"`
	InputRef  string          `json:"input_ref"`
	BudgetRef string          `json:"budget_ref"`
	PlanRef   string          `json:"plan_ref"`
	SinkID    string          `json:"sink_id"`
	Reviewer  string          `json:"reviewer"`
	Purpose   string          `json:"-"`
	Date      string          `json:"-"`
	At        string          `json:"-"`
	Buckets   int             `json:"-"`
}

var invalidProfile = errors.New("INVALID_SPARK_PROFILE")
var profileID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// courseTemplate 只排除按批次变化的字段。其余字段按 warehouse-task.json 的
// {prepare:{source,features,samples,execution},plan:model_plan} 排序后计算摘要。
func courseTemplate(prepare, plan map[string]any) bool {
	source, _ := prepare["source"].(map[string]any)
	execution, _ := prepare["execution"].(map[string]any)
	for _, key := range []string{"as_of", "valid_until", "batch_id", "grant_ref", "watermark_ref"} {
		delete(source, key)
	}
	delete(execution, "budget_ref")
	delete(execution, "buckets")
	delete(plan, "dataset_id")
	delete(plan, "split")
	raw, err := json.Marshal(map[string]any{"prepare": prepare, "plan": plan})
	return err == nil && fmt.Sprintf("%x", sha256.Sum256(raw)) == "81bdee84438ca66295a435fc1b41823b353c3d5cb177925a8732948cb6a9d040"
}

func loadProfile(config, profile string) (warehouse.Config, Profile, error) {
	cmd, err := warehouse.OpenCommands(config)
	if err != nil {
		return warehouse.Config{}, Profile{}, err
	}
	cfg := cmd.Config
	doc, err := warehouse.ReadObject(profile)
	if err != nil || len(doc) != 8 {
		return cfg, Profile{}, invalidProfile
	}
	for _, key := range []string{"name", "prepare", "plan", "input_ref", "budget_ref", "plan_ref", "sink_id", "reviewer"} {
		if doc[key] == nil {
			return cfg, Profile{}, invalidProfile
		}
	}
	raw, err := json.Marshal(doc)
	var p Profile
	if err != nil || json.Unmarshal(raw, &p) != nil || p.Name == "" || utf8.RuneCountInString(p.Name) > 128 {
		return cfg, Profile{}, invalidProfile
	}
	var prep history.Prepare
	var fit course.Fit
	if json.Unmarshal(p.Prepare, &prep) != nil || json.Unmarshal(p.Plan, &fit.Plan) != nil {
		return cfg, Profile{}, invalidProfile
	}
	for _, id := range []string{p.InputRef, p.PlanRef, p.BudgetRef, p.SinkID, p.Reviewer, cfg.Grant, cfg.Feature, cfg.FullScope, cfg.Queue, prep.Source.Batch, fit.Plan.DatasetID} {
		if !profileID.MatchString(id) {
			return cfg, Profile{}, invalidProfile
		}
	}
	prepare, _ := doc["prepare"].(map[string]any)
	plan, _ := doc["plan"].(map[string]any)
	source, _ := prepare["source"].(map[string]any)
	split, _ := plan["split"].(map[string]any)
	p.At, _ = source["as_of"].(string)
	p.Date = prep.Source.At.Format(time.DateOnly)
	p.Buckets = prep.Execution.Buckets
	fit.Kind, fit.Cutoff, fit.K = "production", prep.Source.At, 20
	if prep.Validate() != nil || fit.Validate(prep) != nil || !fit.Plan.Split.Complete.Equal(prep.Source.At) ||
		p.Buckets < 1 || p.Buckets > 65536 || prep.Source.Grant != cfg.Grant || prep.Source.Watermark != p.InputRef ||
		prep.Execution.Budget != p.BudgetRef || len(split) != 4 || !filepath.IsAbs(cfg.Root) {
		return cfg, Profile{}, invalidProfile
	}
	for _, key := range []string{"train_end", "valid_end", "test_end", "complete_through"} {
		if split[key] == nil {
			return cfg, Profile{}, invalidProfile
		}
	}
	if !courseTemplate(prepare, plan) {
		return cfg, Profile{}, invalidProfile
	}
	frozen, err := warehouse.ReadObject(filepath.Join(cfg.Root, p.PlanRef))
	if err != nil || len(frozen) != 7 || frozen["template"] != "course_home_v1" || frozen["domain"] != "course" ||
		frozen["as_of"] != p.At || frozen["training_cutoff"] != p.At ||
		frozen["grant_ref"] != cfg.Grant || frozen["scope_ref"] != cfg.FullScope || frozen["feature_ref"] != cfg.Feature {
		return cfg, Profile{}, invalidProfile
	}
	grant, err := warehouse.ReadObject(filepath.Join(cfg.Root, cfg.Grant))
	p.Purpose, _ = grant["purpose"].(string)
	deadline, _ := grant["valid_until"].(string)
	until, parseErr := time.Parse(time.RFC3339Nano, deadline)
	if cfg.Expires.Before(until) {
		until = cfg.Expires
	}
	if err != nil || parseErr != nil || len(grant) != 3 || grant["domain"] != "course" ||
		p.Purpose != "recommendation" && p.Purpose != "public_replay" || !until.Equal(prep.Source.Until) {
		return cfg, Profile{}, invalidProfile
	}
	return cfg, p, nil
}
