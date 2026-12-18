package app

import (
	"database/sql"
	"testing"
	"time"

	"readyrec/internal/store"
)

func TestFeedbackSeries(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 17, 8, 19, 5, 123456000, time.UTC)
	ctx := t.Context()
	s := Service{Config: Config{Protocol: 1, FeedbackScenes: []string{"home", "default"}, Now: func() time.Time { return now.In(time.FixedZone("test", 8*3600)) }}}
	snapshot := func(active string) ([]fields, []fields) {
		t.Helper()
		out := fields{}
		if err := s.smallWorkspace(ctx, db.Read, store.Live{Active: active}, out); err != nil {
			t.Fatal(err)
		}
		return out["feedback_summary"].([]fields), out["feedback_series"].([]fields)
	}
	err = db.Write(ctx, func(c *sql.Conn) error {
		for _, d := range []struct {
			id, scene, build, items string
			age                     time.Duration
		}{
			{"expired", "default", "current", "[]", 48 * time.Hour},
			{"first", "default", "current", "[]", 48*time.Hour - time.Microsecond},
			{"yesterday", "default", "current", "[]", 24*time.Hour + time.Microsecond},
			{"boundary", "default", "current", `["1","2"]`, 24 * time.Hour},
			{"now", "default", "current", "[]", 0},
			{"other", "home", "current", "[]", 2 * time.Hour},
			{"disabled", "other", "current", "[]", 0},
			{"previous", "default", "old", "[]", 0},
		} {
			when := now.Add(-d.age)
			if _, err := c.ExecContext(ctx, `INSERT INTO decisions(request_id,build_id,generation,scene,decided_us,expires_us,returned_items) VALUES (?,?,1,?,?,?,?)`, d.id, d.build, d.scene, when.UnixMicro(), when.Add(48*time.Hour).UnixMicro(), d.items); err != nil {
				return err
			}
		}
		for _, e := range []struct {
			id, action, item string
			position, age    int
		}{
			{"first-click", "click", "1", 1, 10},
			{"repeat", "click", "1", 1, 9},
			{"done", "complete", "1", 1, 8},
			{"wrong-position", "play", "1", 2, 7},
			{"too-early", "click", "2", 2, 15},
			{"late-display", "impression", "1", 1, 13},
			{"display", "impression", "2", 2, 14},
		} {
			if _, err := c.ExecContext(ctx, `INSERT INTO feedback(event_id,request_id,action,item_id,position,event_us,received_us,digest) VALUES (?,'boundary',?,?,?,?,?,'hash')`, e.id, e.action, e.item, e.position, now.Add(-time.Duration(e.age)*time.Minute).UnixMicro(), now.UnixMicro()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	summary, hours := snapshot("current")
	if len(summary) != 2 || len(hours) != 96 {
		t.Fatal(len(summary), len(hours))
	}
	for i, v := range hours {
		scene := "default"
		if i >= 48 {
			scene = "home"
		}
		start := now.Add(time.Duration(i%48-48) * time.Hour)
		if v["scene"] != scene || v["build_id"] != "current" || v["start"] != start || v["end"] != start.Add(time.Hour) {
			t.Fatal(i, v)
		}
		if i != 24 && v["ctr"] != nil {
			t.Fatal("无展示时点击率需要留空", v)
		}
	}
	for _, i := range []int{0, 23, 47, 94} {
		if hours[i]["requests"] != int64(1) || hours[i]["empty"] != int64(1) {
			t.Fatal(i, hours[i])
		}
	}
	for k, v := range map[string]int64{"impressions": 2, "clicked_impressions": 1, "completed_impressions": 1, "unmatched": 2} {
		if hours[24][k] != v || summary[0][k] != v {
			t.Fatal(k, v, hours[24], summary[0])
		}
	}
	if hours[24]["ctr"] != 0.5 || summary[0]["requests"] != int64(2) || summary[0]["empty"] != int64(1) || summary[1]["requests"] != int64(1) {
		t.Fatal(hours[24], summary)
	}
	if _, empty := snapshot(""); len(empty) != 0 {
		t.Fatal("无生效构建仍有反馈明细")
	}
	s.FeedbackScenes = nil
	if _, empty := snapshot("current"); len(empty) != 0 {
		t.Fatal("无反馈授权仍有反馈明细")
	}
}
