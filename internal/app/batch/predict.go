package batch

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"readyrec/internal/dataset/history"
	"readyrec/internal/engine/course"
	"readyrec/internal/store/batchdb"
	"readyrec/internal/store/parts"
)

type row struct {
	Subject string `parquet:"subject_key"`
	Scene   string `parquet:"scene"`
	Rank    int32  `parquet:"rank_no"`
	Item    string `parquet:"item_id"`
	Reason  string `parquet:"reason"`
}

type coverage struct {
	Scene    string `json:"scene"`
	Total    int    `json:"processed"`
	Nonempty int    `json:"nonempty"`
	Empty    int    `json:"empty"`
	Short    int    `json:"short"`
	Cold     int    `json:"cold"`
	Rows     int    `json:"rows"`
}

func (c *coverage) add(out course.Result, k int) {
	c.Total++
	n := len(out.Items)
	c.Rows += n
	if out.Cold {
		c.Cold++
	}
	if n == 0 {
		c.Empty++
	} else {
		c.Nonempty++
		if n < k {
			c.Short++
		}
	}
}

func key(r row) string { return r.Subject }

func (s *Service) predict(ctx context.Context, t *task) error {
	data, err := s.snapshot(ctx, t)
	if err != nil {
		return err
	}
	catalog, err := data.catalog.at(t.At)
	if err != nil {
		return err
	}
	weights, err := s.weights(ctx, t.Model, t.fit)
	if err != nil {
		return err
	}
	blocked, subjects, err := batchdb.Blocks(ctx, s.Store.Read)
	if err != nil {
		return err
	}
	t.Catalog = hash(t.Feature, t.Grant, catalog)
	index := map[string]*course.Index{}
	stats := make([]coverage, len(t.pred.Scenes))
	for i, scene := range t.pred.Scenes {
		index[scene] = course.NewIndex(catalog, blocked, weights[scene], t.p.Separators())
		stats[i].Scene = scene
	}
	output, err := s.manifest(ctx, t, "results", t.p.Execution.Buckets)
	if err != nil {
		return err
	}
	current := 0
	var chunk []row
	flush := func() error {
		err := parts.Append(ctx, output, current, chunk, key)
		chunk = nil
		return err
	}
	err = data.walk(ctx, t, t.At, func(bucket int, u history.Version, events []history.Event) error {
		if bucket != current || len(chunk) >= 2048 {
			if err := flush(); err != nil {
				return err
			}
			current = bucket
		}
		if allowed, denied := subjects[s.SubjectKey(u.Key)]; denied && (allowed == 0 || u.Known < allowed) {
			return problem("SUBJECT_REVOKED")
		}
		positive := t.p.Positive(events, t.At, t.At, t.fit.Plan.History.Gap)
		for i, name := range t.pred.Scenes {
			out := index[name].Resolve(t.p, t.fit, name, u.Tags, positive, t.pred.K)
			stats[i].add(out, t.pred.K)
			if len(out.Items) == 0 {
				chunk = append(chunk, row{Subject: u.Key, Scene: name, Reason: "NO_ELIGIBLE_ITEMS"})
			}
			for j, id := range out.Items {
				chunk = append(chunk, row{u.Key, name, int32(j + 1), id, out.Reasons[j]})
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err = flush(); err != nil {
		return err
	}
	d, err := batchdb.Read(ctx, s.Store.Read, "dataset", t.Data, true)
	if err != nil {
		return err
	}
	var counts map[string]int
	if json.Unmarshal([]byte(d.Report), &counts) != nil {
		return problem("INVALID_ARTIFACT")
	}
	for _, c := range stats {
		if c.Total != counts["targets"] || c.Total != c.Nonempty+c.Empty {
			return problem("INVALID_ARTIFACT")
		}
	}
	t.Report = encode(stats)
	t.Digest = hash(t.Report, t.Catalog, blocked, subjects)
	return nil
}

type emitList func(subjectID string, items, reasons []string) error

// Verify 在切换指针前核对所有结果片、资格、授权、当前模型及完整覆盖。
func (s *Service) Verify(ctx context.Context, buildID string) error {
	return s.consume(ctx, buildID, "", "", 0, nil)
}

// Export 逐个返回获准的主体和等长的课程、理由。空主体也调用 emit。
// 回调只能写私有暂存区，返回错误或代次变化时调用方必须丢弃全部暂存。
func (s *Service) Export(ctx context.Context, buildID, scene string, topK int, emit func(string, []string, []string) error) error {
	if emit == nil || scene == "" || topK < 1 {
		return problem("INVALID_ROW")
	}
	return s.consume(ctx, buildID, scene, "", topK, emit)
}

func (s *Service) consume(ctx context.Context, id, scene, subject string, k int, emit emitList) error {
	gen, err := batchdb.Generation(ctx, s.Store.Read)
	if err != nil {
		return err
	}
	b, err := batchdb.Read(ctx, s.Store.Read, "build", id, true)
	if err != nil || b.Status != "ready" || !b.Complete || b.Until <= s.Now().UnixMicro() {
		return problem("INVALID_STATE")
	}
	t := &task{Row: b}
	if json.Unmarshal([]byte(b.Spec), &t.pred) != nil {
		return problem("INVALID_ARTIFACT")
	}
	if k > t.pred.K || scene != "" && !slices.Contains(t.pred.Scenes, scene) {
		return problem("SCENE_SET_MISMATCH")
	}
	t.Created = s.Now().UnixMicro()
	if err := s.bind(ctx, t); err != nil {
		return classify(err)
	}
	m, err := parts.Load(ctx, s.Store, "build", b.ID, "results")
	if err != nil {
		return classify(err)
	}
	if m.Len() != t.p.Execution.Buckets {
		return problem("INVALID_ARTIFACT")
	}
	blocked, denied, err := batchdb.Blocks(ctx, s.Store.Read)
	if err != nil {
		return err
	}
	data, err := s.snapshot(ctx, t)
	if err != nil {
		return classify(err)
	}
	catalog, err := data.catalog.at(b.At)
	if err != nil || b.Catalog != hash(t.Feature, t.Grant, catalog) || b.Digest != hash(hash("build", b.Spec), hash(b.Report, b.Catalog, blocked, denied), m.Digest) {
		return problem("INVALID_ARTIFACT")
	}
	if subject == "" {
		if _, err = s.weights(ctx, t.Model, t.fit); err != nil {
			return classify(err)
		}
	}
	var expected []coverage
	if json.Unmarshal([]byte(b.Report), &expected) != nil || len(expected) != len(t.pred.Scenes) {
		return problem("INVALID_ARTIFACT")
	}
	processed, total := map[string]int{}, map[string]int{}
	for i := 0; i < m.Len(); i++ {
		if subject != "" && t.p.Bucket(subject) != i {
			continue
		}
		targets := map[string]int{}
		err = parts.Scan(ctx, data.users, i, func(rows []history.Version) error {
			for _, u := range rows {
				if t.p.Bucket(u.Key) != i {
					return problem("INVALID_ARTIFACT")
				}
				if allowed, ok := denied[s.SubjectKey(u.Key)]; ok && allowed == 0 {
					return problem("SUBJECT_REVOKED")
				}
				targets[u.Key] = 0
			}
			return nil
		})
		if err != nil {
			return classify(err)
		}
		var current row
		var items, reasons []string
		flush := func() error {
			if current.Subject == "" {
				return nil
			}
			n, ok := targets[current.Subject]
			if !ok || n >= len(t.pred.Scenes) || current.Scene != t.pred.Scenes[n] {
				return problem("INVALID_ARTIFACT")
			}
			targets[current.Subject]++
			processed[current.Scene]++
			total[current.Scene] += len(items)
			if emit != nil && current.Scene == scene && (subject == "" || current.Subject == subject) {
				limit := min(k, len(items))
				if err := emit(current.Subject, items[:limit], reasons[:limit]); err != nil {
					return err
				}
			}
			items, reasons = nil, nil
			return nil
		}
		err = parts.Scan(ctx, m, i, func(rows []row) error {
			for _, r := range rows {
				if r.Subject != current.Subject || r.Scene != current.Scene {
					if err := flush(); err != nil {
						return err
					}
				} else if r.Rank == 0 || current.Rank == 0 {
					return problem("INVALID_ARTIFACT")
				}
				current = r
				if r.Rank == 0 && r.Item == "" && r.Reason == "NO_ELIGIBLE_ITEMS" {
					continue
				}
				if int(r.Rank) != len(items)+1 || int(r.Rank) > t.pred.K || !catalog[r.Item].Active || blocked[r.Item] || slices.Contains(items, r.Item) {
					return problem("INVALID_ARTIFACT")
				}
				items = append(items, r.Item)
				reasons = append(reasons, r.Reason)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err := flush(); err != nil {
			return err
		}
		for _, v := range targets {
			if v != len(t.pred.Scenes) {
				return problem("INVALID_ARTIFACT")
			}
		}
	}
	if subject == "" {
		for _, c := range expected {
			if c.Total != processed[c.Scene] || c.Rows != total[c.Scene] {
				return problem("INVALID_ARTIFACT")
			}
		}
	}
	latest, err := batchdb.Generation(ctx, s.Store.Read)
	if err != nil {
		return err
	}
	if gen != latest || b.Until <= s.Now().UnixMicro() {
		return problem("STALE_GENERATION")
	}
	return nil
}

func (s *Service) preview(ctx context.Context, body json.RawMessage) (any, error) {
	var q struct {
		ID      string `json:"build_id"`
		Subject string `json:"subject_id"`
		Scene   string `json:"scene"`
		K       int    `json:"top_k"`
	}
	if json.Unmarshal(body, &q) != nil || q.Subject == "" || q.Scene == "" || q.K < 1 {
		return nil, problem("INVALID_ROW")
	}
	out := []map[string]any{}
	reasons := []string{}
	found := false
	err := s.consume(ctx, q.ID, q.Scene, q.Subject, q.K, func(_ string, items, codes []string) error {
		if found {
			return errors.New("INVALID_ARTIFACT")
		}
		found = true
		for i, id := range items {
			out = append(out, map[string]any{"item_id": id, "rank": i + 1, "reason": codes[i]})
		}
		if len(items) == 0 {
			reasons = append(reasons, "NO_ELIGIBLE_ITEMS")
		} else if len(items) < q.K {
			reasons = append(reasons, "INSUFFICIENT_ELIGIBLE_ITEMS")
		}
		return nil
	})
	if err != nil {
		return nil, classify(err)
	}
	if !found {
		return nil, problem("NOT_FOUND")
	}
	return map[string]any{"build_id": q.ID, "items": out, "reasons": reasons}, nil
}
