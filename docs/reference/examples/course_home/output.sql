-- Hive 目标表示例。管理员预建。上游按声明顺序生成不含分区列的 Parquet。
CREATE EXTERNAL TABLE IF NOT EXISTS ads_recommend.ads_user_course_recommend (
  user_id STRING, course_id STRING, rank_no INT, reason STRING,
  model_version STRING, build_id STRING, generation BIGINT,
  generate_time TIMESTAMP, valid_until TIMESTAMP
) PARTITIONED BY (dt STRING, scene STRING, delivery_id STRING)
STORED AS PARQUET LOCATION '/recommend/course_home/results';

-- 仅在全量校验、权限与发布代次复核通过后执行。重试须先核对现有分区。
ALTER TABLE ads_recommend.ads_user_course_recommend
ADD PARTITION (dt='20261201',scene='home',delivery_id='delivery_003')
LOCATION '/recommend/course_home/versions/delivery_003/data';

-- 消费端按已确认回执的版本读取，先检查版本、撤回与有效期。
SELECT user_id, course_id, rank_no, reason, valid_until
FROM ads_recommend.ads_user_course_recommend
WHERE dt='20261201' AND scene='home' AND delivery_id='delivery_003'
  AND user_id='U001'
ORDER BY rank_no;
