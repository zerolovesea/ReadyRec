#!/bin/bash
# Only a local JVM, temporary catalog and synthetic SQL views.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
spark="${SPARK_HOME:-/usr/local/spark}"
temp="$(mktemp -d)"
trap 'rm -rf "$temp"' EXIT
cd "$temp"
mkdir conf
cat > case.sql <<'SQL'
CREATE TEMP VIEW targets AS SELECT * FROM VALUES ('q','U001'),('empty','U007') AS t(sample_id,entity_key);
CREATE TEMP VIEW events AS SELECT * FROM VALUES
('U001',timestamp '2026-11-23 16:00:00',timestamp '2026-11-23 16:01:00','study'),
('U001',timestamp '2026-11-30 16:00:00',timestamp '2026-11-30 16:00:00','study'),
('U001',timestamp '2026-11-30 15:00:00',timestamp '2026-11-30 17:00:00','study')
AS e(entity_key,event_time,available_at,action);
CREATE TEMP VIEW route_positions AS SELECT * FROM VALUES
('q','C003',1,1,1),('q','C004',3,2,NULL),('q','C006',4,3,NULL),('q','C005',2,NULL,NULL),
('q','C007',NULL,NULL,2),('q','C008',NULL,NULL,3)
AS t(sample_id,item_id,cf_rank,interest_rank,pop_rank);
CREATE TEMP VIEW eligible_pairs AS SELECT * FROM VALUES
('q','C003','a'),('q','C004','a'),('q','C005','b'),('q','C006','c'),('q','C008','d')
AS e(sample_id,item_id,group_key);
SQL
sed -e '/^WITH plays AS/i\
CREATE TEMP VIEW counts AS
' -e '/^WITH ranked AS/i\
CREATE TEMP VIEW resolved_rows AS
' -e '/^SELECT t.sample_id,count/i\
CREATE TEMP VIEW coverage AS
' "$root/examples/course_home/batch.sql" > resolve.sql
cat resolve.sql >> case.sql
cat "$root/examples/warehouse/feature-score.sql" >> case.sql
cat >> case.sql <<'SQL'
SELECT assert_true(count(*)=2 AND sum(user_study_7d)=1 AND min(user_study_7d)=0) FROM counts;
SELECT assert_true(concat_ws(',',transform(sort_array(collect_list(struct(rank_no,item_id))),x->x.item_id))='C003,C004,C006,C005,C008') FROM resolved_rows;
SELECT assert_true(count(*)=2 AND sum(n)=5 AND min(n)=0) FROM coverage;
DROP VIEW coverage;
DROP VIEW resolved_rows;
DROP VIEW counts;
DROP VIEW route_positions;
DROP VIEW eligible_pairs;
DROP VIEW targets;
DROP VIEW events;
SQL
cp "$root/examples/course_home/"{dim_user,dim_course,dwd_user_behavior,expected}.csv .
cat "$root/examples/course_home/recall.sql" resolve.sql >> case.sql
cat >> case.sql <<'SQL'
CACHE TABLE resolved_rows;
SELECT assert_true(COUNT(*)=14) FROM positives;
SELECT assert_true(COUNT(*)=7 AND SUM(n)=28 AND MIN(n)>0) FROM coverage;
-- Compare both directions including multiplicity, ordering and primary reason.
CREATE TEMP VIEW golden AS
SELECT sample_id,item_id,reason,CAST(rank_no AS INT) AS rank_no FROM expected_rows;
SELECT assert_true(COUNT(*)=0) FROM (SELECT * FROM golden EXCEPT ALL SELECT * FROM resolved_rows);
SELECT assert_true(COUNT(*)=0) FROM (SELECT * FROM resolved_rows EXCEPT ALL SELECT * FROM golden);
SELECT 'READYREC_SPARK_OK';
SQL
env -i PATH="$PATH" HOME="$temp" JAVA_HOME="${JAVA_HOME:-$(/usr/libexec/java_home)}" SPARK_HOME="$spark" SPARK_CONF_DIR="$temp/conf" SPARK_LOCAL_IP=127.0.0.1 \
 "$spark/bin/spark-sql" --master 'local[2]' --conf spark.ui.enabled=false --conf spark.sql.shuffle.partitions=2 \
 --conf spark.sql.session.timeZone=UTC --conf spark.hadoop.fs.defaultFS=file:/// --conf spark.sql.warehouse.dir="$temp/wh" \
 -f case.sql | grep -x READYREC_SPARK_OK
