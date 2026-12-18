package warehouse

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// recipe 只接收逻辑引用。用途、权限、时点、执行代码与所有摘要从登记证据中读取。
func recipe(raw []byte) (map[string]any, error) {
	if len(raw) > 2<<20 {
		return nil, invalidJob
	}
	value, err := decode(raw)
	doc, ok := value.(map[string]any)
	if err != nil || !ok {
		return nil, invalidJob
	}
	required := []string{"phase", "owner_id", "attempt_id", "output_ref", "plan_ref", "budget_ref"}
	switch doc["phase"] {
	case "prepare":
		required = append(required, "input_ref")
	case "fit":
		required = append(required, "dataset_attempt")
	case "predict":
		required = append(required, "dataset_attempt", "model_attempt")
	default:
		return nil, invalidJob
	}
	n, ok := doc["bucket_count"].(json.Number)
	if !ok || len(doc) != len(required)+1 {
		return nil, invalidJob
	}
	count, err := n.Int64()
	if err != nil || count < 1 || count > 65536 {
		return nil, invalidJob
	}
	for _, name := range required {
		if !validID.MatchString(asText(doc[name])) {
			return nil, invalidJob
		}
	}
	return doc, nil
}

func jarDigest(ctx context.Context, jar string) (string, error) {
	f, err := secureOpen(filepath.Dir(jar), filepath.Base(jar))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, guardedReader{ctx, f})
	if err != nil {
		return "", err
	}
	if size == 0 {
		return "", invalidConfig
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// stageReference 不从请求接受上游路径及摘要。只有完整封存的单次生产尝试可供三阶段模板读取。
func (c *Coordinator) stageReference(ctx context.Context, attempt, phase string) ([]byte, error) {
	p, err := c.sealed(ctx, attempt, phase)
	if err != nil {
		return nil, err
	}
	ref := map[string]string{"attempt_id": attempt, "envelope_digest": p.Job.EnvelopeDigest,
		"output_ref": p.Job.Output, "result_digest": p.Result.resultDigest, "fingerprint": p.Job.Fingerprint}
	if phase == "fit" {
		if err = c.approved(ctx, p); err != nil {
			return nil, err
		}
		ref["approval"], ref["approved_digest"] = "approved", p.Result.resultDigest
	}
	return json.Marshal(ref)
}

// Plan 编译全量生产封套。只为已核验的父版本生成按内容摘要命名的引用文件。该操作不登记尝试，也不调用网关。
// Submit 在尝试登记前再次核对每个引用、授权和模型审批，防止编译后发生撤销。
func (c *Coordinator) Plan(ctx context.Context, raw []byte) ([]byte, error) {
	spec, err := recipe(raw)
	if err != nil {
		return nil, err
	}
	cfg := c.Config
	if c.Store == nil || c.Now == nil || !filepath.IsAbs(cfg.Root) || !filepath.IsAbs(cfg.Jar) || !cfg.Expires.After(c.Now()) {
		return nil, invalidConfig
	}
	phase := asText(spec["phase"])
	owner := map[string]string{"prepare": "dataset", "fit": "model", "predict": "build"}[phase]
	fields := map[string]any{"format": 1, "mode": "production", "goal": "next_unseen_study", "scope": "full", "owner": owner, "buckets": "all"}
	for _, k := range []string{"phase", "owner_id", "attempt_id", "output_ref", "plan_ref", "budget_ref", "bucket_count"} {
		fields[k] = spec[k]
	}
	refs := map[string]string{"grant": cfg.Grant, "feature": cfg.Feature, "scope": cfg.FullScope, "plan": asText(spec["plan_ref"]), "budget": asText(spec["budget_ref"])}
	if phase == "prepare" {
		fields["input_ref"] = spec["input_ref"]
		refs["input"] = asText(spec["input_ref"])
	}
	for name, ref := range refs {
		if !validID.MatchString(ref) {
			return nil, invalidConfig
		}
		data, err := metadata(ctx, cfg.Root, ref, 16<<20)
		if err != nil {
			return nil, err
		}
		doc, err := decode(data)
		if err != nil {
			return nil, invalidEvidence
		}
		if name == "plan" {
			plan, ok := doc.(map[string]any)
			if !ok {
				return nil, invalidEvidence
			}
			if _, ok := parseTime(asText(plan["training_cutoff"])); !ok {
				return nil, invalidEvidence
			}
			fields["as_of"] = plan["as_of"]
		}
		fields[name+"_digest"] = digest(data)
	}
	fields["code_digest"], err = jarDigest(ctx, cfg.Jar)
	if err != nil {
		return nil, err
	}

	refsToSave := map[string][]byte{}
	for _, parent := range []struct{ key, phase, field, prefix string }{
		{"dataset_attempt", "prepare", "input", "prepared"},
		{"model_attempt", "fit", "model", "model"},
	} {
		id, ok := spec[parent.key].(string)
		if !ok {
			continue
		}
		data, err := c.stageReference(ctx, id, parent.phase)
		if err != nil {
			return nil, err
		}
		hash := digest(data)
		ref := parent.prefix + "_" + hash + ".json"
		fields[parent.field+"_ref"], fields[parent.field+"_digest"] = ref, hash
		refsToSave[ref] = data
	}

	envelope, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	job, err := ParseJob(envelope)
	if err != nil {
		return nil, err
	}
	if _, err = (Commands{Config: cfg}).args(job); err != nil {
		return nil, err
	}
	if err = c.checkPlannedNames(ctx, job); err != nil {
		return nil, err
	}
	for ref, data := range refsToSave {
		if ref == job.AttemptID || ref == job.Output {
			return nil, invalidJob
		}
		if _, err = immutable(ctx, filepath.Join(cfg.Root, ref), func(w io.Writer) error { _, err := w.Write(data); return err }); err != nil {
			return nil, err
		}
	}
	if err = c.authorize(ctx, job); err != nil {
		return nil, err
	}
	return envelope, nil
}

func (c *Coordinator) checkPlannedNames(ctx context.Context, j Job) error {
	if a, err := c.read(ctx, j.AttemptID); err == nil {
		old, err := c.load(ctx, a)
		if err != nil || j.EnvelopeDigest != old.EnvelopeDigest {
			return invalidEvidence
		}
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := os.Lstat(filepath.Join(c.Config.Root, j.Output)); !os.IsNotExist(err) {
		return invalidEvidence
	}
	lock, err := metadata(ctx, c.Store.Dir, filepath.Join("spark-attempts", "out-"+j.Output+".lock"), 128)
	if !errors.Is(err, os.ErrNotExist) && (err != nil || string(lock) != j.AttemptID) {
		return invalidEvidence
	}
	previous, err := metadata(ctx, c.Config.Root, j.AttemptID, 2<<20)
	if !errors.Is(err, os.ErrNotExist) && (err != nil || digest(previous) != j.EnvelopeDigest) {
		return invalidEvidence
	}
	return nil
}
