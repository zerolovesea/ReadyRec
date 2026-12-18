-- Spark SQL 模板 plays_v1 的渲染示例。假定上游已完成授权、去重、事件类型筛选与时间格式化。
-- dt 来自批次登记。分区不可变，event_time 是带时区的 RFC 3339 字符串。
SELECT event_id, session_id, item_id, event_time
FROM demo.play_snapshot WHERE dt = '20261214';

-- 单独的交付时点特征样例。历史回放须按决策逐时重算。
-- 输入是上游封存并通过冲突检查的版本，时间类型为 TIMESTAMP，Spark 会话时区 UTC。
SELECT item_id, count(*) AS plays_7d
FROM demo.play_facts
WHERE dt BETWEEN '20261208' AND '20261214'
  AND event_time >= TIMESTAMP '2026-12-08 00:00:00'
  AND event_time <  TIMESTAMP '2026-12-15 00:00:00'
  AND available_at <= TIMESTAMP '2026-12-15 00:00:00'
GROUP BY item_id;

-- Hive 输出表由管理员一次性建好。数据文件只含非分区列。
CREATE EXTERNAL TABLE IF NOT EXISTS demo.rec_detail (
  seed_id STRING, item_id STRING, pos INT, reason STRING,
  build_id STRING, generation BIGINT, valid_until STRING
) PARTITIONED BY (dt STRING, scene STRING, delivery_id STRING)
STORED AS PARQUET LOCATION '/demo/readyrec/results';

-- 校验成功才登记独立新分区。重放先检查已存在分区的路径和清单摘要。
ALTER TABLE demo.rec_detail ADD PARTITION
  (dt='20261214', scene='default', delivery_id='out_14')
  LOCATION '/demo/readyrec/versions/out_14/data';

-- 接收方只读取提交回执指定的完整三元组。不要选择字典序最大的目录。
SELECT seed_id, item_id, pos, reason, build_id, generation, valid_until
FROM demo.rec_detail
WHERE dt='20261214' AND scene='default' AND delivery_id='out_14'
ORDER BY seed_id, pos;
