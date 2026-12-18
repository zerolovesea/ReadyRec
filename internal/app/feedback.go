package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/fault"
	"readyrec/internal/feedback"
	"readyrec/internal/serving"
	"readyrec/internal/store"
)

func (s *Service) record(ctx context.Context, c *sql.Conn, res *serving.Result) error {
	items := make([]string, len(res.Items))
	for i, item := range res.Items {
		items[i] = item.ItemID
	}
	ids, err := json.Marshal(items)
	if err != nil {
		return err
	}
	now := s.Now()
	res.RequestID = store.ID("rq")
	return store.One(c.ExecContext(ctx, `INSERT INTO decisions(request_id,build_id,generation,scene,decided_us,expires_us,returned_items)
 SELECT ?,?,?,?,?,?,? WHERE (SELECT COUNT(*) FROM decisions)<1000000`, res.RequestID, res.BuildID, res.Generation, res.Scene, now.UnixMicro(), now.Add(48*time.Hour).UnixMicro(), string(ids)))
}

func (s *Service) ingest(ctx context.Context, r Request) (any, error) {
	if len(s.FeedbackScenes) == 0 {
		return nil, denied()
	}
	var batch struct {
		ID      string `json:"request_id"`
		Session string `json:"session_id"`
		Events  []feedback.Event
	}
	if err := json.Unmarshal(r.Body, &batch); err != nil {
		return nil, err
	}
	if batch.Session != "" {
		batch.Session = s.hash("session", batch.Session)
	}
	now := s.Now()
	duplicates := 0
	mismatch := fault.New(409, "FEEDBACK_CONFLICT", "请检查事件号、实际位置、展示物品与会话是否冲突")
	err := s.db.Write(ctx, func(c *sql.Conn) error {
		var scene string
		var start int64
		var data []byte
		var items []string
		err := c.QueryRowContext(ctx, `SELECT scene,decided_us,returned_items FROM decisions WHERE request_id=? AND expires_us>?`, batch.ID, now.UnixMicro()).Scan(&scene, &start, &data)
		if err != nil {
			return err
		}
		if !slices.Contains(s.FeedbackScenes, scene) {
			return denied()
		}
		if err = json.Unmarshal(data, &items); err != nil {
			return err
		}
		if batch.Session != "" {
			var incompatible bool
			if err = c.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM feedback WHERE request_id=? AND session_key<>?)`, batch.ID, batch.Session).Scan(&incompatible); err != nil {
				return err
			}
			if incompatible {
				return mismatch
			}
		}
		for _, e := range batch.Events {
			if !e.Allowed(items, time.UnixMicro(start), now) {
				return invalid("INVALID_FEEDBACK", "请核对返回物品、展示位置和事件时间")
			}
			hash := dataset.Digest([]any{batch.ID, e.Action, e.Item, e.Position, e.Time.UnixMicro(), batch.Session})
			var saved string
			err := c.QueryRowContext(ctx, "SELECT digest FROM feedback WHERE event_id=?", e.ID).Scan(&saved)
			if err == nil {
				if hash != saved {
					return mismatch
				}
				duplicates++
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			res, err := c.ExecContext(ctx, `INSERT OR IGNORE INTO feedback(event_id,request_id,action,item_id,position,session_key,event_us,received_us,digest)
 VALUES(?,?,?,?,?,?,?,?,?)`, e.ID, batch.ID, e.Action, e.Item, e.Position, nullable(batch.Session), e.Time.UnixMicro(), now.UnixMicro(), hash)
			if err != nil {
				return err
			}
			if err = store.One(res, nil); err != nil {
				return mismatch
			}
		}
		return nil
	})
	return fields{"accepted": len(batch.Events) - duplicates, "duplicates": duplicates}, err
}

type feedbackCounts struct {
	requests, empty, shown, clicked, completed, unmatched int64
}

func (v feedbackCounts) fields(build, scene string, start, end time.Time) fields {
	return fields{"scene": scene, "build_id": build, "start": start, "end": end,
		"requests": v.requests, "empty": v.empty, "impressions": v.shown, "clicked_impressions": v.clicked,
		"completed_impressions": v.completed, "unmatched": v.unmatched}
}

// feedbackWindow 在同一读快照中按决策时刻归因，一次扫描形成 48 个小时和最近 24 小时汇总。
// 每次展示只计一次点击、一次完成。先到的反馈可在对应展示迟到后重新归因。
func feedbackWindow(ctx context.Context, q store.Reader, build, scene string, now time.Time) (fields, []fields, error) {
	var hours [48]feedbackCounts
	start := now.Add(-time.Duration(len(hours)) * time.Hour)
	rows, err := q.QueryContext(ctx, `WITH requests AS (
 SELECT min(47,(d.decided_us-?)/3600000000) AS hour_no,
        json_array_length(d.returned_items)=0 AS empty,
        count(*) FILTER (WHERE a.action='impression') AS shown,
        count(DISTINCT i.event_id) FILTER (WHERE a.action='click') AS clicked,
        count(DISTINCT i.event_id) FILTER (WHERE a.action='complete') AS completed,
        count(a.event_id) FILTER (WHERE i.event_id IS NULL) AS unmatched
 FROM decisions d
 LEFT JOIN feedback a ON a.request_id=d.request_id AND a.received_us<=?
 LEFT JOIN feedback i ON i.request_id=d.request_id AND i.item_id=a.item_id AND i.position=a.position
    AND i.action='impression' AND i.event_us<=a.event_us AND i.received_us<=?
 WHERE d.build_id=? AND d.scene=? AND d.decided_us BETWEEN ? AND ? AND d.expires_us>?
 GROUP BY d.request_id
 )
 SELECT hour_no,count(*),sum(empty),sum(shown),sum(clicked),sum(completed),sum(unmatched)
 FROM requests GROUP BY hour_no`,
		start.UnixMicro(), now.UnixMicro(), now.UnixMicro(), build, scene, start.UnixMicro(), now.UnixMicro(), now.UnixMicro())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var index int
		var v feedbackCounts
		if err := rows.Scan(&index, &v.requests, &v.empty, &v.shown, &v.clicked, &v.completed, &v.unmatched); err != nil {
			return nil, nil, err
		}
		hours[index] = v
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	var day feedbackCounts
	result := make([]fields, len(hours))
	for i, v := range hours {
		begin := start.Add(time.Duration(i) * time.Hour)
		result[i] = v.fields(build, scene, begin, begin.Add(time.Hour))
		result[i]["ctr"] = nil
		if v.shown > 0 {
			result[i]["ctr"] = float64(v.clicked) / float64(v.shown)
		}
		if i >= 24 {
			day.requests += v.requests
			day.empty += v.empty
			day.shown += v.shown
			day.clicked += v.clicked
			day.completed += v.completed
			day.unmatched += v.unmatched
		}
	}
	return day.fields(build, scene, now.Add(-24*time.Hour), now), result, nil
}
