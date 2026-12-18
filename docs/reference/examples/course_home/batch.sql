-- Spark SQL reference, not a write job. Inputs are sealed, authorized temporary views.
-- Fixed home fixture, UTC session. 2026-12-01 00:00 Asia/Shanghai = 2026-11-30 16:00 UTC.
-- targets(sample_id, entity_key): one row per authorized query, after identity resolution.
-- events(entity_key, event_time, available_at, action): deduplicated, assigned, scoped events.
-- Presence of all required partitions and watermarks must be verified before execution.
WITH plays AS (
  SELECT entity_key, count(*) AS user_study_7d
  FROM events
  WHERE event_time >= TIMESTAMP '2026-11-23 16:00:00'
    AND event_time <  TIMESTAMP '2026-11-30 16:00:00'
    AND available_at <= TIMESTAMP '2026-11-30 16:00:00'
    AND action = 'study'
  GROUP BY entity_key
)
SELECT t.sample_id, coalesce(p.user_study_7d, 0) AS user_study_7d
FROM targets t LEFT JOIN plays p ON t.entity_key = p.entity_key;

-- Register the following result as resolved_rows. Each branch is already scored and limited.
-- route_positions(sample_id,item_id,cf_rank,interest_rank,pop_rank) unique per pair.
-- eligible_pairs covers only candidates, after exclusions, active state and blocks.
-- group_key must distinguish missing groups by item using an explicitly typed key.
WITH ranked AS (
  SELECT r.sample_id,r.item_id,e.group_key,
         CASE WHEN cf_rank IS NULL AND interest_rank IS NULL THEN 1 ELSE 0 END AS tier,
         coalesce(1.0D/(60+cf_rank),0.0D)+coalesce(1.0D/(60+interest_rank),0.0D) AS rrf,
         CASE WHEN cf_rank IS NULL AND interest_rank IS NULL THEN pop_rank
              ELSE least(coalesce(cf_rank,999),coalesce(interest_rank,999)) END AS best,
         CASE WHEN cf_rank IS NULL AND interest_rank IS NULL THEN 'POPULAR'
              WHEN cf_rank IS NULL OR interest_rank < cf_rank THEN 'INTEREST_MATCH'
              ELSE 'ITEM_CF' END AS reason, pop_rank
  FROM route_positions r JOIN eligible_pairs e
    ON r.sample_id=e.sample_id AND r.item_id=e.item_id
), pooled AS (
  SELECT *,row_number() OVER (PARTITION BY sample_id ORDER BY tier,rrf DESC,best,item_id) AS pos
  FROM ranked
), candidates AS (
  SELECT sample_id,item_id,group_key,0 AS tier,pos,reason FROM pooled
    WHERE tier=0 AND pos<=100
  UNION ALL
  SELECT sample_id,item_id,group_key,1 AS tier,pop_rank AS pos,'POPULAR' AS reason FROM pooled
    WHERE pop_rank<=30 AND (tier=1 OR pos>100)
), grouped AS (
  SELECT *,row_number() OVER (PARTITION BY sample_id,group_key ORDER BY tier,pos,item_id) AS in_group
  FROM candidates
), final AS (
  SELECT sample_id,item_id,reason,row_number() OVER (PARTITION BY sample_id ORDER BY tier,pos,item_id) AS rank_no
  FROM grouped WHERE in_group<=5
)
SELECT sample_id,item_id,reason,rank_no FROM final WHERE rank_no<=20;

-- Coverage is independently checked against the authorized target set, including cold users.
SELECT t.sample_id,count(r.item_id) AS n
FROM targets t LEFT JOIN resolved_rows r ON t.sample_id=r.sample_id
GROUP BY t.sample_id;
