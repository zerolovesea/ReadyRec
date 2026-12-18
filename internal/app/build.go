package app

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/engine"
	"readyrec/internal/store"
)

type buildSpec struct {
	reuse     *engine.BehaviorRef
	DatasetID string `json:"dataset_id"`
	ImportID  string `json:"import_id"`
	Source    string `json:"source_build_id"`
	Mapping   json.RawMessage
	Training  json.RawMessage
	Strategy  json.RawMessage
	Scenes    json.RawMessage
	Observed  time.Time `json:"observed_at"`
	Until     time.Time `json:"valid_until"`
}

func (s *Service) build(ctx context.Context, r Request) (any, error) {
	var b buildSpec
	if json.Unmarshal(r.Body, &b) != nil {
		return nil, invalid("INVALID_RECIPE", "请核对构建参数")
	}
	if len(b.Scenes) == 0 {
		b.Scenes = json.RawMessage("{}")
	}
	strategies, err := engine.ParseStrategies(b.Strategy, b.Scenes)
	if err != nil {
		return nil, err
	}
	needsEvents := false
	for _, st := range strategies {
		for _, branch := range st.Recall {
			if branch.Name == "next_item_v1" && s.Trainer == nil && (b.Source == "" || b.Training != nil) {
				return nil, invalid("TRAINING_UNAVAILABLE", "请先配置并自检 CPU 训练环境")
			}
			if branch.Name == "next_item_v1" || branch.Name == "transition_count" {
				needsEvents = true
			}
		}
	}
	var implicit json.RawMessage
	var plan spec
	return s.submit(ctx, r, "build", func(ctx context.Context, c *sql.Conn, id string) error {
		if b.Source != "" {
			var sourceReport []byte
			err := c.QueryRowContext(ctx, `SELECT dataset_id,report FROM builds WHERE build_id=? AND status='ready' AND catalog_complete=1
 AND NOT EXISTS (SELECT 1 FROM invalidations WHERE resource='build/'||build_id)
 AND (build_id=(SELECT catalog_id FROM workspace) OR build_id=(SELECT build_id FROM builds WHERE status='ready' ORDER BY created_us DESC,build_id DESC LIMIT 1))
 AND NOT EXISTS (SELECT 1 FROM retired WHERE build_id=?)`, b.Source, b.Source).Scan(&b.DatasetID, &sourceReport)
			if err != nil {
				return err
			}
			if needsEvents && b.Training == nil {
				var trainer engine.Trainer
				if s.Trainer != nil {
					trainer = s.Trainer
				}
				b.reuse, err = engine.SelectBehavior(strategies["default"], sourceReport, trainer)
				if err != nil {
					return err
				}
				if b.reuse == nil {
					return invalid("RETRAIN_REQUIRED", "请选择原模型或重新提供训练数据")
				}
				// 将继承的完整参数写进新策略，避免同一工作区将来切换默认模型后误读。
				if b.reuse.Implementation != nil {
					var strategy map[string]json.RawMessage
					if err = json.Unmarshal(b.Strategy, &strategy); err != nil {
						return err
					}
					strategy["next_model"] = b.reuse.Implementation
					b.Strategy, err = json.Marshal(strategy)
					if err != nil {
						return err
					}
				}
				if err = link(ctx, c, "build/"+b.Source, "build/"+id); err != nil {
					return err
				}
			}
		}
		if b.DatasetID != "" {
			var observed, until int64
			var parents string
			err := c.QueryRowContext(ctx, `SELECT observed_us,valid_until_us,parents FROM datasets WHERE dataset_id=? AND protocol=1 AND status='ready'
 AND mode='materialize' AND NOT EXISTS(SELECT 1 FROM invalidations WHERE resource='dataset/'||dataset_id)`, b.DatasetID).Scan(&observed, &until, &parents)
			if errors.Is(err, sql.ErrNoRows) {
				return invalid("CATALOG_REQUIRED", "请选择已成功物化的目录")
			}
			if err != nil {
				return err
			}
			b.Observed, b.Until = time.UnixMicro(observed).UTC(), time.UnixMicro(until).UTC()
			var proofs []evidence
			if err = json.Unmarshal([]byte(parents), &proofs); err != nil {
				return err
			}
			events := false
			for _, e := range proofs {
				if e.Role == "catalog" && e.Complete {
					b.Mapping = e.Mapping
				}
				if e.Role == "events" {
					events = true
				}
			}
			if b.Mapping == nil {
				return invalid("CATALOG_REQUIRED", "物化数据缺少完整目录")
			}
			if needsEvents && !events && b.Training == nil {
				return invalid("EVENTS_REQUIRED", "请提供可用的匿名行为")
			}
		}
		if b.Observed.After(s.Now()) || !b.Until.After(s.Now()) || b.Observed.UnixMicro() >= b.Until.UnixMicro() {
			return invalid("EXPIRED", "请检查目录采集时点与有效期")
		}
		if b.ImportID != "" || b.Training != nil {
			var err error
			implicit, err = b.shortcut()
			if err != nil {
				return err
			}
			if err = json.Unmarshal(implicit, &plan); err != nil {
				return err
			}
			b.DatasetID = store.ID("dataset")
			if err = s.registerData(ctx, c, b.DatasetID, Request{Body: implicit, Actor: r.Actor}, plan, true); err != nil {
				return err
			}
		}
		if err := link(ctx, c, "dataset/"+b.DatasetID, "build/"+id); err != nil {
			return err
		}
		// 在固定测试时钟和微秒内并发创建时仍保留真实受理顺序。
		_, err := c.ExecContext(ctx, `INSERT INTO builds(build_id,dataset_id,status,stage,mapping,strategy,scenes,observed_us,valid_until_us,created_us,actor,idem_key,request_hash)
 VALUES(?,?,'running','prepare',?,?,?,?,?,MAX(?,COALESCE((SELECT MAX(created_us)+1 FROM builds),0)),?,?,?)`,
			id, b.DatasetID, string(b.Mapping), string(b.Strategy), string(b.Scenes), b.Observed.UnixMicro(), b.Until.UnixMicro(), s.Now().UnixMicro(), r.Actor, nullable(r.Key), digest(r.Body))
		return err
	}, func(ctx context.Context, id string) error {
		if implicit != nil {
			if err := s.materialize(ctx, b.DatasetID, plan, implicit, true); err != nil {
				s.fail("dataset", b.DatasetID, err)
				return err
			}
		}
		return s.score(ctx, id, b, plan)
	})
}

// 快捷导入和替换行为统一走数据准备路径，隐式数据版本不占调用者的准备幂等键。
func (b buildSpec) shortcut() (json.RawMessage, error) {
	inputs := []fields{}
	outputs := fields{}
	if b.ImportID != "" {
		inputs = append(inputs, fields{"name": "catalog", "import_id": b.ImportID})
		outputs["catalog"] = fields{"from": "catalog", "mapping": b.Mapping}
	} else {
		outputs["catalog"] = fields{"from_dataset_id": b.DatasetID}
	}
	if b.Training != nil {
		var training struct {
			ImportID string `json:"events_import_id"`
			Mapping  json.RawMessage
		}
		if err := json.Unmarshal(b.Training, &training); err != nil {
			return nil, err
		}
		inputs = append(inputs, fields{"name": "events", "import_id": training.ImportID})
		outputs["events"] = fields{"from": "events", "mapping": training.Mapping}
	}
	return json.Marshal(fields{"mode": "materialize", "inputs": inputs, "outputs": outputs, "observed_at": b.Observed, "valid_until": b.Until})
}

func (s *Service) score(ctx context.Context, id string, b buildSpec, plan spec) error {
	d, _, err := s.snapshot(ctx, b.DatasetID)
	if err != nil {
		return err
	}
	var previous map[string]dataset.Item
	var prior string
	if err = s.db.Read.QueryRowContext(ctx, "SELECT COALESCE(catalog_id,'') FROM workspace").Scan(&prior); err != nil {
		return err
	}
	if prior != "" {
		prev, err := s.index(ctx, prior)
		if err == nil {
			previous = prev.items
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if err = s.progress(ctx, "build", id, "score", 25); err != nil {
		return err
	}
	var result *engine.BuildResult
	if b.reuse != nil {
		result, err = s.remix(ctx, d, b, previous)
	} else {
		result, err = engine.Build(ctx, d, b.Strategy, b.Scenes, previous, s.Trainer)
	}
	if err != nil {
		return err
	}
	if err = s.progress(ctx, "build", id, "save", 85); err != nil {
		return err
	}
	if len(result.Items) != len(d.Items) || len(result.Subjects) != len(d.Subjects) || len(result.Strategies) == 0 || len(d.Items) == 0 {
		return invalid("INVALID_ARTIFACT", "请检查目录和候选覆盖")
	}
	rows := [][]any{}
	for k, item := range d.Items {
		pools, ok := result.Items[k]
		if !ok {
			return invalid("INVALID_ARTIFACT", "存在缺少候选池的物品")
		}
		features, err := json.Marshal(item.Features)
		if err != nil {
			return err
		}
		neighbors, err := json.Marshal(pools)
		if err != nil {
			return err
		}
		behavior, err := json.Marshal(result.Behavior[k])
		if err != nil {
			return err
		}
		rows = append(rows, []any{id, k, item.Title, item.CategoryID, item.GroupID, item.Active, string(features), string(neighbors), string(behavior)})
	}
	if err = s.writeRows(ctx, "INSERT INTO items(build_id,item_id,title,category_id,group_id,is_active,features,neighbors,behavior_pools) VALUES(?,?,?,?,?,?,?,?,?)", rows); err != nil {
		return err
	}
	rows = nil
	for k, pool := range result.Subjects {
		raw, err := json.Marshal(pool)
		if err != nil {
			return err
		}
		rows = append(rows, []any{id, k, string(raw)})
	}
	if err = s.writeRows(ctx, "INSERT INTO subject_results(build_id,subject_key,neighbors) VALUES(?,?,?)", rows); err != nil {
		return err
	}
	report, err := json.Marshal(result.Report)
	if err != nil {
		return err
	}
	subjectHashes := map[string]string{}
	for k, v := range result.Subjects {
		subjectHashes[k] = dataset.Digest(v)
	}
	extra := fields{"subject_hashes": subjectHashes}
	if result.EventStats != nil {
		extra["event_stats"] = result.EventStats
	}
	if b.Training != nil {
		extra["training"] = b.Training
	}
	weights, err := json.Marshal(result.Weights)
	if err != nil {
		return err
	}
	if len(result.Behavior) > 0 {
		extra["behavior_seal"] = s.behaviorSeal(id, b.DatasetID, d, report, weights, result.Behavior)
	}
	training, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	hash := artifactHash(d.Items, result.Items, subjectHashes, b.Strategy, b.Scenes, weights)
	if hash == "" || result.Report["catalog_digest"] != d.CatalogDigest || result.Report["catalog_complete"] != true {
		return invalid("INVALID_ARTIFACT", "目录摘要或覆盖不一致")
	}
	return s.db.Write(ctx, func(c *sql.Conn) error {
		// 构建读取快照后可能有人撤回。旧内存里的候选不能重新封存。
		var orphan bool
		if err := c.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM subject_results s
 WHERE s.build_id=? AND NOT EXISTS (SELECT 1 FROM dataset_rows r WHERE r.dataset_id=? AND r.role='subjects' AND r.row_key=s.subject_key))`, id, b.DatasetID).Scan(&orphan); err != nil {
			return err
		}
		if orphan {
			return denied()
		}
		if err := verifySubjects(ctx, c, b.DatasetID, b.Observed.UnixMicro()); err != nil {
			return err
		}
		if err := store.One(c.ExecContext(ctx, `UPDATE builds SET status='ready',stage='save',progress=100,sha256=?,catalog_complete=1,catalog_digest=?,report=?,training=?,model_blob=?
 WHERE build_id=? AND status='running' AND valid_until_us>? AND NOT EXISTS(SELECT 1 FROM invalidations WHERE resource IN ('dataset/'||dataset_id,'build/'||build_id))`, hash, d.CatalogDigest, string(report), string(training), weights, id, s.Now().UnixMicro())); err != nil {
			return err
		}
		for _, in := range plan.Inputs {
			if _, err := c.ExecContext(ctx, "DELETE FROM uploads WHERE import_id=?", in.ImportID); err != nil {
				return err
			}
		}
		return nil
	})
}

func artifactHash(items map[string]dataset.Item, pools map[string]engine.Pools, subjects map[string]string, strategy, scenes, weights []byte) string {
	return dataset.Digest([]any{items, pools, subjects, digest(strategy), digest(scenes), digest(weights)})
}

// 行为池与融合结果独立存储。把签名、原始顺序、权重、事件和目录绑定到同一工作区，
// 防止跨版本替换原始池。缺少封存证明的早期构建可继续查询，但必须重新训练。
func (s *Service) behaviorSeal(id, datasetID string, d *dataset.Snapshot, report, weights []byte, pools map[string]engine.Pools) string {
	return s.hash("behavior.v1", dataset.Digest([]any{id, datasetID, d.CatalogDigest, d.Events, digest(report), digest(weights), pools}))
}

func (s *Service) remix(ctx context.Context, d *dataset.Snapshot, b buildSpec, previous map[string]dataset.Item) (*engine.BuildResult, error) {
	var report, weightsJSON []byte
	var seal string
	err := s.db.Read.QueryRowContext(ctx, `SELECT report,model_blob,COALESCE(json_extract(training,'$.behavior_seal'),'')
 FROM builds WHERE build_id=? AND dataset_id=? AND catalog_digest=? AND status='ready' AND valid_until_us>?
 AND NOT EXISTS(SELECT 1 FROM invalidations WHERE resource='build/'||build_id)
 AND NOT EXISTS(SELECT 1 FROM retired WHERE retired.build_id=builds.build_id)`, b.Source, b.DatasetID, d.CatalogDigest, s.Now().UnixMicro()).Scan(&report, &weightsJSON, &seal)
	if err != nil {
		return nil, err
	}
	pools := map[string]engine.Pools{}
	rows, err := s.db.Read.QueryContext(ctx, "SELECT item_id,behavior_pools FROM items WHERE build_id=? AND is_active=1", b.Source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var data []byte
		if err = rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		var item engine.Pools
		if json.Unmarshal(data, &item) != nil {
			return nil, invalid("INVALID_ARTIFACT", "原行为池损坏，请重新训练")
		}
		pools[id] = item
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if seal == "" || !hmac.Equal([]byte(seal), []byte(s.behaviorSeal(b.Source, b.DatasetID, d, report, weightsJSON, pools))) {
		return nil, invalid("MODEL_SIGNATURE_MISMATCH", "行为候选、训练记录或权重校验失败，请重新训练")
	}
	var weights map[string][]byte
	if json.Unmarshal(weightsJSON, &weights) != nil {
		return nil, invalid("INVALID_ARTIFACT", "原权重损坏，请重新训练")
	}
	return engine.Remix(ctx, d, b.Strategy, previous, b.reuse, pools, weights)
}
