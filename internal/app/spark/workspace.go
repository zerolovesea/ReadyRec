package spark

import (
	"context"
	"os"

	"readyrec/internal/sink"
	"readyrec/internal/store"
)

// DeliveryAllowed 限制目标发现与任务创建的入口，交付时还会复核代次和签名。
func (s *Service) DeliveryAllowed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.profile
	if s.live.Active != "" {
		b, err := s.read(s.ctx, s.live.Active)
		if err != nil || b.Kind != "build" || !b.strategy().Valid() {
			return false
		}
	}
	// 允许按目标上限截断，发现时只要求至少可交付一条，创建时校验实际 K。
	if !s.current(s.ctx) || !s.sinks.Allowed(sink.Spec{Sink: p.SinkID, Date: p.Date, By: "subject", Scene: "home", Mode: "append", K: 1}) {
		return false
	}
	return p.Purpose == "recommendation" || p.Purpose == "public_replay" &&
		s.sinks.ReplayTarget(p.SinkID, s.coord.Config.WorkerRoot+"/deliveries")
}

func (s *Service) hiveTargets() []fields {
	if os.Getenv("RR_SUBJECT_EXPORT") != "true" || s.live.Frozen || !s.current(s.ctx) {
		return []fields{}
	}
	root := ""
	if s.profile.Purpose == "public_replay" {
		root = s.coord.Config.WorkerRoot + "/deliveries"
	}
	return s.sinks.HiveTargets(s.profile.SinkID, s.coord.Config.Queue, root)
}

func (s *Service) authorizedTarget(id string) bool {
	if id == s.profile.SinkID {
		return true
	}
	for _, target := range s.hiveTargets() {
		if target["sink_id"] == id {
			return true
		}
	}
	return false
}

func publicID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

func (s *Service) liveView() fields {
	var until any
	enabled := false
	if s.live.Active != "" {
		until = s.until
		if s.live.Enabled && s.live.Pending == nil && s.live.Active == s.live.Catalog {
			_, err := s.ready(s.ctx, s.live.Active, "build")
			enabled = err == nil
		}
	}
	return fields{
		"active_id": publicID(s.live.Active), "previous_id": publicID(s.live.Previous),
		"catalog_id": publicID(s.live.Catalog), "generation": s.live.Generation, "valid_until": until,
		"enabled": enabled, "projection_invalidated": s.live.Frozen,
	}
}

// candidate 只允许当前部署、已审批模型和完整构建。旧版恢复只能通过回退操作。
func (s *Service) candidate(ctx context.Context) string {
	if !s.until.After(s.now()) {
		return ""
	}
	var id string
	err := s.db.Read.QueryRowContext(ctx, `SELECT b.id FROM spark_api_jobs AS b
 JOIN spark_api_jobs AS m ON json_extract(b.doc,'$.Model')=m.id
 WHERE b.kind='build' AND b.status='ready' AND m.kind='model' AND m.status='ready'
 AND json_extract(m.doc,'$.Approval')='approved' AND json_extract(m.doc,'$.Binding')=?
 AND json_extract(b.doc,'$.Binding')=? AND COALESCE(json_extract(b.doc,'$.Retired'),0)=0
 AND b.rowid>MAX(COALESCE((SELECT rowid FROM spark_api_jobs WHERE id=?),0),?)
 ORDER BY b.rowid DESC LIMIT 1`, s.binding, s.binding, s.live.Catalog, s.live.BuildFloor).Scan(&id)
	if err != nil {
		return ""
	}
	if _, err := s.ready(ctx, id, "build"); err != nil {
		return ""
	}
	return id
}

// workspace 只返回逻辑配置和资源投影，审核账号、命令、物理地址和作业封套留在数据域内。
func (s *Service) workspace(ctx context.Context) (any, error) {
	p := s.profile
	jobs, deliveries := []fields{}, []fields{}
	pending, err := store.Strings(ctx, s.db.Read, `SELECT id FROM spark_api_jobs WHERE kind='delivery'
 AND json_extract(doc,'$.Binding')=? AND status IN ('pending','staging','committing','unknown')
 ORDER BY rowid DESC LIMIT 1024`, s.binding)
	if err != nil {
		return nil, err
	}
	for _, isDelivery := range []bool{false, true} {
		ids, err := store.Strings(ctx, s.db.Read, `SELECT id FROM spark_api_jobs WHERE (kind='delivery')=?
 AND json_extract(doc,'$.Binding')=? ORDER BY rowid DESC LIMIT 20`, isDelivery, s.binding)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			j, err := s.read(ctx, id)
			if err != nil {
				return nil, err
			}
			if isDelivery {
				deliveries = append(deliveries, j.response())
			} else {
				jobs = append(jobs, fields{"id": j.ID, "kind": j.Kind + "s", "status": j.Status})
			}
		}
	}
	return fields{
		"live": s.liveView(), "publishable_id": publicID(s.candidate(ctx)),
		"recent_jobs": jobs, "recent_deliveries": deliveries, "pending_delivery_ids": pending,
		"spark": fields{"name": p.Name, "prepare": p.Prepare, "plan": p.Plan, "purpose": p.Purpose,
			"sink_id": p.SinkID, "hive_targets": s.hiveTargets(), "queue": s.coord.Config.Queue, "business_date": p.Date},
	}, nil
}
