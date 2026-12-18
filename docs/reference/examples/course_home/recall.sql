-- 本地合成算例。三份 CSV 已去重、获准且事件即时可见，目录与兴趣静态。
-- 复用 11 月 15 日的训练结果，12 月 1 日只更新历史。Spark 会话设为 UTC。
CREATE TEMP VIEW people USING csv OPTIONS (path 'dim_user.csv', header 'true');
CREATE TEMP VIEW courses USING csv OPTIONS (path 'dim_course.csv', header 'true');
CREATE TEMP VIEW actions USING csv OPTIONS (path 'dwd_user_behavior.csv', header 'true');
CREATE TEMP VIEW expected_rows USING csv OPTIONS (path 'expected.csv', header 'true');

CREATE TEMP VIEW targets AS SELECT user_id AS sample_id, user_id AS entity_key FROM people;
CREATE TEMP VIEW events AS
SELECT user_id AS entity_key, CAST(event_time AS TIMESTAMP) AS event_time,
       CAST(event_time AS TIMESTAMP) AS available_at, behavior AS action
FROM actions WHERE scene='home';

-- 此处的事件号已唯一。真实输入还须先按来源去重、处理归属与到达时间。
CACHE TABLE positives AS
SELECT user_id, session_id, course_id, MIN(CAST(event_time AS TIMESTAMP)) AS at_time
FROM actions
WHERE scene='home' AND behavior IN ('study','complete')
  AND CAST(event_time AS TIMESTAMP) < TIMESTAMP '2026-11-30 16:00:00'
GROUP BY user_id, session_id, course_id;
CACHE TABLE training AS
SELECT user_id, course_id, MAX(at_time) AS last_time
FROM positives WHERE at_time < TIMESTAMP '2026-11-14 16:00:00'
GROUP BY user_id, course_id;

-- 单位是主体。每个单位每门课至多一行。只对截断后的关系计算共现两端的分母。
CACHE TABLE units AS
SELECT user_id, course_id FROM (
  SELECT user_id, course_id,
         ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY last_time DESC, course_id) AS pos
  FROM training
) WHERE pos <= 50;
CREATE TEMP VIEW neighbors AS
WITH freq AS (
  SELECT course_id, COUNT(*) AS n FROM units GROUP BY course_id
), pairs AS (
  SELECT a.course_id AS first_id, b.course_id AS second_id, COUNT(*) AS together
  FROM units a JOIN units b ON a.user_id=b.user_id AND a.course_id<b.course_id
  GROUP BY a.course_id, b.course_id
), directed AS (
  SELECT first_id AS seed, second_id AS item_id, together FROM pairs
  UNION ALL
  SELECT second_id AS seed, first_id AS item_id, together FROM pairs
), scored AS (
  SELECT seed, item_id, together / SQRT(CAST(a.n AS DOUBLE)*b.n) AS sim
  FROM directed d JOIN freq a ON a.course_id=d.seed JOIN freq b ON b.course_id=d.item_id
)
SELECT seed, item_id, sim FROM (
  SELECT seed, item_id, sim, ROW_NUMBER() OVER (PARTITION BY seed ORDER BY sim DESC, item_id) AS pos
  FROM scored
) WHERE pos<=100;

-- 先截会话与会话内序列，再去重并排种子。完整排除集另由 positives 构造。
CREATE TEMP VIEW seeds AS
WITH numbered AS (
  SELECT user_id, session_id, course_id, at_time,
         MAX(at_time) OVER (PARTITION BY user_id, session_id) AS session_end,
         ROW_NUMBER() OVER (PARTITION BY user_id, session_id ORDER BY at_time DESC, course_id) AS pos
  FROM positives
), recent AS (
  SELECT user_id, course_id, at_time, pos,
         DENSE_RANK() OVER (PARTITION BY user_id ORDER BY session_end DESC, session_id) AS session_no
  FROM numbered
)
SELECT user_id, course_id, ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY MAX(at_time) DESC, course_id) AS r
FROM recent WHERE session_no<=5 AND pos<=20 GROUP BY user_id, course_id;

-- 每对最多 5×20 个贡献项，按 r 顺序进行双精度累加，避免并行浮点求和改变名次。
CREATE TEMP VIEW cf_scores AS
SELECT s.user_id, n.item_id,
       AGGREGATE(SORT_ARRAY(COLLECT_LIST(NAMED_STRUCT('r',s.r,'v',n.sim/s.r))),
                 0.0D, (acc,x) -> acc+x.v) AS score
FROM seeds s JOIN neighbors n ON s.course_id=n.seed
GROUP BY s.user_id, n.item_id;

-- 用标签相交生成候选，空兴趣主体仍在 targets。
CREATE TEMP VIEW interest_scores AS
WITH interests AS (
  SELECT user_id, ARRAY_DISTINCT(SPLIT(interest_tags,',')) AS tags FROM people
), topics AS (
  SELECT course_id, ARRAY_DISTINCT(SPLIT(tags,',')) AS tags FROM courses WHERE status='1'
), left_terms AS (
  SELECT user_id, SIZE(tags) AS n, EXPLODE(tags) AS term FROM interests
), right_terms AS (
  SELECT course_id, SIZE(tags) AS n, EXPLODE(tags) AS term FROM topics
)
SELECT l.user_id, r.course_id AS item_id, COUNT(*)*1.0D/(l.n+r.n-COUNT(*)) AS score
FROM left_terms l JOIN right_terms r ON l.term=r.term
GROUP BY l.user_id,r.course_id,l.n,r.n;

-- 小样热榜只有六门。真实作业按用户块遍历有序热榜，取够合格补位后停止。
CREATE TEMP VIEW popular_scores AS
SELECT t.entity_key AS user_id, p.item_id, CAST(p.n AS DOUBLE) AS score
FROM targets t CROSS JOIN (SELECT course_id AS item_id, COUNT(*) AS n FROM training GROUP BY course_id) p;

CACHE TABLE eligible_routes AS
WITH routes AS (
  SELECT user_id,item_id,score,'cf' AS route FROM cf_scores
  UNION ALL SELECT user_id,item_id,score,'interest' AS route FROM interest_scores
  UNION ALL SELECT user_id,item_id,score,'popular' AS route FROM popular_scores
)
SELECT r.user_id AS sample_id, r.item_id, c.category AS group_key, r.route,
       ROW_NUMBER() OVER (PARTITION BY r.user_id,r.route ORDER BY r.score DESC,r.item_id) AS pos
FROM routes r JOIN courses c ON r.item_id=c.course_id AND c.status='1'
LEFT ANTI JOIN positives p ON r.user_id=p.user_id AND r.item_id=p.course_id;

CREATE TEMP VIEW eligible_pairs AS SELECT DISTINCT sample_id,item_id,group_key FROM eligible_routes;
CREATE TEMP VIEW route_positions AS
SELECT sample_id, item_id,
       MAX(IF(route='cf' AND pos<=100,pos,NULL)) AS cf_rank,
       MAX(IF(route='interest' AND pos<=50,pos,NULL)) AS interest_rank,
       MAX(IF(route='popular' AND pos<=30,pos,NULL)) AS pop_rank
FROM eligible_routes GROUP BY sample_id,item_id;
