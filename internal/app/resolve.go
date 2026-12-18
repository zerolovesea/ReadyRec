package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/engine"
	"readyrec/internal/serving"
	"readyrec/internal/store"
)

type index struct {
	id              string
	items           map[string]dataset.Item
	terms           map[string][]string
	refs            map[string][]byte
	build           *engine.BuildResult
	observed, until time.Time
}

// 缓存按构建号区分版本，淘汰不改变在途读者持有的快照。
type indexCache struct {
	mu      sync.Mutex
	entries []*index
}

func (c *indexCache) clear() { c.mu.Lock(); defer c.mu.Unlock(); c.entries = nil }

func (s *Service) index(ctx context.Context, id string) (*index, error) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	for _, v := range s.cache.entries {
		if v.id == id && v.until.After(s.Now()) {
			return v, nil
		}
	}
	var ds, hash string
	var strategy, scenes, weights, training []byte
	var until int64
	err := s.db.Read.QueryRowContext(ctx, `SELECT dataset_id,strategy,scenes,valid_until_us,sha256,model_blob,training FROM builds WHERE build_id=? AND status='ready' AND catalog_complete=1 AND valid_until_us>?`, id, s.Now().UnixMicro()).Scan(&ds, &strategy, &scenes, &until, &hash, &weights, &training)
	if err != nil {
		return nil, err
	}
	d, refs, err := s.snapshot(ctx, ds)
	if err != nil {
		return nil, err
	}
	st, err := engine.ParseStrategies(strategy, scenes)
	if err != nil {
		return nil, err
	}
	b := &engine.BuildResult{Items: map[string]engine.Pools{}, Subjects: map[string]engine.Pools{}, Strategies: st}
	for _, source := range []struct {
		stmt string
		dest map[string]engine.Pools
	}{
		{"SELECT item_id,neighbors FROM items WHERE build_id=?", b.Items},
		{"SELECT subject_key,neighbors FROM subject_results WHERE build_id=?", b.Subjects},
	} {
		rows, err := s.db.Read.QueryContext(ctx, source.stmt, id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var key string
			var body []byte
			var pools engine.Pools
			if err = rows.Scan(&key, &body); err == nil {
				err = json.Unmarshal(body, &pools)
			}
			if err != nil {
				rows.Close()
				return nil, err
			}
			source.dest[key] = pools
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	var meta struct {
		Subjects map[string]string `json:"subject_hashes"`
	}
	if err = json.Unmarshal(training, &meta); err != nil {
		return nil, err
	}
	for k, p := range b.Subjects {
		if meta.Subjects[k] != dataset.Digest(p) {
			return nil, invalid("INVALID_ARTIFACT", "主体候选摘要不符，请重建")
		}
	}
	if len(b.Subjects) != len(d.Subjects) || artifactHash(d.Items, b.Items, meta.Subjects, strategy, scenes, weights) != hash {
		return nil, invalid("INVALID_ARTIFACT", "候选摘要不符，请重建")
	}
	v := &index{id: id, items: d.Items, terms: d.Subjects, refs: refs, build: b, observed: d.ObservedAt, until: time.UnixMicro(until).UTC()}
	s.cache.entries = append([]*index{v}, s.cache.entries[:min(2, len(s.cache.entries))]...)
	return v, nil
}

type readView struct {
	serving.View
	idx    *index
	denied map[string]bool
	live   bool
}

func (s *Service) view(ctx context.Context, requested string) (readView, error) {
	var v readView
	var l store.Live
	var catalog string
	err := s.db.View(ctx, func(q store.Reader) error {
		var err error
		l, err = store.State(ctx, q)
		if err != nil {
			return err
		}
		if requested == "" && (!l.Enabled || !l.Until.After(s.Now())) {
			return unavailable()
		}
		v.live = requested == "" || requested == l.Active
		if v.live {
			v.BuildID, catalog = l.Active, l.Catalog
		} else {
			v.BuildID, catalog = requested, requested
		}
		if err = usable(ctx, q, v.BuildID, catalog); err != nil {
			return err
		}
		v.Blocked = map[string]bool{}
		v.denied = map[string]bool{}
		rows, err := q.QueryContext(ctx, `SELECT scope,entity_id FROM blocks WHERE blocked_us IS NOT NULL OR allow_from_us>(SELECT observed_us FROM builds WHERE build_id=?)`, v.BuildID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var scope, id string
			if err = rows.Scan(&scope, &id); err != nil {
				return err
			}
			if scope == "item" {
				v.Blocked[id] = true
			} else {
				v.denied[id] = true
			}
		}
		return rows.Err()
	})
	if err != nil {
		return v, err
	}
	idx, err := s.index(ctx, v.BuildID)
	if err != nil {
		return v, err
	}
	v.idx = idx
	v.Build = idx.build
	v.Policy = idx.items
	v.Interests = idx.terms
	v.ObservedAt, v.ValidUntil = idx.observed, idx.until
	v.Catalog = v.Policy
	if catalog != v.BuildID {
		latest, err := s.index(ctx, catalog)
		if err != nil {
			return v, err
		}
		v.Catalog = latest.items
		v.SubjectDenied = true
		if latest.until.Before(v.ValidUntil) {
			v.ValidUntil = latest.until
		}
	}
	v.Generation = l.Generation
	v.Enabled = l.Enabled || requested != ""
	return v, nil
}

// 最后一次读取代次与记录决策在同一事务，避免把停荐前的结果写入新代次。
func (s *Service) confirm(ctx context.Context, q store.Reader, v readView, public bool) error {
	l, err := store.State(ctx, q)
	if err != nil {
		return err
	}
	if v.Generation != l.Generation || !s.Now().Before(v.ValidUntil) || public && (!l.Enabled || v.BuildID != l.Active) {
		return store.ErrConflict
	}
	return nil
}

func (s *Service) resolve(ctx context.Context, r Request) (any, error) {
	var preview struct {
		Build  string `json:"build_id"`
		Import string `json:"import_id"`
		Query  json.RawMessage
		Tag    json.RawMessage
	}
	public := r.Op == "recommend"
	if !public {
		if err := json.Unmarshal(r.Body, &preview); err != nil {
			return nil, err
		}
		if preview.Import != "" {
			var kind string
			if err := s.db.Read.QueryRowContext(ctx, "SELECT kind FROM uploads WHERE import_id=?", preview.Import).Scan(&kind); err != nil {
				return nil, err
			}
			if kind != "catalog" {
				return nil, denied()
			}
			t, err := s.readUpload(ctx, preview.Import, kind)
			if err != nil {
				return nil, err
			}
			return dataset.PreviewTags(t, preview.Tag)
		}
		r.Body = preview.Query
	}
	var query serving.Query
	if err := json.Unmarshal(r.Body, &query); err != nil {
		return nil, err
	}
	if query.SubjectID != "" {
		query.SubjectID = s.subjectKey(query.SubjectID)
	}
	for attempt := 0; attempt < 2; attempt++ {
		v, err := s.view(ctx, preview.Build)
		if err != nil {
			if public {
				return nil, unavailable()
			}
			return nil, err
		}
		v.SubjectDenied = v.SubjectDenied || v.denied[query.SubjectID]
		result, err := serving.Resolve(v.View, query, s.Now())
		if err != nil {
			return nil, err
		}
		if public && slices.Contains(s.FeedbackScenes, result.Scene) {
			err = s.db.Write(ctx, func(c *sql.Conn) error {
				if err := s.confirm(ctx, c, v, true); err != nil {
					return err
				}
				return s.record(ctx, c, &result)
			})
			if err != nil && !errors.Is(err, store.ErrConflict) {
				result.RequestID = ""
				err = s.confirm(ctx, s.db.Read, v, true)
			}
		} else {
			err = s.confirm(ctx, s.db.Read, v, public)
		}
		if err != nil {
			continue
		}
		if public {
			return result, nil
		}
		label := "candidate"
		if v.live {
			label = "live"
		}
		return fields{"view": label, "result": result, "details": result.Details, "reason_codes": result.ReasonCodes}, nil
	}
	return nil, unavailable()
}
