package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"readyrec/internal/fault"
	"readyrec/internal/serving"
	"readyrec/internal/sink"
	"readyrec/internal/store"
)

func (s *Service) local() sink.Local { return sink.Local{Root: filepath.Join(s.db.Dir, "outbox")} }

func (s *Service) sinkHash(id string) string {
	if id == "local" {
		return digest([]byte(s.local().Root))
	}
	return s.Sinks.ConfigHash(id)
}

func (s *Service) allowsDelivery(spec sink.Spec) bool {
	if spec.HiveDateFormat != "" || spec.By == "subject" && !s.SubjectExport || s.Protocol == 2 && spec.By != "subject" {
		return false
	}
	if spec.Sink == "local" {
		return spec.Mode == "append"
	}
	return s.Sinks.Allowed(spec)
}

func (s *Service) checkDelivery(ctx context.Context, q store.Reader, spec sink.Spec) (store.Live, error) {
	l, err := store.State(ctx, q)
	if err != nil {
		return l, err
	}
	if !s.allowsDelivery(spec) {
		return l, denied()
	}
	if !l.Enabled || l.Generation != spec.Generation || l.Active != spec.Build || !l.Until.After(s.Now()) || spec.By == "subject" && l.Active != l.Catalog {
		return l, conflict()
	}
	if s.Protocol == 2 {
		// 以受信批次的业务时区为准，客户端传来的等价 UTC 时间不能改变目标分区日期。
		var date string
		var limit int
		var allowed bool
		err := q.QueryRowContext(ctx, `SELECT substr(json_extract(d.spec,'$.source.as_of'),1,10),
   json_extract(b.strategy,'$.top_k'), EXISTS(SELECT 1 FROM json_each(b.scenes) WHERE key=?)
   FROM builds b JOIN datasets d ON d.dataset_id=b.dataset_id WHERE b.build_id=? AND d.protocol=2`, spec.Scene, l.Active).Scan(&date, &limit, &allowed)
		if err != nil {
			return l, err
		}
		if spec.Date != date {
			return l, invalid("INVALID_DATE", "请使用批次截止时刻所属的业务日期")
		}
		if !allowed || spec.K > limit {
			return l, invalid("INVALID_SCOPE", "请使用已发布的场景，数量不能超过构建值")
		}
	}
	if s.Protocol == 1 {
		var found bool
		err = q.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM builds b, json_each(json_patch(b.scenes,json_object('default',json(b.strategy)))) j
 WHERE b.build_id=? AND j.key=? AND (?='item' OR (
 json_type(j.value,'$.interest_feature')='text' AND EXISTS(SELECT 1 FROM subject_results sr WHERE sr.build_id=b.build_id))))`, spec.Build, spec.Scene, spec.By).Scan(&found)
		if err != nil {
			return l, err
		}
		if !found {
			return l, invalid("INVALID_SCOPE", "场景或查询入口未配置，请检查已发布的策略")
		}
	}
	return l, usable(ctx, q, l.Active, l.Catalog)
}

func (s *Service) delivery(ctx context.Context, r Request) (any, error) {
	var spec sink.Spec
	if json.Unmarshal(r.Body, &spec) != nil || !s.allowsDelivery(spec) {
		return nil, denied()
	}
	// 同键重放也必须核对目标授权与物理范围，避免配置更换后误认原交付。
	var prior string
	err := s.db.Read.QueryRowContext(ctx, "SELECT config_hash FROM deliveries WHERE actor=? AND idem_key=? AND sink_id=?", r.Actor, r.Key, spec.Sink).Scan(&prior)
	if err == nil && prior != s.sinkHash(spec.Sink) {
		return nil, conflict()
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var b sink.Batch
	return s.submit(ctx, r, "delivery", func(ctx context.Context, c *sql.Conn, id string) error {
		l, err := s.checkDelivery(ctx, c, spec)
		if err != nil {
			return err
		}
		var pending bool
		if err = c.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM deliveries WHERE sink_id=? AND status IN ('pending','staging','committing','unknown'))", spec.Sink).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return busy()
		}
		b = sink.Batch{ID: id, Spec: spec, Until: l.Until, CatalogID: l.Catalog, ConfigHash: s.sinkHash(spec.Sink)}
		if err = link(ctx, c, "build/"+l.Active, "delivery/"+id); err != nil {
			return err
		}
		now := s.Now().UnixMicro()
		_, err = c.ExecContext(ctx, `INSERT INTO deliveries(delivery_id,actor,idem_key,request_hash,sink_id,config_hash,build_id,generation,spec,status,created_us,updated_us)
 VALUES(?,?,?,?,?,?,?,?,?,'pending',?,?)`, id, r.Actor, r.Key, digest(r.Body), spec.Sink, b.ConfigHash, l.Active, l.Generation, string(r.Body), now, now)
		return err
	}, func(ctx context.Context, id string) error { return s.dispatch(ctx, b) })
}

func (s *Service) dispatch(ctx context.Context, b sink.Batch) error {
	if err := s.db.Write(ctx, func(c *sql.Conn) error {
		if _, err := s.checkDelivery(ctx, c, b.Spec); err != nil {
			return err
		}
		return store.One(c.ExecContext(ctx, "UPDATE deliveries SET status='staging',updated_us=? WHERE delivery_id=? AND status='pending'", s.Now().UnixMicro(), b.ID))
	}); err != nil {
		return err
	}
	target := s.local()
	err := target.Stage(ctx, &b, func(emit sink.Emit) error {
		if s.Protocol == 2 {
			return s.batch.Export(ctx, b.Spec.Build, b.Spec.Scene, b.Spec.K, emit)
		}
		view, err := s.view(ctx, "")
		if err != nil {
			return err
		}
		return s.each(ctx, view, b.Spec.By, b.Spec.Scene, b.Spec.K, emit)
	})
	if err != nil {
		return err
	}
	// 暂存完成前尚未向接收方写入。仅删除本次创建且明确未提交的文件。
	discard := true
	defer func() {
		if discard {
			os.RemoveAll(filepath.Join(target.Root, b.ID))
		}
	}()
	err = s.db.Write(ctx, func(c *sql.Conn) error {
		if _, err := s.checkDelivery(ctx, c, b.Spec); err != nil {
			return err
		}
		return store.One(c.ExecContext(ctx, `UPDATE deliveries SET status='committing',row_count=?,digest=?,manifest_ref=?,updated_us=? WHERE delivery_id=? AND status='staging'`, b.Rows, b.Digest, b.ID+"/manifest.json", s.Now().UnixMicro(), b.ID))
	})
	if err != nil {
		return err
	}
	if _, err = s.checkDelivery(ctx, s.db.Read, b.Spec); err != nil {
		return s.ack(ctx, b, "")
	}
	discard = false
	var receipt string
	if b.Spec.Sink == "local" {
		receipt, err = target.Commit(b)
	} else {
		receipt, err = s.Sinks.Commit(ctx, target.Root, b)
	}
	if errors.Is(err, sink.ErrRejected) {
		discard = true
		return s.db.Write(ctx, func(c *sql.Conn) error {
			return store.One(c.ExecContext(ctx, "UPDATE deliveries SET status='failed',error_code='TARGET_REJECTED',updated_us=? WHERE delivery_id=? AND status='committing'", s.Now().UnixMicro(), b.ID))
		})
	}
	if err != nil {
		return fault.New(503, "DELIVERY_UNCERTAIN", "目标回执尚未核实，请按原交付号查询")
	}
	if err = s.ack(ctx, b, receipt); err != nil {
		return err
	}
	discard = b.Spec.Sink != "local"
	return nil
}

func (s *Service) ack(ctx context.Context, b sink.Batch, receipt string) error {
	return s.db.Write(ctx, func(c *sql.Conn) error {
		status := "committed"
		if _, err := s.checkDelivery(ctx, c, b.Spec); err != nil || receipt == "" {
			status = "invalidated"
		}
		return store.One(c.ExecContext(ctx, `UPDATE deliveries SET status=?,receipt=?,error_code=NULL,updated_us=? WHERE delivery_id=? AND digest=? AND status IN ('committing','unknown')`, status, nullable(receipt), s.Now().UnixMicro(), b.ID, b.Digest))
	})
}

// 启动时仅 pending、staging 可以确认未发起提交，其他未决状态只查回执。
func (s *Service) reconcile(ctx context.Context) error {
	if err := s.db.Write(ctx, func(c *sql.Conn) error {
		_, err := c.ExecContext(ctx, "UPDATE deliveries SET status='failed',error_code='INTERRUPTED',updated_us=? WHERE status IN ('pending','staging')", s.Now().UnixMicro())
		return err
	}); err != nil {
		return err
	}
	return s.reconcileUnknown(ctx)
}

func (s *Service) reconcileUnknown(ctx context.Context) error {
	ids, err := store.Strings(ctx, s.db.Read, "SELECT delivery_id FROM deliveries WHERE status='unknown' ORDER BY updated_us,delivery_id")
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = s.lookupUnknown(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// 同号查询共用一份对账，网络等待期间不持有 SQLite 读写连接。
// 若配置发生变化，旧任务保留 unknown，不能向另一个目标查询或发送。
func (s *Service) lookupUnknown(ctx context.Context, id string) error {
	if _, busy := s.lookingUp.LoadOrStore(id, struct{}{}); busy {
		return nil
	}
	defer s.lookingUp.Delete(id)
	var b sink.Batch
	var raw []byte
	err := s.db.Read.QueryRowContext(ctx, "SELECT delivery_id,spec,row_count,digest,config_hash FROM deliveries WHERE delivery_id=? AND status='unknown'", id).Scan(&b.ID, &raw, &b.Rows, &b.Digest, &b.ConfigHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &b.Spec); err != nil {
		return err
	}
	if s.sinkHash(b.Spec.Sink) != b.ConfigHash || !s.allowsDelivery(b.Spec) {
		return nil
	}
	var receipt string
	if b.Spec.Sink == "local" {
		// 旧版清单没有配置摘要，但已通过账本和本机根目录核对物理范围。
		b.ConfigHash = ""
		receipt, err = s.local().Lookup(b)
	} else {
		receipt, err = s.Sinks.Lookup(ctx, b)
	}
	if err != nil {
		return nil
	}
	if err = s.ack(ctx, b, receipt); err != nil {
		return err
	}
	if b.Spec.Sink != "local" && filepath.Base(id) == id && id != "." && id != ".." {
		os.RemoveAll(filepath.Join(s.local().Root, id))
	}
	return nil
}

// 每个名单均从同一代次的 Resolve 产生，分批复核，主体原编号只在授权导出时解密。
func (s *Service) each(ctx context.Context, v readView, by, scene string, k int, emit sink.Emit) error {
	if _, ok := v.Build.Strategies[scene]; !ok {
		return invalid("UNKNOWN_SCENE", "请选择已构建的场景")
	}
	keys := slices.Sorted(maps.Keys(v.Policy))
	if by == "subject" {
		if !s.SubjectExport || v.SubjectDenied || len(v.Build.Subjects) == 0 {
			return denied()
		}
		keys = slices.Sorted(maps.Keys(v.Build.Subjects))
	}
	for i, key := range keys {
		if i%256 == 0 {
			if err := s.confirm(ctx, s.db.Read, v, true); err != nil {
				return err
			}
		}
		q := serving.Query{Scene: scene, TopK: k}
		original := key
		if by == "item" {
			if !v.Policy[key].Active || !v.Catalog[key].Active || v.Blocked[key] {
				continue
			}
			q.SeedItemID = key
		} else {
			if v.denied[key] {
				continue
			}
			raw, err := s.cipher.Open(nil, nil, v.idx.refs[key], []byte(key))
			if err != nil {
				return denied()
			}
			original = string(raw)
			q.SubjectID = key
		}
		result, err := serving.Resolve(v.View, q, s.Now())
		if err != nil {
			return err
		}
		ids, reasons := []string{}, []string{}
		for _, entry := range result.Items {
			ids = append(ids, entry.ItemID)
			reasons = append(reasons, entry.Reason)
		}
		if err = emit(original, ids, reasons); err != nil {
			return err
		}
	}
	return s.confirm(ctx, s.db.Read, v, true)
}

func timestamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
