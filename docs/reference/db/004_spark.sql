-- v2 管理操作与 Spark 尝试共享一个控制库。凭据、主体明细、产物保留在受管域。
BEGIN IMMEDIATE;
CREATE TABLE spark_api_jobs (
 id TEXT PRIMARY KEY,
 kind TEXT NOT NULL CHECK(kind IN ('dataset','model','build','delivery')),
 status TEXT NOT NULL CHECK(status IN ('running','ready','cancelled','failed','pending','staging','committing','unknown','committed','invalidated')),
 doc TEXT NOT NULL CHECK(json_valid(doc) AND json_type(doc)='object'),
 cancel INTEGER NOT NULL DEFAULT 0 CHECK(cancel IN (0,1))
) STRICT;
-- 计算槽仅供一个执行中的操作占用。回执未知单独锁定目标，不阻塞新计算。
CREATE UNIQUE INDEX spark_active_slot ON spark_api_jobs((1))
 WHERE status IN ('running','pending','staging','committing');
CREATE UNIQUE INDEX spark_delivery_lock ON spark_api_jobs(json_extract(doc,'$.Spec.sink_id'))
 WHERE kind='delivery' AND status IN ('pending','staging','committing','unknown');
CREATE INDEX spark_history ON spark_api_jobs(kind,status);
CREATE TABLE spark_api_keys (
 actor TEXT NOT NULL, kind TEXT NOT NULL, token TEXT NOT NULL, digest TEXT NOT NULL,
 job_id TEXT NOT NULL REFERENCES spark_api_jobs(id) DEFERRABLE INITIALLY DEFERRED,
 PRIMARY KEY(actor,kind,token)
) STRICT, WITHOUT ROWID;
CREATE TABLE spark_api_control (
 id INTEGER PRIMARY KEY CHECK(id=1),
 doc TEXT NOT NULL CHECK(json_valid(doc) AND json_type(doc)='object')
) STRICT;
INSERT INTO spark_api_control VALUES(1,'{}');
PRAGMA user_version=4;
COMMIT;
