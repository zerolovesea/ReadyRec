package batch

import (
	"context"
	"maps"
	"slices"

	"readyrec/internal/dataset/history"
	"readyrec/internal/store/parts"
)

// measures 单独封存诊断特征，训练器没有读取未来诊断值的入口。
func (s *Service) measures(ctx context.Context, t *task, d dimensions, counts map[string]int, aggregate *history.Counts) error {
	n := t.p.Execution.Buckets
	features, err := s.manifest(ctx, t, "features", n)
	if err != nil {
		return err
	}
	var observations []history.Feature
	for _, f := range t.p.Features {
		if f.Op == "as_of" {
			observations = append(observations, f)
		}
	}
	buckets := make([][]history.Measure, n)
	flush := func(i int) error {
		if err := parts.Append(ctx, features, i, buckets[i], func(v history.Measure) string { return v.Key }); err != nil {
			return err
		}
		buckets[i] = nil
		return nil
	}
	for _, subject := range []bool{false, true} {
		entities := d.catalog
		if subject {
			entities = d.subjects
		}
		for _, id := range slices.Sorted(maps.Keys(entities)) {
			rows := aggregate.Values(subject, id)
			if subject {
				for _, f := range observations {
					v, ok, err := history.Select(d.signals[[2]string{id, f.Feature}], t.At, t.At, f.Mode, f.TTL)
					if err != nil {
						return err
					}
					missing := !ok || v.Value == ""
					if missing {
						if f.Missing == "fail" {
							return problem("MISSING_FEATURE")
						}
						counts["missing_"+f.Name]++
					}
					rows = append(rows, history.Measure{Key: id, Subject: true, At: t.At, Feature: f.Name, Missing: missing, Value: v.Value, Known: v.Known, Observed: v.Start})
				}
			}
			for _, r := range rows {
				if r.Count > 0 {
					counts["nonzero_"+r.Feature]++
				}
			}
			i := t.p.Bucket(id)
			buckets[i] = append(buckets[i], rows...)
			counts["feature_values"] += len(rows)
			if counts["feature_values"] > 5_000_000 {
				return problem("BUDGET_EXCEEDED")
			}
			if len(buckets[i]) >= 1024 {
				if err := flush(i); err != nil {
					return err
				}
			}
		}
	}
	for i := range buckets {
		if err := flush(i); err != nil {
			return err
		}
	}
	return nil
}
