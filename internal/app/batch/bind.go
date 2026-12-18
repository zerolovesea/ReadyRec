package batch

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"readyrec/internal/dataset/history"
	"readyrec/internal/engine/course"
	"readyrec/internal/source/local"
	"readyrec/internal/store/batchdb"
)

func feature(p history.Prepare) string {
	s := p.Source
	version := "course-1"
	if s.Key == "number" {
		version = "course-2-binding-revisions"
	}
	return hash(version, s.Domain, s.Entity, s.Key, s.Roles, s.Days, p.Features, p.Samples)
}

func grant(b local.Batch) string {
	return hash(b.Source.Domain, b.Source.Grant, b.Source.Entity, b.Scenes)
}

// training 在比较实验和生产拟合时排除实际批次编号。
func training(f course.Fit, signature string) string {
	f.Plan.DatasetID = ""
	return hash("go-1", f.Plan, f.K, signature)
}

func (s *Service) dataset(ctx context.Context, id string) (batchdb.Row, history.Prepare, local.Batch, error) {
	j, err := batchdb.Read(ctx, s.Store.Read, "dataset", id, true)
	var p history.Prepare
	var b local.Batch
	if err != nil || j.Status != "ready" {
		return j, p, b, problem("INVALID_STATE")
	}
	if json.Unmarshal([]byte(j.Spec), &p) != nil || feature(p) != j.Feature {
		return j, p, b, problem("INVALID_ARTIFACT")
	}
	b, err = local.Lookup(ctx, s.ConfigPath, p)
	if err == nil && p.Source.Evidence == "historical" {
		input := map[string]string{}
		for role := range p.Source.Roles {
			input[role] = b.Files[role].SHA
		}
		if hash(b, input) != j.Input {
			err = problem("INVALID_ARTIFACT")
		}
	}
	if err == nil && grant(b) != j.Grant {
		err = problem("MODEL_SIGNATURE_MISMATCH")
	}
	return j, p, b, err
}

func (s *Service) bind(ctx context.Context, t *task) error {
	gen, err := batchdb.Generation(ctx, s.Store.Read)
	if err != nil {
		return err
	}
	t.Generation = gen
	if t.Kind == "dataset" {
		if err := t.p.Validate(); err != nil {
			return err
		}
		t.source, err = local.Lookup(ctx, s.ConfigPath, t.p)
		if err != nil {
			return err
		}
		t.Feature, t.Grant = feature(t.p), grant(t.source)
		t.At, t.Until = t.p.Source.At.UnixMicro(), t.p.Source.Until.UnixMicro()
		if t.p.Source.Evidence == "historical" && (t.At > t.Created || t.Until <= t.Created) {
			return problem("EXPIRED")
		}
		return nil
	}
	t.Data = t.fit.Plan.DatasetID
	if t.Kind == "build" {
		t.Data = t.pred.Dataset
	}
	d, p, b, err := s.dataset(ctx, t.Data)
	if err != nil {
		return err
	}
	t.p, t.source, t.Feature, t.Grant, t.Until = p, b, d.Feature, d.Grant, d.Until
	if p.Source.Evidence == "historical" && d.Until <= t.Created {
		return problem("EXPIRED")
	}
	if t.Kind == "model" {
		f := t.fit
		if err = f.Validate(p); err != nil {
			return err
		}
		if f.Kind == "experiment" && p.Source.Evidence == "historical" {
			if b.Files["interactions"].Start.After(f.Cutoff.AddDate(0, 0, -p.Source.Days)) {
				return problem("HISTORY_UNPROVEN")
			}
		}
		t.Mode, t.Baseline, t.At, t.K = f.Kind, f.Baseline, f.Cutoff.UnixMicro(), f.K
		t.Training = hash(training(f, t.Feature), d.Input, t.Grant, t.At, f.Kind)
		if t.Baseline != "" {
			base, err := batchdb.Read(ctx, s.Store.Read, "model", t.Baseline, true)
			var prior course.Fit
			if err != nil || base.Mode != "experiment" || base.Status != "ready" || json.Unmarshal([]byte(base.Spec), &prior) != nil ||
				training(f, t.Feature) != training(prior, base.Feature) {
				return problem("MODEL_SIGNATURE_MISMATCH")
			}
			source, baseline, _, err := s.dataset(ctx, base.Data)
			if err != nil || source.Grant != t.Grant || baseline.Source.Evidence != p.Source.Evidence || base.Approval == "revoked" {
				return problem("MODEL_SIGNATURE_MISMATCH")
			}
		}
		return nil
	}
	t.Model = t.pred.Model
	model, err := batchdb.Read(ctx, s.Store.Read, "model", t.Model, true)
	if err != nil || model.Mode != "production" || model.Approval != "approved" || model.Status != "ready" {
		return problem("INVALID_STATE")
	}
	train, fitted, _, err := s.dataset(ctx, model.Data)
	if err != nil || train.Grant != t.Grant || model.Feature != t.Feature || model.At > d.At || json.Unmarshal([]byte(model.Spec), &t.fit) != nil {
		return problem("MODEL_SIGNATURE_MISMATCH")
	}
	if p.Source.Evidence != "historical" || fitted.Source.Evidence != "historical" {
		return problem("HISTORY_UNPROVEN")
	}
	// 当前协议未提供独立的授权续期证明，名单不能越过模型来源的许可期限。
	t.Until = min(d.Until, train.Until)
	if t.Until <= t.Created {
		return problem("EXPIRED")
	}
	if !p.Source.At.Equal(t.pred.At) {
		return problem("INVALID_CUTOFF")
	}
	if !slices.Equal(slices.Sorted(maps.Keys(t.fit.Plan.Scenes)), t.pred.Scenes) {
		return problem("SCENE_SET_MISMATCH")
	}
	for _, scene := range t.fit.Plan.Scenes {
		if t.pred.K > scene.Pool {
			return problem("INVALID_POOL")
		}
	}
	t.At, t.Scenes, t.Roles = d.At, encode(t.fit.Plan.Scenes), encode(p.Source.Roles)
	return nil
}

func (s *Service) review(ctx context.Context, id, actor string, body json.RawMessage) (any, error) {
	var request struct {
		Action   string `json:"action"`
		Digest   string `json:"digest"`
		Expected int64  `json:"expected_generation"`
	}
	if json.Unmarshal(body, &request) != nil || request.Action != "approve" && request.Action != "revoke" {
		return nil, problem("INVALID_ROW")
	}
	m, err := batchdb.Read(ctx, s.Store.Read, "model", id, request.Action == "approve")
	if err != nil {
		return nil, classify(err)
	}
	if m.Status != "ready" || m.Digest != request.Digest || m.Approval == "revoked" {
		return nil, problem("INVALID_STATE")
	}
	status := "revoked"
	if request.Action == "approve" {
		if m.Approval != "pending" || m.Mode != "production" {
			return nil, problem("INVALID_STATE")
		}
		d, p, _, err := s.dataset(ctx, m.Data)
		if err != nil {
			return nil, classify(err)
		}
		if p.Source.Evidence != "historical" {
			return nil, problem("HISTORY_UNPROVEN")
		}
		if d.Until <= s.Now().UnixMicro() {
			return nil, problem("EXPIRED")
		}
		var fit course.Fit
		if json.Unmarshal([]byte(m.Spec), &fit) != nil || fit.Validate(p) != nil || m.Training != hash(training(fit, d.Feature), d.Input, d.Grant, m.At, m.Mode) {
			return nil, problem("MODEL_SIGNATURE_MISMATCH")
		}
		if _, err := s.weights(ctx, id, fit); err != nil {
			return nil, classify(err)
		}
		status = "approved"
	}
	err = s.Store.Write(ctx, func(c *sql.Conn) error {
		n, err := batchdb.Generation(ctx, c)
		if err != nil {
			return err
		}
		if n != request.Expected {
			return problem("STALE_GENERATION")
		}
		now := s.Now().UnixMicro()
		if status == "approved" {
			d, err := batchdb.Read(ctx, c, "dataset", m.Data, true)
			if err != nil || d.Until <= now || d.At > now {
				return problem("EXPIRED")
			}
		}
		return batchdb.Review(ctx, c, m, actor, status, now, n)
	})
	if err != nil {
		return nil, classify(err)
	}
	return s.read(ctx, "model", id)
}

func micros(value string) (int64, error) {
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || at.Nanosecond()%1000 != 0 {
		return 0, problem("INVALID_ROW")
	}
	return at.UnixMicro(), nil
}
