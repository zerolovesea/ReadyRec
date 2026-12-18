-- app 在 BEGIN IMMEDIATE 内确认 previous、当前目录、协议、资格、旧包依赖和时效。
-- :has_item_entry 由服务端根据仍可用的非主体入口确定。回退后历史主体池一律禁用。
-- 恰好更新一行时，同事务将 :outgoing 写入 retired，并写 live_log。否则回滚。
UPDATE workspace
SET active_id=previous_id, previous_id=NULL,
    enabled=CASE WHEN :has_item_entry=1 THEN enabled ELSE 0 END,
    generation=generation+1
WHERE singleton=1 AND generation=:expected
  AND active_id=:outgoing AND previous_id=:target AND catalog_id=:catalog
  AND active_id<>previous_id
  AND NOT EXISTS (SELECT 1 FROM retired WHERE build_id=:target)
  AND 2=(
    SELECT COUNT(*) FROM builds b JOIN datasets d ON d.dataset_id=b.dataset_id
    WHERE b.build_id IN (:target,:catalog)
      AND b.status='ready' AND d.status='ready' AND d.protocol=:protocol
      AND b.valid_until_us>:now AND d.valid_until_us>:now
      AND b.catalog_complete=1
      AND NOT EXISTS (
        SELECT 1 FROM invalidations
        WHERE resource IN ('dataset/'||d.dataset_id,'build/'||b.build_id,'model/'||b.model_id)
      )
      AND ((d.protocol=1 AND b.model_id IS NULL) OR (d.protocol=2 AND EXISTS (
        SELECT 1 FROM models m WHERE m.model_id=b.model_id AND m.status='ready'
          AND m.kind='production' AND m.approval='approved' AND m.feature_digest=d.feature_digest
      )))
  );
