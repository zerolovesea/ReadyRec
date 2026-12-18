package warehouse

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Publication 绑定已核对的生产任务及其清单。Job、Result 只供数据域本地核验。
type Publication struct {
	Strategy   Strategy   `json:"strategy"`
	Purpose    string     `json:"purpose"`
	ValidUntil time.Time  `json:"valid_until"`
	Job        Job        `json:"-"`
	Result     Result     `json:"-"`
	Generation int64      `json:"generation"`
	Reviewer   string     `json:"reviewer"`
	Manifest   SealReport `json:"manifest"`
}

type parentRef struct {
	Attempt     string `json:"attempt_id"`
	Envelope    string `json:"envelope_digest"`
	Output      string `json:"output_ref"`
	Digest      string `json:"result_digest"`
	Fingerprint string `json:"fingerprint"`
	Approval    string `json:"approval,omitempty"`
	Approved    string `json:"approved_digest,omitempty"`
}

type planning struct {
	Strategy *Strategy `json:"strategy,omitempty"`
	Template string    `json:"template"`
	Domain   string    `json:"domain"`
	At       time.Time `json:"as_of"`
	Cutoff   time.Time `json:"training_cutoff"`
}

type inputFile struct {
	Ref      string    `json:"ref"`
	Digest   string    `json:"sha256"`
	Rows     int64     `json:"rows"`
	From     time.Time `json:"from"`
	Through  time.Time `json:"complete_through"`
	Received time.Time `json:"received_at"`
}

type permission struct {
	Purpose string    `json:"purpose"`
	Domain  string    `json:"domain"`
	Until   time.Time `json:"valid_until"`
}

type budget struct {
	MaxRows  int64 `json:"max_rows"`
	MaxPairs int64 `json:"max_popular_pairs"`
}

type scope struct {
	Subjects string `json:"subjects_digest"`
	Rows     int64  `json:"rows"`
}

// Go 的结构体解码会接受大小写变体，JVM 却只按原名读取。先核对每一层字段集合，
// 再交给结构体解码，避免同一份授权或上游证明在两端表达不同的含义。
func exactFields(v any, names ...string) bool {
	fields, ok := v.(map[string]any)
	if !ok || len(fields) != len(names) {
		return false
	}
	for _, name := range names {
		if fields[name] == nil {
			return false
		}
	}
	return true
}

func documentFields(key, phase string, v any) bool {
	switch key {
	case "grant":
		return exactFields(v, "purpose", "domain", "valid_until")
	case "plan":
		keys := []string{"template", "domain", "as_of", "training_cutoff", "grant_ref", "feature_ref", "scope_ref"}
		if exactFields(v, keys...) {
			return true
		}
		m, ok := v.(map[string]any)
		return ok && phase != "prepare" && exactFields(v, append(keys, "strategy")...) && strategyFields(m["strategy"])
	case "budget":
		return exactFields(v, "max_rows", "max_buckets", "max_popular_pairs")
	case "scope":
		return exactFields(v, "subjects_digest", "rows")
	case "feature":
		// 特征数组由 authorize 逐项核对规范 JSON 摘要。
		_, ok := v.([]any)
		return ok
	case "model":
		return exactFields(v, "attempt_id", "envelope_digest", "output_ref", "result_digest", "fingerprint", "approval", "approved_digest")
	case "input":
		if phase != "prepare" {
			return exactFields(v, "attempt_id", "envelope_digest", "output_ref", "result_digest", "fingerprint")
		}
		files, ok := v.(map[string]any)
		if !ok || len(files) != len(columns) {
			return false
		}
		for role := range columns {
			if !exactFields(files[role], "ref", "sha256", "rows", "from", "complete_through", "received_at") {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (c *Coordinator) document(ctx context.Context, j Job, key string, v any) error {
	ref := j.refs[key]
	switch key {
	case "scope":
		ref = c.Config.FullScope
	case "feature":
		ref = c.Config.Feature
	case "grant":
		ref = c.Config.Grant
	}
	raw, err := metadata(ctx, c.Config.Root, ref, 16<<20)
	if err != nil {
		return err
	}
	doc, err := decode(raw)
	if err != nil || digest(raw) != j.hashes[key] || !documentFields(key, j.Phase, doc) {
		return invalidEvidence
	}
	if dst, ok := v.(*any); ok {
		*dst = doc
	} else if json.Unmarshal(raw, v) != nil {
		return invalidEvidence
	}
	return nil
}

// sealed 要求账本已有单次全量清单，不能把一次普通远端成功自动升级为已封存。
func (c *Coordinator) sealed(ctx context.Context, id, phase string) (Publication, error) {
	var p Publication
	if !validID.MatchString(id) {
		return p, invalidJob
	}
	a, err := c.read(ctx, id)
	if err != nil {
		return p, err
	}
	if a.Phase != phase {
		return p, invalidEvidence
	}
	j, err := c.load(ctx, a)
	if err != nil || j.Mode != "production" || len(j.Buckets) != j.BucketCount {
		return p, invalidEvidence
	}
	p.Manifest, err = c.seal(ctx, []string{id}, &p)
	if err != nil {
		return Publication{}, err
	}
	var plan planning
	if err := c.document(ctx, p.Job, "plan", &plan); err != nil {
		return Publication{}, err
	}
	p.Strategy = plan.strategy()
	return p, nil
}

func (c *Coordinator) upstream(ctx context.Context, j Job, key, phase string) (Publication, error) {
	var ref parentRef
	if err := c.document(ctx, j, key, &ref); err != nil {
		return Publication{}, err
	}
	p, err := c.sealed(ctx, ref.Attempt, phase)
	if err != nil {
		return Publication{}, err
	}
	prev := p.Job
	if ref.Envelope != prev.EnvelopeDigest || ref.Fingerprint != prev.Fingerprint || ref.Output != prev.Output || ref.Digest != p.Result.resultDigest || prev.BucketCount != j.BucketCount {
		return Publication{}, invalidEvidence
	}
	for _, k := range []string{"code", "feature", "scope", "grant"} {
		if prev.hashes[k] != j.hashes[k] {
			return Publication{}, invalidEvidence
		}
	}
	if phase == "fit" {
		if ref.Approval != "approved" || ref.Approved != ref.Digest || prev.AsOf.After(j.AsOf) {
			return Publication{}, invalidEvidence
		}
		if err := c.approved(ctx, p); err != nil {
			return Publication{}, err
		}
	} else if !prev.AsOf.Equal(j.AsOf) {
		return Publication{}, invalidEvidence
	}
	return p, nil
}

func (c *Coordinator) authorize(ctx context.Context, j Job) error {
	now := c.Now()
	if err := c.Config.authorize(ctx, j, now); err != nil || j.Mode != "production" {
		return err
	}
	var plan planning
	var grant permission
	var limits budget
	var target scope
	var features any
	for name, dest := range map[string]any{"plan": &plan, "grant": &grant, "scope": &target, "feature": &features, "budget": &limits} {
		if err := c.document(ctx, j, name, dest); err != nil {
			return err
		}
	}
	// 固定为 warehouse-task.json 里的六项课程特征，按规范 JSON 校验顺序和参数。
	canonical, err := json.Marshal(features)
	if err != nil || digest(canonical) != "807990619d38dd43bc859d20670c71e10a0881a77b1bb2201aa6a8886da216d1" ||
		plan.Template != "course_home_v1" || plan.Domain != "course" || !plan.At.Equal(j.AsOf) || j.AsOf.After(now) || plan.Cutoff.After(j.AsOf) ||
		!slices.Contains([]string{"public_replay", "recommendation"}, grant.Purpose) || grant.Domain != plan.Domain || !grant.Until.After(now) ||
		target.Rows < 1 || target.Rows > limits.MaxRows || limits.MaxPairs < 1 || len(target.Subjects) != 64 || !slices.Equal(c.Config.roles(j.Phase), Config{}.roles(j.Phase)) {
		return invalidEvidence
	}
	if j.Phase != "predict" && !plan.Cutoff.Equal(j.AsOf) {
		return invalidEvidence
	}
	if j.Phase == "prepare" {
		return c.checkInput(ctx, j, target, limits)
	}
	data, err := c.upstream(ctx, j, "input", "prepare")
	if err != nil {
		return err
	}
	if data.Manifest.Rows["targets"] != target.Rows {
		return ErrCoverage
	}
	if j.Phase == "predict" {
		fit, err := c.upstream(ctx, j, "model", "fit")
		if err != nil {
			return err
		}
		// 预检最小的非空展开。实际热门表先过滤下架，再截断到
		// 当日最大已学数 + fallback_limit。JVM 在 CROSS JOIN 前按截断后的
		// 两表精确行数复核 max_popular_pairs，不能用整份训练热门表代替。
		if fit.Manifest.Rows["popular"] > 0 && target.Rows > limits.MaxPairs {
			return errors.New("BUDGET_EXCEEDED")
		}
		if fit.Strategy != plan.strategy() || !fit.Job.AsOf.Equal(plan.Cutoff) || fit.Job.AsOf.Equal(j.AsOf) && fit.Job.hashes["input"] != j.hashes["input"] {
			return invalidEvidence
		}
	}
	return nil
}

var columns = map[string][]string{
	"subjects":        {"user_id", "interest_tags"},
	"catalog":         {"course_id", "tags", "category", "status"},
	"interactions":    {"event_id", "user_id", "course_id", "behavior", "event_time", "session_id", "scene", "arrived_at"},
	"subject_history": {"user_id", "effective", "until", "published", "revision", "interest_tags"},
	"catalog_history": {"course_id", "effective", "until", "published", "revision", "tags", "category", "status"},
}

func (c *Coordinator) checkInput(ctx context.Context, j Job, target scope, limits budget) error {
	var files map[string]inputFile
	if err := c.document(ctx, j, "input", &files); err != nil {
		return err
	}
	if len(files) != len(columns) || files["subjects"].Rows != target.Rows || files["subjects"].Digest != target.Subjects {
		return invalidEvidence
	}
	seen := map[string]bool{}
	for role, want := range columns {
		f := files[role]
		if f.Rows > limits.MaxRows {
			return errors.New("BUDGET_EXCEEDED")
		}
		if !validID.MatchString(f.Ref) || seen[f.Ref] || f.Rows < 1 || f.From.IsZero() || f.From.After(j.AsOf.AddDate(0, 0, -90)) || !f.Through.Equal(j.AsOf) || !f.Received.Equal(j.AsOf) {
			return invalidEvidence
		}
		seen[f.Ref] = true
		if err := checkCSV(ctx, c.Config.Root, f, want); err != nil {
			return err
		}
	}
	return nil
}

func checkCSV(ctx context.Context, root string, src inputFile, want []string) error {
	f, err := secureOpen(root, src.Ref)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	r := csv.NewReader(io.TeeReader(guardedReader{ctx, f}, h))
	r.ReuseRecord = true
	header, err := r.Read()
	if err != nil || len(header) != len(want) {
		return invalidEvidence
	}
	index := map[string]int{}
	for _, name := range want {
		index[name] = slices.Index(header, name)
		if index[name] < 0 {
			return invalidEvidence
		}
	}
	_, events := index["arrived_at"]
	_, history := index["effective"]
	var n int64
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || n >= src.Rows || strings.TrimSpace(row[index[want[0]]]) == "" {
			return invalidEvidence
		}
		// 与 JVM 的时点投影一致，允许未来修订随源存在，使用时仍须按决策时点过滤。
		if events {
			at, ok := parseTime(row[index["event_time"]])
			arrived, valid := parseTime(row[index["arrived_at"]])
			if !ok || !valid || arrived.Before(at) {
				return invalidEvidence
			}
		}
		if history {
			start, ok := parseTime(row[index["effective"]])
			_, valid := parseTime(row[index["published"]])
			_, revErr := strconv.ParseUint(row[index["revision"]], 10, 63)
			if !ok || !valid || revErr != nil {
				return invalidEvidence
			}
			if stop := row[index["until"]]; stop != "" {
				end, ok := parseTime(stop)
				if !ok || end.Before(start) {
					return invalidEvidence
				}
			}
		}
		n++
	}
	if n != src.Rows || hex.EncodeToString(h.Sum(nil)) != src.Digest {
		return invalidEvidence
	}
	return nil
}

func parseTime(raw string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	return t, err == nil && !tooPrecise.MatchString(raw) && !strings.Contains(raw, ",")
}

// Files 在已核实的尝试上按桶返回角色文件绝对路径。调用方只在受控数据域内读取。
func (c *Coordinator) Files(ctx context.Context, j Job, r Result, role string) ([]string, error) {
	if r.AttemptID != j.AttemptID || r.Fingerprint != j.Fingerprint || !validID.MatchString(j.Output) || !slices.Contains(c.Config.roles(j.Phase), role) {
		return nil, invalidEvidence
	}
	dir := filepath.Join(c.Config.Root, j.Output)
	byBucket := map[int][]string{}
	for _, p := range r.Parts {
		if p.Role != role {
			continue
		}
		if err := verifyBucket(ctx, dir, p, map[string]bool{}); err != nil {
			return nil, err
		}
		raw, err := metadata(ctx, dir, p.Path, 8<<20)
		var children []child
		if err != nil || digest(raw) != p.Digest || json.Unmarshal(raw, &children) != nil {
			return nil, invalidEvidence
		}
		byBucket[p.Bucket] = nil
		for _, f := range children {
			byBucket[p.Bucket] = append(byBucket[p.Bucket], filepath.Join(dir, filepath.Dir(p.Path), f.Name))
		}
	}
	if !slices.Equal(slices.Sorted(maps.Keys(byBucket)), j.Buckets) {
		return nil, ErrCoverage
	}
	var paths []string
	for _, i := range j.Buckets {
		paths = append(paths, byBucket[i]...)
	}
	return paths, nil
}
