package delivery

import (
	"context"
	"net/http"
	"runtime"
	"time"

	"readyrec/internal/studio/core"
)

// RegisterContext adds the local worker lifecycle. Stop waits for any in-flight
// transaction, so the owner can safely close the SQLite store after shutdown.
func RegisterContext(parent context.Context, m *http.ServeMux, store *core.Store) func() {
	ctx, cancel := context.WithCancel(parent)
	app := &service{store: store, bg: ctx, input: readApproved, verifySource: verifyApproved, memo: map[string]batch{}}
	app.register(m)
	app.workers.Add(1)
	go func() {
		defer app.workers.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				app.monitor(ctx)
			}
		}
	}()
	return func() {
		app.mu.Lock()
		cancel()
		app.mu.Unlock()
		app.workers.Wait()
	}
}

type scope struct{ project, id string }

func (a *service) recoverConsumers() {
	rows, err := a.store.DB.QueryContext(a.bg, `SELECT project,id FROM resources WHERE kind='event_consumer'
 AND json_extract(CAST(body AS TEXT),'$.paused')=0
 AND json_extract(CAST(body AS TEXT),'$.last_seq')>json_extract(CAST(body AS TEXT),'$.committed_seq')`)
	if err != nil {
		return
	}
	var pending []scope
	for rows.Next() {
		var v scope
		if rows.Scan(&v.project, &v.id) == nil {
			pending = append(pending, v)
		}
	}
	rows.Close()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, v := range pending {
		a.kick(v.project, v.id)
	}
}

// Called with the service lock. An idle queue has no goroutine. Publication,
// service-key rotation, withdrawal and the next commit share one lock.
func (a *service) kick(p, id string) {
	if a.bg.Err() != nil || a.working[id] {
		return
	}
	a.working[id] = true
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		attempts := 0
		for {
			a.mu.Lock()
			more, err := a.nextInput(p, id)
			if !more || a.bg.Err() != nil {
				delete(a.working, id)
				a.mu.Unlock()
				return
			}
			if err == nil {
				attempts = 0
				a.mu.Unlock()
				runtime.Gosched()
				continue
			}
			attempts++
			if attempts >= 3 {
				var c consumer
				if a.store.Get(a.bg, p, "event_consumer", id, &c) == nil {
					c.Paused = true
					c.Fault = "commit_failed"
					c.Revision++
					c.Updated = time.Now().UTC()
					_ = a.store.Put(a.bg, p, "event_consumer", id, c)
				}
				delete(a.working, id)
				a.mu.Unlock()
				return
			}
			a.mu.Unlock()
			time.Sleep(time.Duration(attempts) * 50 * time.Millisecond)
		}
	}()
}
func (a *service) nextInput(p, id string) (bool, error) {
	var c consumer
	if err := a.store.Get(a.bg, p, "event_consumer", id, &c); err != nil {
		return true, err
	}
	if c.Paused || c.Checkpoint >= c.Offset {
		return false, nil
	}
	s, err := a.load(a.bg, p)
	if err != nil {
		return true, err
	}
	if err = s.consume(c, c.Checkpoint+1, false); err != nil {
		return true, err
	}
	return c.Checkpoint+1 < c.Offset, nil
}

// Assess enabled local rules even when the reports page is closed. Evaluation
// uses observations already in the project. No delivery target is contacted.
func (a *service) monitor(ctx context.Context) {
	rows, err := a.store.DB.QueryContext(ctx, `SELECT DISTINCT project FROM resources
 WHERE kind='alert_rule' AND json_extract(CAST(body AS TEXT),'$.enabled')=1`)
	if err != nil {
		return
	}
	var projects []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			projects = append(projects, p)
		}
	}
	rows.Close()
	for _, p := range projects {
		if ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		s, err := a.load(ctx, p)
		var rules []alertRule
		if err == nil {
			err = a.store.List(ctx, p, "alert_rule", &rules)
		}
		if err == nil {
			err = s.evaluateAlerts(rules, time.Now().UTC())
		}
		// Record only the time and outcome, never source rows or secrets.
		_ = a.store.Put(ctx, p, "alert_monitor", "last", map[string]any{"checked_at": time.Now().UTC(), "ok": err == nil})
		a.mu.Unlock()
	}
}
