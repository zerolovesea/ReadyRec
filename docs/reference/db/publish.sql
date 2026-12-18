-- After preflight inside BEGIN IMMEDIATE. Recheck time, grant, contents, protocol and latest eligible ID.
-- Require exactly one affected row before logging generation and committing.
UPDATE workspace SET previous_id=active_id,active_id=:target,catalog_id=:target,
 enabled=CASE WHEN active_id IS NULL THEN 1 ELSE enabled END,generation=generation+1
WHERE singleton=1 AND generation=:expected AND active_id IS NOT :target
 AND NOT EXISTS(SELECT 1 FROM retired WHERE build_id=:target)
 AND EXISTS(
 SELECT 1 FROM builds b JOIN datasets d ON d.dataset_id=b.dataset_id
 WHERE b.build_id=:target AND b.status='ready' AND d.status='ready'
 AND b.catalog_complete=1 AND b.catalog_digest=:confirmed AND b.valid_until_us>:now
 AND NOT EXISTS(SELECT 1 FROM invalidations WHERE resource IN ('dataset/'||d.dataset_id,'build/'||b.build_id,'model/'||b.model_id))
 AND ((d.protocol=1 AND b.model_id IS NULL) OR (d.protocol=2 AND EXISTS(
 SELECT 1 FROM models m WHERE m.model_id=b.model_id AND m.status='ready'
 AND m.kind='production' AND m.approval='approved' AND m.feature_digest=d.feature_digest))));
