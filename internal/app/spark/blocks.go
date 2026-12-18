package spark

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"readyrec/internal/store"
)

// restrictions 只保留与本域其他流程一致的主体假名键。密钥缺失、被替换或者
// 恢复了不完整的撤回记录，均不能把历史数据重新解释为已授权。
func (s *Service) restrictions(ctx context.Context, q store.Reader) (map[string]int64, string, error) {
	rows, err := q.QueryContext(ctx, "SELECT entity_id, COALESCE(allow_from_us,0) FROM blocks WHERE scope='subject'")
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	rules := map[string]int64{}
	for rows.Next() {
		var key string
		var from int64
		if err := rows.Scan(&key, &from); err != nil {
			return nil, "", err
		}
		if len(key) != 64 || from < 0 || s.subjectKey == nil {
			return nil, "", stateError()
		}
		rules[key] = from
	}
	if err := rows.Err(); err != nil || len(rules) == 0 {
		return nil, "", err
	}
	return rules, s.subjectKey("\x00restrictions\x00" + hash(rules)), nil
}

// 只在加载新授权或恢复可用投影时扫描已固定摘要的输入。工作区运行期间
// 输入清单不可替换，后续提交、验收和预览各自仍会复核实际文件摘要。
func (s *Service) checkRestrictions(ctx context.Context) error {
	rules, seal, err := s.restrictions(ctx, s.db.Read)
	if err != nil || seal != s.live.RestrictionSeal || (s.live.Frozen && seal == "") {
		return stateError()
	}
	if len(rules) == 0 || s.live.Binding == s.binding && s.live.Frozen {
		return nil
	}
	return s.coord.CheckSubjects(ctx, s.profile.InputRef, s.evidence["input_digest"], func(id string) (int64, bool) {
		from, found := rules[s.subjectKey(id)]
		return from, found
	})
}

func (s *Service) changeBlocks(ctx context.Context, actor string, raw json.RawMessage) (any, error) {
	var q struct {
		Scope      string `json:"scope"`
		Subject    string `json:"subject_id"`
		Blocked    *bool  `json:"blocked"`
		Generation int64  `json:"expected_generation"`
	}
	if json.Unmarshal(raw, &q) != nil || q.Scope != "subject" || q.Blocked == nil || q.Subject == "" ||
		!utf8.ValidString(q.Subject) || utf8.RuneCountInString(q.Subject) > 128 ||
		strings.TrimSpace(q.Subject) != q.Subject || strings.IndexFunc(q.Subject, unicode.IsControl) >= 0 {
		return nil, denied()
	}
	if q.Generation != s.live.Generation {
		return nil, stale()
	}
	if s.live.Pending != nil {
		return nil, busy()
	}
	now, key := s.now(), s.subjectKey(q.Subject)
	rules, seal, err := s.restrictions(ctx, s.db.Read)
	if err != nil || seal != s.live.RestrictionSeal {
		return nil, stateError()
	}
	from, known := rules[key]
	if known && (from == 0) == *q.Blocked {
		// 同一代次重复确认不改授权起点，不应使新的合规投影失效。
		return s.liveView(), nil
	}
	if *q.Blocked {
		// 停用影响整批，误输不能导致全量停服。训练源也在撤回范围内。
		if !s.coord.ContainsSubject(ctx, s.profile.InputRef, s.evidence["input_digest"], q.Subject) {
			return nil, denied()
		}
	} else if !known {
		return nil, denied()
	}
	change := &decision{Action: "block", Actor: actor}
	if !*q.Blocked {
		change.Action = "unblock"
	}
	if s.live.Enabled {
		change.Target = s.live.Active
	}
	// 全量主体名单、模型和历史派生物无法逐行消除训练影响，整批失效。
	// 先原子冻结，再在事务外停签。未完成的签名意图由重启接管。
	state := s.live
	state.Active, state.Previous, state.Catalog = "", "", ""
	state.Enabled, state.Frozen, state.Pending, state.Last = false, true, change, change
	state.Generation++
	err = s.db.Write(ctx, func(tx *sql.Conn) error {
		if *q.Blocked {
			_, err := tx.ExecContext(ctx, `INSERT INTO blocks(scope,entity_id,blocked_us) VALUES('subject',?,?)
 ON CONFLICT(scope,entity_id) DO UPDATE SET blocked_us=excluded.blocked_us,allow_from_us=NULL`, key, now.UnixMicro())
			if err != nil {
				return err
			}
		} else {
			err := store.One(tx.ExecContext(ctx, `UPDATE blocks SET blocked_us=NULL,allow_from_us=?
 WHERE scope='subject' AND entity_id=? AND blocked_us IS NOT NULL AND blocked_us<=?`, now.UnixMicro(), key, now.UnixMicro()))
			if err != nil {
				return stateError()
			}
		}
		_, seal, err := s.restrictions(ctx, tx)
		if err != nil {
			return err
		}
		state.RestrictionSeal = seal
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO invalidations(resource,reason,at_us,cleanup)
 SELECT kind||'/'||id,'SUBJECT_REVOKED',?,'pending' FROM spark_api_jobs`, now.UnixMicro()); err != nil {
			return err
		}
		// 仍在运行的尝试须保留原号和计算槽直至取消或终态。已发出的请求
		// 只能查原回执，不能把提交中、结果未知当作失败后重新发送。
		if _, err = tx.ExecContext(ctx, "UPDATE spark_api_jobs SET cancel=1 WHERE status='running'"); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE spark_api_jobs SET status='invalidated',doc=json_set(doc,'$.Status','invalidated')
 WHERE status IN ('ready','pending','staging','committed')`); err != nil {
			return err
		}
		if err = store.LogSpark(ctx, tx, state.Generation, change.Action, "", "", false, actor, now, "", ""); err != nil {
			return err
		}
		return store.One(tx.ExecContext(ctx, `UPDATE spark_api_control SET doc=?
 WHERE id=1 AND json_extract(doc,'$.Generation')=?`, encode(state), s.live.Generation))
	})
	if err != nil {
		return nil, err
	}
	s.live = state
	if err = s.finishRestrictions(s.ctx); err != nil {
		return nil, err
	}
	return s.liveView(), nil
}

// finishRestrictions 在冻结提交后执行。停用和撤销均以原代次和尝试号重放。
// 签名文件不可写时保持冻结，不允许用新登记跳过未完成的意图。
func (s *Service) finishRestrictions(ctx context.Context) error {
	state := s.live
	d := state.Pending
	if !state.Frozen || state.Enabled || d == nil || d.Action != "block" && d.Action != "unblock" {
		return stateError()
	}
	if d.Target != "" {
		j, err := s.recorded(ctx, d.Target)
		if err != nil || j.Kind != "build" || j.Binding != state.Binding || j.Status != "invalidated" {
			return stateError()
		}
		if _, err = s.coord.ReviewGeneration(ctx, "disable", j.Attempt, s.profile.Reviewer, state.Generation); err != nil {
			return stateError()
		}
	}
	ids, err := store.Strings(ctx, s.db.Read, `SELECT id FROM spark_api_jobs
 WHERE kind='model' AND status='invalidated' AND json_extract(doc,'$.Approval')='approved'`)
	if err != nil {
		return err
	}
	for _, id := range ids {
		j, err := s.recorded(ctx, id)
		if err != nil {
			return err
		}
		if _, err = s.coord.ReviewGeneration(ctx, "revoke", j.Attempt, s.profile.Reviewer, state.Generation); err != nil {
			return stateError()
		}
		j.Approval = "revoked"
		if err = s.save(j); err != nil {
			return err
		}
	}
	state.Pending = nil
	return s.put(ctx, state, nil)
}
