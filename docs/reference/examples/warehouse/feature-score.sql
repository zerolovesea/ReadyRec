-- 合成回放。事件已解析为主体，时间统一为 UTC。小表枚举时点只作正确性对照。
CREATE TEMP VIEW decisions AS SELECT * FROM VALUES
  ('q1','u1',timestamp '2026-12-08 00:00:00'),
  ('q2','u1',timestamp '2026-12-09 00:00:00'),
  ('q3','u2',timestamp '2026-12-09 00:00:00')
AS q(query_id,subject_id,cutoff);

-- e1 恰在 q1 的左边界，e2 延迟到达，e3 在 q1 时点发生。
-- e4 的修订把事件从 u1 移至 u2，e5 被删除。按主体过滤后再选版本会留下旧值。
CREATE TEMP VIEW revisions AS SELECT * FROM VALUES
  ('e1',1,'u1',timestamp '2026-12-01 00:00:00',timestamp '2026-12-01 01:00:00',false,'a'),
  ('e2',1,'u1',timestamp '2026-12-07 12:00:00',timestamp '2026-12-08 00:00:01',false,'a'),
  ('e3',1,'u1',timestamp '2026-12-08 00:00:00',timestamp '2026-12-08 00:00:00',false,'a'),
  ('e4',1,'u1',timestamp '2026-12-06 00:00:00',timestamp '2026-12-06 01:00:00',false,'b'),
  ('e4',2,'u2',timestamp '2026-12-06 00:00:00',timestamp '2026-12-09 00:00:00',false,'b'),
  ('e5',1,'u1',timestamp '2026-12-05 00:00:00',timestamp '2026-12-05 00:01:00',false,'c'),
  ('e5',2,'u1',timestamp '2026-12-05 00:00:00',timestamp '2026-12-08 08:00:00',true,'c')
AS r(event_id,revision,subject_id,event_time,available_at,deleted,item_id);

CREATE TEMP VIEW vectors AS
WITH visible AS (
  SELECT s.cutoff,r.*,
    row_number() OVER (PARTITION BY s.cutoff,r.event_id ORDER BY r.available_at DESC,r.revision DESC) AS rn
  FROM (SELECT DISTINCT cutoff FROM decisions) s
  JOIN revisions r ON r.available_at<=s.cutoff
)
SELECT q.query_id,count(v.event_id) AS n7,count(DISTINCT v.item_id) AS items7,
       sum(CASE WHEN v.event_time>=q.cutoff-INTERVAL 1 DAY THEN 1 ELSE 0 END) AS n1
FROM decisions q LEFT JOIN visible v
ON q.cutoff=v.cutoff AND v.rn=1 AND NOT v.deleted AND q.subject_id=v.subject_id
  AND v.event_time>=q.cutoff-INTERVAL 7 DAYS AND v.event_time<q.cutoff
GROUP BY q.query_id;

-- 固定线性模型演示一键一分。输出原始分，未做概率校准。
CREATE TEMP VIEW scored_subjects AS
SELECT *,cast(n7*0.5 + items7*0.25 - n1 AS DOUBLE) AS raw_score FROM vectors;
SELECT assert_true(count(*)=3 AND count(DISTINCT query_id)=3 AND
  sum(CASE WHEN query_id='q1' AND n7=3 AND items7=3 AND n1=0 AND raw_score=2.25 THEN 1
           WHEN query_id='q2' AND n7=2 AND items7=1 AND n1=1 AND raw_score=0.25 THEN 1
           WHEN query_id='q3' AND n7=1 AND items7=1 AND n1=0 AND raw_score=0.75 THEN 1
           ELSE 0 END)=3) FROM scored_subjects;

-- 排序反例。两个种子各自的第一名不同，合并后共同候选 c 才是第一。
CREATE TEMP VIEW partial_neighbors AS SELECT * FROM VALUES
  ('q2',1,'a',0.80D),('q2',1,'c',0.70D),
  ('q2',2,'b',0.95D),('q2',2,'c',0.90D)
AS p(query_id,seed_rank,item_id,similarity);

-- 仅聚合每个候选有上限的种子贡献，禁止收集整条用户历史。
WITH combined AS (
  SELECT query_id,item_id,
    aggregate(sort_array(collect_list(struct(seed_rank,similarity))),0D,
              (acc,x)->acc+x.similarity/x.seed_rank) AS score
  FROM partial_neighbors GROUP BY query_id,item_id
), ordered AS (
  SELECT *,row_number() OVER (PARTITION BY query_id ORDER BY score DESC,item_id) AS pos
  FROM combined
)
SELECT assert_true(count(*)=1 AND max(item_id)='c' AND abs(max(score)-1.15D)<1e-9)
FROM ordered WHERE pos=1;
