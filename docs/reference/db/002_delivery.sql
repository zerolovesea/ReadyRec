-- 仅在 user_version=1 时由迁移器执行。交付记录不复制个人值，不随构建删除。
BEGIN IMMEDIATE;
CREATE TABLE deliveries (
  delivery_id TEXT PRIMARY KEY NOT NULL,
  actor TEXT NOT NULL, idem_key TEXT NOT NULL, request_hash TEXT NOT NULL,
  sink_id TEXT NOT NULL, config_hash TEXT NOT NULL,
  build_id TEXT NOT NULL, generation INTEGER NOT NULL CHECK(generation>=0),
  spec TEXT NOT NULL CHECK(json_valid(spec)),
  status TEXT NOT NULL CHECK(status IN
    ('pending','staging','committing','unknown','committed','failed','invalidated')),
  row_count INTEGER CHECK(row_count>=0), digest TEXT, receipt TEXT, error_code TEXT,
  created_us INTEGER NOT NULL, updated_us INTEGER NOT NULL,
  UNIQUE(actor,idem_key),
  CHECK(status NOT IN ('committing','unknown','committed') OR
        (row_count IS NOT NULL AND digest IS NOT NULL AND length(digest)=64)),
  CHECK(status <> 'committed' OR (receipt IS NOT NULL AND length(receipt)>0))
) STRICT;
-- 同一目标存在待核实提交时，不能用新任务覆盖它。
CREATE UNIQUE INDEX one_delivery_in_flight ON deliveries(sink_id)
 WHERE status IN ('pending','staging','committing','unknown');
CREATE INDEX deliveries_by_version ON deliveries(build_id,generation,status);
PRAGMA user_version=2;
COMMIT;
