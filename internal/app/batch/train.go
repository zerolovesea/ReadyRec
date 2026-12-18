package batch

import (
	"context"
	"maps"
	"math"
	"slices"

	"readyrec/internal/dataset/history"
	"readyrec/internal/engine/course"
	"readyrec/internal/store/batchdb"
	"readyrec/internal/store/parts"
)

type snapshot struct {
	catalog       versions
	users, events *parts.Manifest
}

func (s *Service) snapshot(ctx context.Context, t *task) (snapshot, error) {
	x := snapshot{catalog: versions{}}
	catalog, err := parts.Load(ctx, s.Store, "dataset", t.Data, "catalog")
	if err != nil {
		return x, err
	}
	err = parts.Scan(ctx, catalog, 0, func(rows []history.Version) error {
		for _, v := range rows {
			x.catalog[v.Key] = append(x.catalog[v.Key], v)
		}
		return nil
	})
	if err != nil {
		return x, err
	}
	x.users, err = parts.Load(ctx, s.Store, "dataset", t.Data, "subjects")
	if err != nil {
		return x, err
	}
	x.events, err = parts.Load(ctx, s.Store, "dataset", t.Data, "interactions")
	if err != nil {
		return x, err
	}
	if x.users.Len() != t.p.Execution.Buckets || x.events.Len() != x.users.Len() {
		return x, problem("INVALID_ARTIFACT")
	}
	return x, nil
}

// walk 先读齐同一主体全部分片，再按业务时间排序。当前无行为的主体同样回调。
func (x snapshot) walk(ctx context.Context, t *task, at int64, visit func(int, history.Version, []history.Event) error) error {
	for i := 0; i < x.users.Len(); i++ {
		users := versions{}
		err := parts.Scan(ctx, x.users, i, func(rows []history.Version) error {
			for _, v := range rows {
				if t.p.Bucket(v.Key) != i {
					return problem("INVALID_ARTIFACT")
				}
				users[v.Key] = append(users[v.Key], v)
			}
			return nil
		})
		if err != nil {
			return err
		}
		events := map[string][]history.Event{}
		err = parts.Scan(ctx, x.events, i, func(rows []history.Event) error {
			for _, e := range rows {
				if users[e.Subject] == nil {
					return problem("INVALID_ARTIFACT")
				}
				if len(events[e.Subject]) >= 100_000 {
					return problem("BUDGET_EXCEEDED")
				}
				events[e.Subject] = append(events[e.Subject], e)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, id := range slices.Sorted(maps.Keys(users)) {
			if err := ctx.Err(); err != nil {
				return err
			}
			u, ok, err := history.Select(users[id], at, at, "state", 0)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			history.Order(events[id])
			if err := visit(i, u, events[id]); err != nil {
				return err
			}
		}
	}
	return nil
}

func weightKey(w course.Weight) string { return w.Seed }

func (s *Service) train(ctx context.Context, t *task) error {
	data, err := s.snapshot(ctx, t)
	if err != nil {
		return err
	}
	items, err := data.catalog.at(t.At)
	if err != nil {
		return err
	}
	blocked, _, err := batchdb.Blocks(ctx, s.Store.Read)
	if err != nil {
		return err
	}
	scenes := slices.Sorted(maps.Keys(t.fit.Plan.Scenes))
	weights, err := s.manifest(ctx, t, "neighbors", len(scenes))
	if err != nil {
		return err
	}
	report := map[string]course.Report{}
	for i, name := range scenes {
		trainer := course.NewTrainer(t.fit.Plan.Scenes[name])
		err = data.walk(ctx, t, t.At, func(_ int, _ history.Version, events []history.Event) error {
			train := t.p.Positive(events, t.At, t.At, t.fit.Plan.History.Gap)
			return trainer.Add(train, t.p.Samples.History, items)
		})
		if err != nil {
			return err
		}
		rows, stats := trainer.Finish(name)
		if err = parts.Append(ctx, weights, i, rows, weightKey); err != nil {
			return err
		}
		r := course.Report{Metrics: stats}
		if t.fit.Kind == "experiment" {
			split := t.fit.Plan.Split
			valid, err := evaluate(ctx, t, data, rows, name, blocked, t.At, split.Valid.UnixMicro(), split.Valid.UnixMicro())
			if err != nil {
				return err
			}
			test, err := evaluate(ctx, t, data, rows, name, blocked, split.Valid.UnixMicro(), split.Test.UnixMicro(), split.Complete.UnixMicro())
			if err != nil {
				return err
			}
			for key, value := range valid.Metrics {
				test.Metrics["valid_"+key] = value
			}
			test.Metrics["valid_eligible"] = float64(valid.Eligible)
			maps.Copy(test.Metrics, stats)
			r = test
		}
		report[name] = r
	}
	t.Report = encode(report)
	t.Digest = hash(t.Training, t.Report)
	return nil
}

func evaluate(ctx context.Context, t *task, data snapshot, weights []course.Weight, scene string, blocked map[string]bool, at, end, known int64) (course.Report, error) {
	items, err := data.catalog.at(at)
	if err != nil {
		return course.Report{}, err
	}
	index := course.NewIndex(items, blocked, weights, t.p.Separators())
	var result course.Evaluation
	err = data.walk(ctx, t, at, func(_ int, user history.Version, events []history.Event) error {
		prior := t.p.Positive(events, at, at, t.fit.Plan.History.Gap)
		ranked := index.Resolve(t.p, t.fit, scene, user.Tags, prior, t.fit.K)
		answers := t.p.PositiveBetween(events, at, end, known, t.fit.Plan.History.Gap)
		result.Observe(t.p, scene, t.fit.K, at, prior, answers, items, blocked, ranked)
		return nil
	})
	return result.Finish(t.fit.K), err
}

func (s *Service) weights(ctx context.Context, id string, f course.Fit) (map[string][]course.Weight, error) {
	files, err := parts.Load(ctx, s.Store, "model", id, "neighbors")
	if err != nil {
		return nil, err
	}
	model, err := batchdb.Read(ctx, s.Store.Read, "model", id, true)
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(f.Plan.Scenes))
	if files.Len() != len(names) || model.Digest != hash(hash("model", model.Spec), hash(model.Training, model.Report), files.Digest) {
		return nil, problem("INVALID_ARTIFACT")
	}
	loaded := map[string][]course.Weight{}
	for i, scene := range names {
		err := parts.Scan(ctx, files, i, func(rows []course.Weight) error {
			for _, w := range rows {
				if w.Scene != scene || w.Item == "" || w.Score <= 0 || math.IsNaN(w.Score) || math.IsInf(w.Score, 0) {
					return problem("INVALID_ARTIFACT")
				}
			}
			loaded[scene] = append(loaded[scene], rows...)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return loaded, nil
}
