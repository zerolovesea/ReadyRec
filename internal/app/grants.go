package app

import (
	"context"
	"encoding/json"

	"readyrec/internal/dataset"
)

// 来源登记只在启动时装载。绑定物化版本时使用实际获准的投影和反馈场景。
func (s *Service) grants(inputs []input) (string, error) {
	var keys []string
	for _, in := range inputs {
		if in.SourceID == "" {
			continue
		}
		if !s.sourceAllowed(in) {
			return "", denied()
		}
		if in.SourceID == "local_feedback" {
			keys = append(keys, dataset.Digest([]any{in.Relation, s.feedbackScene(in.Relation)}))
			continue
		}
		key, err := s.Sources.GrantDigest(in.external())
		if err != nil {
			return "", err
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return "", nil
	}
	return dataset.Digest(keys), nil
}

// 先核对历史授权，再接管交付。来源重新登记后不能借旧批准启用已经作废的产物。
func (s *Service) reconcileGrants(ctx context.Context) error {
	rows, err := s.db.Read.QueryContext(ctx, `SELECT dataset_id,spec,parents FROM datasets
 WHERE status='ready' AND protocol=1 AND mode='materialize'
 AND NOT EXISTS (SELECT 1 FROM invalidations WHERE resource='dataset/'||dataset_id)
 AND EXISTS (SELECT 1 FROM json_each(spec,'$.inputs') WHERE json_extract(value,'$.source_id') IS NOT NULL)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var revoked []string
	for rows.Next() {
		var id string
		var body, parents []byte
		if err = rows.Scan(&id, &body, &parents); err != nil {
			return err
		}
		var plan spec
		var proofs []evidence
		if err = json.Unmarshal(body, &plan); err != nil {
			return err
		}
		if err = json.Unmarshal(parents, &proofs); err != nil {
			return err
		}
		current, grantErr := s.grants(plan.Inputs)
		if grantErr != nil || current == "" || len(proofs) == 0 || proofs[0].Grant != current {
			revoked = append(revoked, id)
		}
	}
	if err = rows.Err(); err != nil || len(revoked) == 0 {
		return err
	}
	return s.db.InvalidateSources(ctx, revoked, s.Now())
}
