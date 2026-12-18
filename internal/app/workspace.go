package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/store"
)

func (s *Service) workspace(ctx context.Context) (any, error) {
	out := fields{}
	err := s.db.View(ctx, func(q store.Reader) error {
		l, err := store.State(ctx, q)
		if err != nil {
			return err
		}
		out["live"] = liveProjection(l)
		candidate, err := store.Candidate(ctx, q, s.Protocol, s.Now())
		if err != nil {
			return err
		}
		out["publishable_id"] = nullable(candidate)
		pending, err := store.Strings(ctx, q, "SELECT delivery_id FROM deliveries WHERE status IN ('pending','staging','committing','unknown') ORDER BY created_us DESC")
		if err != nil {
			return err
		}
		out["pending_delivery_ids"] = pending
		ids, err := store.Strings(ctx, q, "SELECT delivery_id FROM deliveries ORDER BY created_us DESC,delivery_id DESC LIMIT 20")
		if err != nil {
			return err
		}
		deliveries := []json.RawMessage{}
		for _, id := range ids {
			record, err := store.ReadJob(ctx, q, "delivery", id)
			if err != nil {
				return err
			}
			deliveries = append(deliveries, record)
		}
		out["recent_deliveries"] = deliveries
		if s.Protocol == 2 {
			values, err := store.Strings(ctx, q, `SELECT json_object('kind',kind,'id',id,'status',status) FROM (
 SELECT 'datasets' AS kind,dataset_id AS id,status,created_us FROM datasets
 UNION ALL SELECT 'models',model_id,status,created_us FROM models
 UNION ALL SELECT 'builds',build_id,status,created_us FROM builds) ORDER BY created_us DESC,id DESC LIMIT 20`)
			if err != nil {
				return err
			}
			jobs := []json.RawMessage{}
			for _, v := range values {
				jobs = append(jobs, json.RawMessage(v))
			}
			out["recent_jobs"] = jobs
			return nil
		}
		return s.smallWorkspace(ctx, q, l, out)
	})
	return out, err
}

func (s *Service) smallWorkspace(ctx context.Context, q store.Reader, l store.Live, out fields) error {
	var last, ready, data, materialized sql.NullString
	err := q.QueryRowContext(ctx, `SELECT
 (SELECT build_id FROM builds ORDER BY created_us DESC,rowid DESC LIMIT 1),
 (SELECT build_id FROM builds WHERE status='ready' ORDER BY created_us DESC,rowid DESC LIMIT 1),
 (SELECT dataset_id FROM datasets ORDER BY created_us DESC,rowid DESC LIMIT 1),
 (SELECT dataset_id FROM datasets WHERE status='ready' AND mode='materialize' AND valid_until_us>? ORDER BY created_us DESC,rowid DESC LIMIT 1)`, s.Now().UnixMicro()).Scan(&last, &ready, &data, &materialized)
	if err != nil {
		return err
	}
	out["latest_dataset_id"], out["latest_materialized_id"], out["latest_ready_id"] = nullable(data.String), nullable(materialized.String), nullable(ready.String)
	out["latest_build"] = nil
	if last.Valid {
		out["latest_build"], err = store.ReadJob(ctx, q, "build", last.String)
		if err != nil {
			return err
		}
	}
	for kind, key := range map[string]string{"table": "pending_tables", "catalog": "pending_import", "events": "pending_events"} {
		profiles, err := store.Strings(ctx, q, "SELECT profile FROM uploads WHERE kind=? AND expires_us>? ORDER BY created_us DESC,rowid DESC LIMIT 8", kind, s.Now().UnixMicro())
		if err != nil {
			return err
		}
		records := []json.RawMessage{}
		for _, p := range profiles {
			records = append(records, json.RawMessage(p))
		}
		out[key] = nil
		if kind == "table" {
			out[key] = records
		} else if len(records) > 0 {
			out[key] = records[0]
		}
	}
	blocked, err := store.Strings(ctx, q, "SELECT entity_id FROM blocks WHERE scope='item' ORDER BY entity_id")
	if err != nil {
		return err
	}
	out["blocked_ids"] = blocked
	caps := []string{"csv_export", "delivery", "xlsx", "multi_table", "named_scenes", "subject_match", "vector", "transition_count", "table_push"}
	devices := []string{}
	if s.Trainer != nil {
		devices = append(devices, "cpu")
		caps = append(caps, "next_item_v1")
		out["model_catalog"] = s.Trainer.Catalog
	}
	for _, src := range s.sources() {
		driver, _ := src["driver"].(string)
		if driver != "feedback" && !slices.Contains(caps, driver) {
			caps = append(caps, driver)
		}
	}
	out["capabilities"], out["training_devices"] = caps, devices
	out["subject_export_enabled"] = s.SubjectExport
	out["feedback_enabled"] = len(s.FeedbackScenes) > 0
	out["feedback_scenes"] = append([]string{}, s.FeedbackScenes...)
	stats, series := []fields{}, []fields{}
	if l.Active != "" {
		now := s.Now().UTC().Truncate(time.Microsecond)
		scenes := slices.Clone(s.FeedbackScenes)
		slices.Sort(scenes)
		for _, scene := range scenes {
			stat, hours, err := feedbackWindow(ctx, q, l.Active, scene, now)
			if err != nil {
				return err
			}
			stats = append(stats, stat)
			series = append(series, hours...)
		}
	}
	out["feedback_summary"], out["feedback_series"] = stats, series
	return nil
}

func (s *Service) discover(ctx context.Context, r Request) (any, error) {
	switch r.Op {
	case "listSources":
		all := s.sources()
		var opts struct {
			Cursor string
			Limit  int
		}
		if len(r.Body) > 0 {
			if err := json.Unmarshal(r.Body, &opts); err != nil {
				return nil, err
			}
		}
		if opts.Limit == 0 {
			opts.Limit = 20
		}
		offset := 0
		if opts.Cursor != "" {
			n, err := strconv.Atoi(opts.Cursor)
			if err != nil || n < 0 || n > len(all) {
				return nil, invalid("INVALID_CURSOR", "请从第一页重新读取")
			}
			offset = n
		}
		end := min(offset+opts.Limit, len(all))
		var next any
		if end < len(all) {
			next = strconv.Itoa(end)
		}
		return fields{"items": all[offset:end], "next_cursor": next}, nil
	case "listModels":
		models := []fields{}
		for _, name := range []string{"title", "category", "transition_count", "item_cf", "content", "popular"} {
			scope := "v1"
			if name == "item_cf" || name == "content" || name == "popular" {
				scope = "v2"
			}
			runtime, requires := "go", []string{}
			if scope == "v2" && s.spark != nil {
				runtime, requires = "spark", []string{"yarn", "spark"}
			}
			models = append(models, fields{"name": name, "version": 1, "slot": "recall", "runtime": runtime, "scope": scope, "available": scope == "v"+strconv.Itoa(s.Protocol), "requires": requires, "params_schema": fields{}})
		}
		if s.Trainer != nil {
			for _, m := range s.Trainer.Catalog {
				models = append(models, fields{"slot": m["slot"], "name": m["name"], "version": m["version"], "params_schema": m["params_schema"], "scope": "v1", "runtime": "python", "requires": []string{"torch"}, "available": s.Protocol == 1})
			}
		}
		return models, nil
	}
	by := []string{"item"}
	scenes := []string{"default"}
	if s.SubjectExport {
		by = append(by, "subject")
	}
	if s.Protocol == 2 {
		if !s.SubjectExport {
			return []fields{}, nil
		}
		by = []string{"subject"}
		scenes = []string{"home"}
	}
	active, err := store.Strings(ctx, s.db.Read, `SELECT j.key FROM workspace w JOIN builds b ON b.build_id=w.active_id JOIN json_each(b.scenes) j ORDER BY j.key`)
	if err != nil {
		return nil, err
	}
	if len(active) > 0 && s.Protocol == 2 {
		scenes = active
	} else {
		scenes = append(scenes, active...)
	}
	available := []fields{{"sink_id": "local", "driver": "local", "modes": []string{"append"}, "by": by, "scenes": scenes, "max_k": 20}}
	if s.spark != nil {
		available = []fields{}
		if !s.spark.DeliveryAllowed() {
			return available, nil
		}
	}
	// 每次发现都按本工作区许可与当前构建场景收窄，不能放宽部署登记。
	for _, target := range s.Sinks.List() {
		if s.spark != nil {
			if target["sink_id"] != s.spark.SinkID() {
				continue
			}
			target["modes"] = []string{"append"}
		}
		entries, _ := target["by"].([]string)
		entries = slices.DeleteFunc(entries, func(entry string) bool { return !slices.Contains(by, entry) })
		configured, _ := target["scenes"].([]string)
		configured = slices.DeleteFunc(configured, func(scene string) bool { return !slices.Contains(scenes, scene) })
		if len(entries) == 0 || len(configured) == 0 {
			continue
		}
		target["by"] = entries
		target["scenes"] = configured
		available = append(available, target)
	}
	return available, nil
}

var playColumns = []string{"event_id", "session_id", "item_id", "event_time"}

func (s *Service) sources() []fields {
	result := []fields{}
	if s.Protocol == 1 {
		for i, scene := range s.FeedbackScenes {
			name := "plays"
			if i > 0 {
				name += "_" + scene
			}
			result = append(result, fields{"source_id": "local_feedback", "relation": name, "columns": playColumns, "driver": "feedback"})
		}
		if s.Sources != nil {
			result = append(result, s.Sources.List()...)
		}
	}
	return result
}

func (s *Service) sourceAllowed(in input) bool {
	if in.SourceID != "local_feedback" {
		return s.Sources != nil && s.Sources.Allowed(in.SourceID, in.Relation, in.Columns)
	}
	for _, src := range s.sources() {
		if src["source_id"] == in.SourceID && src["relation"] == in.Relation && slices.Equal(in.Columns, playColumns) {
			return true
		}
	}
	return false
}

func (s *Service) feedbackScene(relation string) string {
	if relation == "plays" {
		return s.FeedbackScenes[0]
	}
	return relation[len("plays_"):]
}

func (s *Service) readSource(ctx context.Context, in input, at time.Time) (*dataset.Table, error) {
	if !s.sourceAllowed(in) || in.SourceID != "local_feedback" {
		return nil, denied()
	}
	if at.IsZero() {
		at = s.Now()
	}
	scene := s.feedbackScene(in.Relation)
	// 仅当展示和播放在观察时点都已经到达，才是可用于训练的正反馈。
	rows, err := s.db.Read.QueryContext(ctx, `SELECT f.event_id,f.session_key,f.item_id,f.event_us FROM feedback f
 JOIN decisions d ON d.request_id=f.request_id JOIN feedback i ON i.request_id=f.request_id AND i.item_id=f.item_id AND i.position=f.position
 WHERE i.action='impression' AND f.action='play' AND i.event_us<=f.event_us AND f.session_key IS NOT NULL AND d.scene=?
 AND f.event_us>=? AND f.event_us<? AND f.received_us<=? AND i.received_us<=? ORDER BY f.event_us,f.event_id LIMIT 10001`,
		scene, at.Add(-24*time.Hour).UnixMicro(), at.UnixMicro(), at.UnixMicro(), at.UnixMicro())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	t := &dataset.Table{Columns: playColumns, ObservedAt: at}
	for rows.Next() {
		var event, session, item string
		var us int64
		if err = rows.Scan(&event, &session, &item, &us); err != nil {
			return nil, err
		}
		t.Rows = append(t.Rows, dataset.Row{Number: len(t.Rows) + 2, Values: []dataset.Cell{{Value: event}, {Value: session}, {Value: item}, {Value: time.UnixMicro(us).UTC().Format(time.RFC3339Nano)}}})
	}
	return t, rows.Err()
}
