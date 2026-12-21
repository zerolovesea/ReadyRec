package trainer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"readyrec/internal/studio/core"
)

var errPage = errors.New("invalid run page")

// A cursor is the last immutable run ID. Resolve its timestamp in this project,
// so a tied timestamp or a new submission cannot shift the next page.
func runPage(ctx context.Context, s *core.Store, p, cursor string, limit int) ([]Run, string, error) {
	query := "SELECT body FROM resources WHERE project=? AND kind='run'"
	args := []any{p}
	if cursor != "" {
		var created int64
		err := s.DB.QueryRowContext(ctx, "SELECT created_us FROM resources WHERE project=? AND kind='run' AND id=?", p, cursor).Scan(&created)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", errPage
		}
		if err != nil {
			return nil, "", err
		}
		query += " AND (created_us,id)<(?,?)"
		args = append(args, created, cursor)
	}
	rows, err := s.DB.QueryContext(ctx, query+" ORDER BY created_us DESC,id DESC LIMIT ?", append(args, limit+1)...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	items := make([]Run, 0, limit)
	for rows.Next() {
		if len(items) == limit {
			return items, items[limit-1].ID, nil
		}
		var b []byte
		var run Run
		if err := rows.Scan(&b); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(b, &run); err != nil {
			return nil, "", err
		}
		items = append(items, run)
	}
	return items, "", rows.Err()
}

func (v *service) listRuns(w http.ResponseWriter, r *http.Request) {
	q, ctx, p := r.URL.Query(), r.Context(), r.PathValue("project_id")
	bad := func() { core.Error(w, 400, "INVALID_PAGE", "请检查实验分页参数或返回第一页。") }
	var items []Run
	var next string
	var err error
	summary := false
	switch {
	case q.Has("ids"):
		ids := strings.Split(q.Get("ids"), ",")
		if len(ids) > 50 || q.Has("limit") || q.Has("cursor") {
			bad()
			return
		}
		items = make([]Run, 0, len(ids))
		for _, id := range ids {
			var run Run
			if err = v.store.Get(ctx, p, "run", id, &run); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					bad()
					return
				}
				break
			}
			run.Logs = []string{}
			items = append(items, run)
		}
	case q.Has("limit") || q.Has("cursor"):
		limit := 50
		if q.Has("limit") {
			limit, err = strconv.Atoi(q.Get("limit"))
			if err != nil || limit < 1 || limit > 200 {
				bad()
				return
			}
		}
		items, next, err = runPage(ctx, v.store, p, q.Get("cursor"), limit)
		if errors.Is(err, errPage) {
			bad()
			return
		}
		summary = true
		for i := range items {
			run := &items[i]
			run.Elapsed, run.Logs, run.Forest, run.Trials = nil, []string{}, nil, nil
			for k, values := range run.Metrics {
				if !strings.HasPrefix(k, "test/") || len(values) == 0 {
					delete(run.Metrics, k)
				} else {
					run.Metrics[k] = values[len(values)-1:]
				}
			}
		}
	default:
		// Preserve the original response for consumers of the full history.
		items, err = Runs(ctx, v.store, p)
	}
	if err == nil && (summary || q.Has("ids")) {
		err = resolveCohorts(ctx, v.store, p, items)
	}
	if err != nil {
		internal(w)
		return
	}
	core.JSON(w, 200, map[string]any{"items": items, "as_of": time.Now().UTC(), "next_cursor": next, "summary": summary})
}
