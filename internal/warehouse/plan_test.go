package warehouse

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func stageRecipe(base object, phase string) object {
	doc := object{"phase": phase, "owner_id": "resource_" + phase, "attempt_id": "task_" + phase,
		"output_ref": "result_" + phase, "plan_ref": base["plan_ref"], "budget_ref": base["budget_ref"], "bucket_count": 1}
	if phase == "prepare" {
		doc["input_ref"] = base["input_ref"]
	} else {
		doc["dataset_attempt"] = "task_prepare"
	}
	if phase == "predict" {
		doc["model_attempt"] = "task_fit"
	}
	return doc
}

func TestPlanProductionStages(t *testing.T) {
	ctx := t.Context()
	c, g, base := harness(t)
	spec := productionSpec(t, c, base)
	plan := func(phase string, want bool) object {
		t.Helper()
		before := g.launches
		data := encoded(t, stageRecipe(spec, phase))
		raw, err := c.Plan(ctx, data)
		if (err == nil) != want || g.launches != before {
			t.Fatal(phase, want, err)
		}
		if !want {
			if len(raw) != 0 {
				t.Fatal("错误仍返回封套")
			}
			return nil
		}
		again, err := c.Plan(ctx, data)
		if err != nil || !bytes.Equal(raw, again) {
			t.Fatalf("重复编译 %s 结果不一致", phase)
		}
		job, err := ParseJob(raw)
		if err != nil || job.Mode != "production" || job.Phase != phase || job.Output != "result_"+phase ||
			job.AttemptID != "task_"+phase || job.hashes["code"] != digest(readBytes(t, c.Config.Jar)) || len(job.Buckets) != 1 {
			t.Fatal(job, err)
		}
		var out object
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	seal := func(id string) {
		t.Helper()
		if _, err := c.Seal(ctx, []string{id}); err != nil {
			t.Fatal(err)
		}
	}

	prepare := plan("prepare", true)
	if _, err := os.Stat(filepath.Join(c.Config.Root, "task_prepare")); !os.IsNotExist(err) {
		t.Fatal("编译阶段不应登记尝试")
	}
	plan("fit", false)
	data := runProduction(t, c, g, prepare, false)
	plan("fit", false)
	seal(data.Attempt)
	fit := plan("fit", true)
	inputRef := fit["input_ref"].(string)
	input := readBytes(t, filepath.Join(c.Config.Root, inputRef))
	var ref parentRef
	if json.Unmarshal(input, &ref) != nil || ref != data || digest(input) != fit["input_digest"] {
		t.Fatal(ref, data)
	}
	model := runProduction(t, c, g, fit, false)
	plan("predict", false)
	seal(model.Attempt)
	plan("predict", false)
	if _, err := c.Review(ctx, "approve", model.Attempt, "operator"); err != nil {
		t.Fatal(err)
	}
	pred := plan("predict", true)
	model.Approved, model.Approval = model.Digest, "approved"
	bound := readBytes(t, filepath.Join(c.Config.Root, pred["model_ref"].(string)))
	if json.Unmarshal(bound, &ref) != nil || ref != model || digest(bound) != pred["model_digest"] || pred["input_ref"] != inputRef {
		t.Fatal(ref, model)
	}
	output := runProduction(t, c, g, pred, false)
	seal(output.Attempt)
	plan("predict", true)
	if _, err := c.Review(ctx, "revoke", model.Attempt, "operator"); err != nil {
		t.Fatal(err)
	}
	plan("predict", false)
}

func TestPlanRejectsTamperedEvidence(t *testing.T) {
	ctx := t.Context()
	c, g, base := harness(t)
	spec := productionSpec(t, c, base)
	req := stageRecipe(spec, "prepare")
	reject := func(data []byte) {
		t.Helper()
		if raw, err := c.Plan(ctx, data); err == nil || len(raw) > 0 {
			t.Fatal("编译器接受不受信的配方", string(data))
		}
	}
	for _, changes := range []object{
		{"phase": "experiment"}, {"input_ref": "../source"}, {"plan_ref": "/etc/config"}, {"attempt_id": "same", "output_ref": "same"},
		{"owner_id": nil}, {"bucket_count": 0}, {"bucket_count": 9}, {"bucket_count": 1.5}, {"scope": "full"}, {"input_digest": strings.Repeat("0", 64)},
		{"model_attempt": "x"}, {"model_ref": "custom"}, {"dataset_attempt": "x"}, {"output_ref": c.Config.Grant},
	} {
		bad := maps.Clone(req)
		maps.Copy(bad, changes)
		reject(encoded(t, bad))
	}
	reject(append([]byte(`{"phase":"prepare",`), encoded(t, req)[1:]...))
	for _, name := range []string{c.Config.Feature, "interactions.csv", c.Config.Grant, c.Config.FullScope, req["plan_ref"].(string)} {
		path := filepath.Join(c.Config.Root, name)
		saved := readBytes(t, path)
		write(t, path, []byte("{}"))
		reject(encoded(t, req))
		write(t, path, saved)
	}
	if g.launches != 0 {
		t.Fatal("编译器调用了网关")
	}
	data := runProduction(t, c, g, stage(spec, "prepare", "task_prepare"), false)
	seal, err := c.Seal(ctx, []string{data.Attempt})
	if err != nil {
		t.Fatal(err)
	}
	fit := stageRecipe(spec, "fit")
	raw, err := c.Plan(ctx, encoded(t, fit))
	if err != nil {
		t.Fatal(err)
	}
	job, err := ParseJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	ref := filepath.Join(c.Config.Root, job.refs["input"])
	saved := readBytes(t, ref)
	write(t, ref, []byte("{}"))
	reject(encoded(t, fit))
	if string(readBytes(t, ref)) != "{}" {
		t.Fatal("引用遭静默覆盖")
	}
	write(t, ref, saved)
	write(t, filepath.Join(c.Store.Dir, seal.Manifest), []byte("forged"))
	reject(encoded(t, fit))
}
