-- 接收方管理员在独立 PostgreSQL schema 或 MySQL InnoDB 数据库预建，按登记替换 rr 前缀。
-- 编号和业务键需要精确、区分大小写的文本比较。MySQL 采用 utf8mb4_bin。
-- head 每个日期、场景和查询类型一行，事务内锁定后才能写入和切换。
CREATE TABLE rr_head (
  business_date VARCHAR(10) NOT NULL,
  scene VARCHAR(32) NOT NULL,
  entry_kind VARCHAR(16) NOT NULL,
  generation BIGINT NOT NULL,
  delivery_id VARCHAR(128) NOT NULL,
  PRIMARY KEY (business_date, scene, entry_kind)
);

-- 一份交付一个独立回执，覆盖同一范围后仍可按旧交付号核验。
CREATE TABLE rr_receipts (
  delivery_id VARCHAR(128) PRIMARY KEY,
  digest VARCHAR(64) NOT NULL,
  row_count BIGINT NOT NULL,
  receipt VARCHAR(128) NOT NULL
);

-- 每个获准键有一条覆盖记录，空结果的 item_count 为零。
CREATE TABLE rr_coverage (
  delivery_id VARCHAR(128) NOT NULL,
  query_key VARCHAR(128) NOT NULL,
  item_count INTEGER NOT NULL,
  PRIMARY KEY (delivery_id, query_key)
);

-- 每个查询键、名次最多一项。同一查询键在一批内不能重复物品。
CREATE TABLE rr_result (
  business_date VARCHAR(10) NOT NULL,
  scene VARCHAR(32) NOT NULL,
  delivery_id VARCHAR(128) NOT NULL,
  query_key VARCHAR(128) NOT NULL,
  item_id VARCHAR(128) NOT NULL,
  item_rank INTEGER NOT NULL,
  reason VARCHAR(128) NOT NULL,
  build_id VARCHAR(128) NOT NULL,
  generation BIGINT NOT NULL,
  valid_until VARCHAR(40) NOT NULL,
  PRIMARY KEY (delivery_id, query_key, item_rank),
  UNIQUE (delivery_id, query_key, item_id)
);

-- replace_partition 或 upsert 的消费方按本表键指针连接同一交付的明细。
CREATE TABLE rr_keys (
  business_date VARCHAR(10) NOT NULL,
  scene VARCHAR(32) NOT NULL,
  entry_kind VARCHAR(16) NOT NULL,
  query_key VARCHAR(128) NOT NULL,
  delivery_id VARCHAR(128) NOT NULL,
  PRIMARY KEY (business_date, scene, entry_kind, query_key)
);
