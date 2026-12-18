package warehouse

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
)

// productionSpec 使用与公开数据投影同一套五表、授权、水位、特征和受信计划。
func productionSpec(t *testing.T, c *Coordinator, spec object) object {
	t.Helper()
	d := c.Config.Root
	spec = maps.Clone(spec)
	spec["mode"], spec["bucket_count"], spec["buckets"] = "production", 1, "all"
	delete(spec, "model_ref")
	delete(spec, "model_digest")
	fixtures := map[string]string{
		"subjects":        "u1,t\nu2,c\n",
		"catalog":         "m1,t,t,1\nm0,c,c,1\nm2,x,x,0\n",
		"interactions":    "e1,u1,m0,study,2026-11-25T00:00:00Z,s1,home,2026-11-25T00:00:00Z\n",
		"subject_history": "u1,2025-01-01T00:00:00Z,,2025-01-01T00:00:00Z,1,t\nu2,2025-01-01T00:00:00Z,,2025-01-01T00:00:00Z,1,c\n",
		"catalog_history": "m1,2025-01-01T00:00:00Z,,2025-01-01T00:00:00Z,1,t,t,1\n" +
			"m0,2025-01-01T00:00:00Z,,2025-01-01T00:00:00Z,1,c,c,1\n" +
			"m2,2025-01-01T00:00:00Z,,2025-01-01T00:00:00Z,1,x,x,0\n",
	}
	inputs := map[string]object{}
	for role, rows := range fixtures {
		raw := []byte(strings.Join(columns[role], ",") + "\n" + rows)
		write(t, filepath.Join(d, role+".csv"), raw)
		inputs[role] = object{"ref": role + ".csv", "sha256": digest(raw), "rows": strings.Count(rows, "\n"), "from": "2025-01-01T00:00:00Z", "complete_through": spec["as_of"], "received_at": spec["as_of"]}
	}
	var task object
	if err := json.Unmarshal(readBytes(t, "../../docs/reference/examples/course_home/warehouse-task.json"), &task); err != nil {
		t.Fatal(err)
	}
	for name, obj := range map[string]any{
		"budget":  object{"max_buckets": 8, "max_rows": 3, "max_popular_pairs": 10},
		"input":   inputs,
		"grant":   object{"domain": "course", "purpose": "public_replay", "valid_until": c.Config.Expires},
		"feature": task["features"],
		"scope":   object{"subjects_digest": inputs["subjects"]["sha256"], "rows": 2},
		"plan":    object{"domain": "course", "template": "course_home_v1", "as_of": spec["as_of"], "training_cutoff": spec["as_of"], "grant_ref": c.Config.Grant, "feature_ref": c.Config.Feature, "scope_ref": c.Config.FullScope},
	} {
		raw := encoded(t, obj)
		ref, ok := spec[name+"_ref"].(string)
		if !ok {
			ref = map[string]string{"grant": c.Config.Grant, "feature": c.Config.Feature, "scope": c.Config.FullScope}[name]
		}
		write(t, filepath.Join(d, ref), raw)
		spec[name+"_digest"] = digest(raw)
	}
	return spec
}

func fixturePart[T any](t *testing.T, root, role string, rows []T) Part {
	t.Helper()
	var buf bytes.Buffer
	if err := parquet.Write(&buf, rows); err != nil {
		t.Fatal(err)
	}
	p := Part{Role: role, Path: role + "/files.json", Rows: int64(len(rows)), Bytes: int64(buf.Len())}
	list := encoded(t, []child{{Name: "data.parquet", Rows: p.Rows, Bytes: p.Bytes, Digest: digest(buf.Bytes())}})
	p.Digest = digest(list)
	write(t, filepath.Join(root, role, "data.parquet"), buf.Bytes())
	write(t, filepath.Join(root, p.Path), list)
	return p
}

func runProduction(t *testing.T, c *Coordinator, g *fakeGateway, spec object, badCoverage bool, patches ...func(string, Part) Part) parentRef {
	t.Helper()
	raw := encoded(t, spec)
	job, err := ParseJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	g.remote = Status{fmt.Sprintf("application_1234_%d", g.launches+1), "running"}
	if _, err := c.Submit(t.Context(), raw); err != nil {
		t.Fatal(job.Phase, err)
	}
	root := filepath.Join(c.Config.Root, job.Output)
	r := produce(t, c, job)
	roles := r["roles"].([]Part)
	for i, p := range roles {
		switch p.Role {
		case "features.item":
			roles[i] = fixturePart(t, root, p.Role, []catalogRow{{"m1", "t", "t", "1"}, {"m0", "c", "c", "1"}, {"m2", "x", "x", "0"}})
		case "features.user":
			roles[i] = fixturePart(t, root, p.Role, []userRow{{"u1", "t"}, {"u2", "c"}})
		case "targets":
			roles[i] = fixturePart(t, root, p.Role, []targetRow{{"u1", "home"}, {"u2", "home"}})
		case "exclusions":
			roles[i] = fixturePart(t, root, p.Role, []exclusionRow{{"u1", "m0"}})
		case "transformer":
			roles[i] = fixturePart(t, root, p.Role, []transformerRow{{"home", job.AsOf.UTC().Format(time.RFC3339Nano), job.hashes["input"], job.hashes["feature"], job.hashes["grant"]}})
		case "results":
			roles[i] = fixturePart(t, root, p.Role, []itemRow{{"u1", 1, "m1", "ITEM_CF", "home"}})
		case "candidates":
			roles[i] = fixturePart(t, root, p.Role, []candidateRow{{"u1", "m1", "cf", 1}})
		case "coverage":
			rows := []coverageRow{{"u1", 1, "home"}, {"u2", 0, "home"}}
			if badCoverage {
				rows[1].ID = "u3"
			}
			roles[i] = fixturePart(t, root, p.Role, rows)
		}
		for _, edit := range patches {
			roles[i] = edit(root, roles[i])
		}
	}
	result := encoded(t, r)
	write(t, filepath.Join(root, "result.json"), result)
	g.remote.State = "succeeded"
	if a, err := c.Poll(t.Context(), job.AttemptID); err != nil || a.State != "succeeded" {
		t.Fatal(a, err)
	}
	return parentRef{Attempt: job.AttemptID, Envelope: job.EnvelopeDigest, Output: job.Output, Digest: digest(result), Fingerprint: job.Fingerprint}
}

func stage(base object, name, id string) object {
	spec := maps.Clone(base)
	spec["owner"], spec["phase"] = map[string]string{"prepare": "dataset", "fit": "model", "predict": "build"}[name], name
	spec["owner_id"], spec["attempt_id"], spec["output_ref"] = "resource_"+id, id, "out_"+id
	return spec
}

func TestProductionWorkflow(t *testing.T) {
	c, g, spec := harness(t)
	ctx := t.Context()
	prepare := stage(productionSpec(t, c, spec), "prepare", "prepare")
	parent := runProduction(t, c, g, prepare, false)
	fit := stage(prepare, "fit", "fit")
	fit["input_ref"], fit["input_digest"] = "prepared", digest(encoded(t, parent))
	write(t, filepath.Join(c.Config.Root, "prepared"), encoded(t, parent))
	reject := func(spec object) {
		t.Helper()
		calls := g.launches
		if _, err := c.Submit(ctx, encoded(t, spec)); err == nil || calls != g.launches {
			t.Fatal("untrusted job submitted")
		}
	}
	seal := func(id string) {
		t.Helper()
		if _, err := c.Seal(ctx, []string{id}); err != nil {
			t.Fatal(id, err)
		}
	}
	reject(fit)
	seal("prepare")
	for _, input := range []parentRef{{Attempt: "invalid"}, {Attempt: "prepare", Fingerprint: parent.Fingerprint, Output: parent.Output, Digest: parent.Digest, Envelope: "forged"}} {
		bad := maps.Clone(fit)
		bad["input_ref"], bad["input_digest"] = "bad", digest(encoded(t, input))
		write(t, filepath.Join(c.Config.Root, "bad"), encoded(t, input))
		reject(bad)
	}
	model := runProduction(t, c, g, fit, false)
	if _, err := c.Review(ctx, "approve", "fit", "operator"); err == nil {
		t.Fatal("approval before seal")
	}
	seal("fit")
	model.Approval, model.Approved = "approved", model.Digest
	predict := stage(fit, "predict", "today")
	predict["model_ref"], predict["model_digest"] = "model", digest(encoded(t, model))
	write(t, filepath.Join(c.Config.Root, "model"), encoded(t, model))
	reject(predict)
	if _, err := c.Review(ctx, "approve", "fit", ""); err == nil {
		t.Fatal("empty reviewer")
	}
	approval, err := c.Review(ctx, "approve", "fit", "operator")
	if err != nil || approval.Digest != model.Digest {
		t.Fatal(approval, err)
	}
	path := filepath.Join(c.Store.Dir, approvalPath("fit"))
	proof := readBytes(t, path)
	approval.Reviewer = "someone_else"
	write(t, path, encoded(t, approval))
	reject(predict)
	write(t, path, proof)
	runProduction(t, c, g, predict, false)
	if _, err := c.Preview(ctx, "today", "u1", 1); err == nil {
		t.Fatal("preview before seal")
	}
	if _, err := c.Review(ctx, "publish", "today", "operator"); err == nil {
		t.Fatal("publish before seal")
	}
	seal("today")
	for _, q := range []struct {
		id   string
		topK int
	}{{"u3", 1}, {"u1", 0}, {"u1", 21}, {"u1\nu2", 2}} {
		if _, err := c.Preview(ctx, "today", q.id, q.topK); err == nil {
			t.Fatal("unauthorized preview", q)
		}
	}
	if p, err := c.Preview(ctx, "today", "u1", 1); err != nil || len(p.Items) != 1 || p.Items[0] != (PreviewItem{1, "m1", "ITEM_CF"}) || len(p.Reasons) != 0 {
		t.Fatal("preview", p, err)
	}
	if p, err := c.Preview(ctx, "today", "u2", 20); err != nil || len(p.Items) != 0 || !slices.Equal(p.Reasons, []string{"NO_ELIGIBLE_ITEMS"}) {
		t.Fatal("empty", p, err)
	}
	if _, err := c.Published(ctx); err == nil {
		t.Fatal("preview published the build")
	}
	first, err := c.Review(ctx, "publish", "today", "operator")
	if err != nil || first.Generation != 1 {
		t.Fatal(first, err)
	}
	pub, err := c.Published(ctx)
	if err != nil || pub.Generation != 1 || pub.Job.AttemptID != "today" {
		t.Fatal(pub, err)
	}
	var keys []string
	err = c.Walk(ctx, pub, func(bucket int, id string, items, reasons []string) error {
		if bucket != 0 || id == "u1" && (!slices.Equal(items, []string{"m1"}) || !slices.Equal(reasons, []string{"ITEM_CF"})) || id == "u2" && len(items) != 0 {
			t.Fatal(bucket, id, items, reasons)
		}
		keys = append(keys, id)
		return nil
	})
	if err != nil || !slices.Equal(keys, []string{"u1", "u2"}) {
		t.Fatal(keys, err)
	}
	if f, err := c.Files(ctx, pub.Job, pub.Result, "coverage"); err != nil || len(f) != 1 {
		t.Fatal(f, err)
	}
	live := filepath.Join(c.Store.Dir, livePath)
	raw := readBytes(t, live)
	forged := first
	forged.Generation++
	write(t, live, encoded(t, forged))
	if _, err := c.Published(ctx); err == nil {
		t.Fatal("forged pointer")
	}
	write(t, live, raw)
	if same, err := c.Review(ctx, "publish", "today", "operator"); err != nil || same != first {
		t.Fatal("publish replay", same, err)
	}
	runProduction(t, c, g, stage(predict, "predict", "wrong_keys"), true)
	seal("wrong_keys")
	if _, err := c.Review(ctx, "publish", "wrong_keys", "operator"); err == nil {
		t.Fatal("incorrect coverage")
	}
	for _, name := range []string{"learned", "rank_gap", "duplicate_key", "off_shelf", "unknown_item"} {
		runProduction(t, c, g, stage(predict, "predict", name), false, func(root string, p Part) Part {
			if name == "duplicate_key" && p.Role == "coverage" {
				return fixturePart(t, root, p.Role, []coverageRow{{"u1", 1, "home"}, {"u1", 0, "home"}})
			}
			if p.Role == "results" && name != "duplicate_key" {
				row := itemRow{"u1", 1, "m0", "ITEM_CF", "home"}
				switch name {
				case "rank_gap":
					row.Rank = 2
					row.Item = "m1"
				case "off_shelf":
					row.Item = "m2"
				case "unknown_item":
					row.Item = "unknown"
				}
				return fixturePart(t, root, p.Role, []itemRow{row})
			}
			return p
		})
		seal(name)
		if _, err := c.Preview(ctx, name, "u1", 20); err == nil {
			t.Fatal("bad preview", name)
		}
		if _, err := c.Review(ctx, "publish", name, "operator"); err == nil {
			t.Fatal("bad publication", name)
		}
	}
	runProduction(t, c, g, stage(predict, "predict", "tomorrow"), false)
	seal("tomorrow")
	if p, err := c.Review(ctx, "publish", "tomorrow", "operator"); err != nil || p.Generation != 2 {
		t.Fatal(p, err)
	}
	if err := c.Walk(ctx, pub, func(int, string, []string, []string) error { t.Fatal("stale delivery"); return nil }); err == nil {
		t.Fatal("stale generation")
	}
	if p, err := c.Review(ctx, "rollback", "", "operator"); err != nil || p.Generation != 3 || p.Attempt != "today" || !p.Paused || p.Catalog != "tomorrow" {
		t.Fatal(p, err)
	}
	if _, err := c.Review(ctx, "rollback", "", "operator"); err == nil {
		t.Fatal("rollback toggled a second time")
	}
	if _, err := c.Published(ctx); err == nil {
		t.Fatal("historical pool after rollback")
	}
	for _, id := range []string{"today", "tomorrow"} {
		if _, err := c.Preview(ctx, id, "u1", 1); err == nil {
			t.Fatal("historical preview", id)
		}
		for _, op := range []string{"publish", "resume"} {
			if _, err := c.Review(ctx, op, id, "operator"); err == nil {
				t.Fatal("historical pool accepted", op, id)
			}
		}
	}
	pub.Generation = 3
	if err := c.Walk(ctx, pub, func(int, string, []string, []string) error { t.Fatal("historical rows"); return nil }); err == nil {
		t.Fatal("historical export")
	}
	runProduction(t, c, g, stage(predict, "predict", "fresh"), false)
	seal("fresh")
	if p, err := c.Review(ctx, "publish", "fresh", "operator"); err != nil || !p.Paused || p.Catalog != "" || p.Generation != 4 {
		t.Fatal(p, err)
	}
	if _, err := c.Published(ctx); err == nil {
		t.Fatal("publish enabled paused control")
	}
	if p, err := c.Review(ctx, "resume", "fresh", "operator"); err != nil || p.Paused || p.Generation != 5 {
		t.Fatal(p, err)
	}
	if p, err := c.Published(ctx); err != nil || p.Job.AttemptID != "fresh" {
		t.Fatal(err)
	}
	if _, err := c.Preview(ctx, "today", "u1", 1); err == nil {
		t.Fatal("historical preview after fresh publication")
	}
	if p, err := c.Review(ctx, "disable", "fresh", "operator"); err != nil || !p.Paused || p.Generation != 6 {
		t.Fatal(p, err)
	}
	if p, err := c.Review(ctx, "resume", "fresh", "operator"); err != nil || p.Paused || p.Generation != 7 {
		t.Fatal(p, err)
	}
	if _, err := c.Review(ctx, "revoke", "fit", "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Review(ctx, "revoke", "fit", "operator"); err != nil {
		t.Fatal("revoke replay", err)
	}
	if _, err := c.Published(ctx); err == nil {
		t.Fatal("revoked release")
	}
	if _, err := c.Preview(ctx, "today", "u1", 1); err == nil {
		t.Fatal("revoked model preview")
	}
	if _, err := c.Review(ctx, "approve", "fit", "operator"); err == nil {
		t.Fatal("revival")
	}
	reject(stage(predict, "predict", "new"))
}

func TestProductionRequiresTemporalEvidence(t *testing.T) {
	c, g, spec := harness(t)
	prepare := stage(productionSpec(t, c, spec), "prepare", "prepare")
	for _, role := range []string{"input_ref", "grant", "subjects.csv", "subject_history.csv", "catalog_history.csv", "features"} {
		path := filepath.Join(c.Config.Root, role)
		if role == "input_ref" {
			path = filepath.Join(c.Config.Root, prepare[role].(string))
		}
		old := readBytes(t, path)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Submit(t.Context(), encoded(t, prepare)); err == nil || g.launches != 0 {
			t.Fatal(role, "missing artifact")
		}
		write(t, path, old)
	}
	var inputs map[string]inputFile
	path := filepath.Join(c.Config.Root, prepare["input_ref"].(string))
	if err := json.Unmarshal(readBytes(t, path), &inputs); err != nil {
		t.Fatal(err)
	}
	bad := maps.Clone(prepare)
	broken := maps.Clone(inputs)
	event := broken["interactions"]
	event.Ref = "event_empty_known.csv"
	raw := []byte(strings.Join(columns["interactions"], ",") + "\ne,u1,i,study,2026-11-25T00:00:00Z,s1,home,\n")
	event.Digest = digest(raw)
	broken["interactions"] = event
	write(t, filepath.Join(c.Config.Root, event.Ref), raw)
	write(t, filepath.Join(c.Config.Root, "bad_timing"), encoded(t, broken))
	bad["input_ref"], bad["input_digest"] = "bad_timing", digest(encoded(t, broken))
	if _, err := c.Submit(t.Context(), encoded(t, bad)); err == nil || g.launches != 0 {
		t.Fatal("missing event availability")
	}
	f := inputs["interactions"]
	f.Through = f.Through.Add(-1)
	inputs["interactions"] = f
	write(t, path, encoded(t, inputs))
	prepare["input_digest"] = digest(encoded(t, inputs))
	if _, err := c.Submit(t.Context(), encoded(t, prepare)); err == nil || g.launches != 0 {
		t.Fatal("stale watermark")
	}
}

// TestProductionModelReuse 复用日前推了一天的模型，只刷新当天输入投影和预测。
func TestProductionModelReuse(t *testing.T) {
	ctx := t.Context()
	c, g, spec := harness(t)
	day1 := c.Now()
	c.Config.Expires = day1.AddDate(0, 0, 3)
	prepare := stage(productionSpec(t, c, spec), "prepare", "day1_prepare")
	saveRef := func(job object, key, ref string, v any) {
		raw := encoded(t, v)
		write(t, filepath.Join(c.Config.Root, ref), raw)
		job[key+"_ref"], job[key+"_digest"] = ref, digest(raw)
	}
	finish := func(job object) parentRef {
		t.Helper()
		ref := runProduction(t, c, g, job, false)
		if _, err := c.Seal(ctx, []string{ref.Attempt}); err != nil {
			t.Fatal(err)
		}
		return ref
	}
	fit := stage(prepare, "fit", "day1_fit")
	frozen := Strategy{Algorithm: "item_cf", TopK: 7, MaxSessions: 2, MaxItems: 6, MaxPerGroup: 2, PoolSize: 11, CFLimit: 17, FallbackLimit: 19}
	ref, hash, err := c.BindStrategy(ctx, prepare["plan_ref"].(string), prepare["plan_digest"].(string), frozen)
	if err != nil {
		t.Fatal(err)
	}
	fit["plan_ref"], fit["plan_digest"] = ref, hash
	saveRef(fit, "input", "prepared_1", finish(prepare))
	model := finish(fit)
	if _, err := c.Review(ctx, "approve", "day1_fit", "reviewer"); err != nil {
		t.Fatal(err)
	}
	model.Approval, model.Approved = "approved", model.Digest
	yesterday := stage(fit, "predict", "day1_predict")
	saveRef(yesterday, "model", "approved_1", model)
	finish(yesterday)
	day2 := day1.AddDate(0, 0, 1)
	c.Now = func() time.Time { return day2 }
	plan := func(cutoff any) object {
		return object{"template": "course_home_v1", "training_cutoff": cutoff, "as_of": day2, "domain": "course", "grant_ref": c.Config.Grant, "scope_ref": c.Config.FullScope, "feature_ref": c.Config.Feature}
	}
	today := stage(prepare, "prepare", "day2_prepare")
	today["as_of"] = day2
	saveRef(today, "plan", "today_plan", plan(day2))
	var files map[string]inputFile
	if err := json.Unmarshal(readBytes(t, filepath.Join(c.Config.Root, prepare["input_ref"].(string))), &files); err != nil {
		t.Fatal(err)
	}
	for role, f := range files {
		f.Through, f.Received = day2, day2
		if role == "interactions" {
			rows := append(readBytes(t, filepath.Join(c.Config.Root, f.Ref)), []byte("e2,u2,m1,study,2026-12-01T01:00:00Z,s2,home,2026-12-01T01:00:00Z\n")...)
			f.Rows++
			f.Ref, f.Digest = "events_day2.csv", digest(rows)
			write(t, filepath.Join(c.Config.Root, f.Ref), rows)
		}
		files[role] = f
	}
	saveRef(today, "input", "today_input", files)
	bad := maps.Clone(today)
	saveRef(bad, "budget", "small", object{"max_rows": 1, "max_popular_pairs": 200, "max_buckets": 8})
	if _, err := c.Submit(ctx, encoded(t, bad)); err == nil {
		t.Fatal("row budget")
	}
	predict := stage(today, "predict", "day2_predict")
	saveRef(predict, "input", "prepared_2", finish(today))
	saveRef(predict, "model", "approved_1", model)
	if _, err := c.Submit(ctx, encoded(t, predict)); err == nil {
		t.Fatal("stale model cutoff")
	}
	saveRef(predict, "plan", "predict_plan", plan(prepare["as_of"]))
	if _, err := c.Submit(ctx, encoded(t, predict)); err == nil {
		t.Fatal("new day silently changed strategy")
	}
	approved := plan(prepare["as_of"])
	approved["strategy"] = frozen
	saveRef(predict, "plan", "predict_approved", approved)
	bad = maps.Clone(predict)
	saveRef(bad, "budget", "little", object{"max_rows": 3, "max_popular_pairs": 1, "max_buckets": 8})
	if _, err := c.Submit(ctx, encoded(t, bad)); err == nil {
		t.Fatal("pair budget")
	}
	finish(predict)
	c.Config.Expires = day2.Add(time.Hour)
	if _, err := c.Review(ctx, "publish", "day2_predict", "reviewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Review(ctx, "publish", "day1_predict", "reviewer"); err == nil {
		t.Fatal("published older cutoff")
	}
	p, err := c.Published(ctx)
	if err != nil || !p.ValidUntil.Equal(c.Config.Expires) || p.Purpose != "public_replay" || !p.Job.AsOf.Equal(day2) || p.Strategy != frozen {
		t.Fatal(p, err)
	}
	// scope 绑定原始主体投影。刷新兴趣或替换名单需要新的授权登记和模型审批。
	write(t, filepath.Join(c.Config.Root, "subjects.csv"), []byte("user_id,interest_tags\nu1,x\nu2,y\n"))
	if _, err := c.Published(ctx); err == nil {
		t.Fatal("scope changed")
	}
}

// TestRejectReplacedProjections 模拟已完成且校验和自洽的错误执行结果。
// 即使目标与覆盖都换成了同一批未授权键，源投影仍然必须逐项匹配。
func TestRejectReplacedProjections(t *testing.T) {
	for _, what := range []string{"subject", "tags", "catalog", "status"} {
		t.Run(what, func(t *testing.T) {
			ctx := t.Context()
			c, g, spec := harness(t)
			setup := stage(productionSpec(t, c, spec), "prepare", "prepare")
			save := func(job object, ref parentRef, key string) {
				raw := encoded(t, ref)
				name := "parent_" + key
				write(t, filepath.Join(c.Config.Root, name), raw)
				job[key+"_ref"], job[key+"_digest"] = name, digest(raw)
			}
			seal := func(job object) parentRef {
				ref := runProduction(t, c, g, job, false, func(root string, part Part) Part {
					switch part.Role {
					case "targets":
						if what == "subject" {
							return fixturePart(t, root, part.Role, []targetRow{{"u1", "home"}, {"u3", "home"}})
						}
					case "coverage":
						if what == "subject" {
							return fixturePart(t, root, part.Role, []coverageRow{{"u1", 1, "home"}, {"u3", 0, "home"}})
						}
					case "features.user":
						if what == "subject" {
							return fixturePart(t, root, part.Role, []userRow{{"u1", "t"}, {"u3", "c"}})
						}
						if what == "tags" {
							return fixturePart(t, root, part.Role, []userRow{{"u1", "s"}, {"u2", "c"}})
						}
					case "features.item":
						if what == "catalog" || what == "status" {
							replacement := catalogRow{"m2", "x", "x", "1"}
							if what == "catalog" {
								replacement.ID = "m3"
								replacement.Status = "0"
							}
							return fixturePart(t, root, part.Role, []catalogRow{{"m1", "t", "t", "1"}, {"m0", "c", "c", "1"}, replacement})
						}
					}
					return part
				})
				if _, err := c.Seal(ctx, []string{ref.Attempt}); err != nil {
					t.Fatal(err)
				}
				return ref
			}
			data := seal(setup)
			fit := stage(setup, "fit", "fit")
			save(fit, data, "input")
			model := seal(fit)
			if _, err := c.Review(ctx, "approve", "fit", "operator"); err != nil {
				t.Fatal(err)
			}
			model.Approval, model.Approved = "approved", model.Digest
			predict := stage(fit, "predict", "predict")
			save(predict, model, "model")
			seal(predict)
			if _, err := c.Preview(ctx, "predict", "u1", 5); err == nil {
				t.Fatal("tampered preview")
			}
			if _, err := c.Review(ctx, "publish", "predict", "operator"); err == nil {
				t.Fatal("tampered release")
			}
		})
	}
}
