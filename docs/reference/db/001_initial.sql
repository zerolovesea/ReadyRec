-- 本机 SQLite 初始迁移。每个连接另设 foreign_keys=ON、busy_timeout 和 synchronous。
-- *_us 为 Unix 微秒。应用按 user_version 只执行一次。声明 JSON 的列由 Go 先按契约验证。
PRAGMA foreign_keys = ON;
PRAGMA journal_mode = WAL;
BEGIN IMMEDIATE;
CREATE TABLE uploads (
  import_id TEXT PRIMARY KEY NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('table','catalog','events')),
  format TEXT NOT NULL CHECK(format IN ('csv','tsv','xlsx','json')),
  sha256 TEXT NOT NULL, body BLOB NOT NULL, profile TEXT NOT NULL CHECK(json_valid(profile)),
  observed_us INTEGER, created_us INTEGER NOT NULL, expires_us INTEGER NOT NULL,
  actor TEXT NOT NULL, idem_key TEXT,
  UNIQUE(actor,idem_key), CHECK(expires_us > created_us)
) STRICT;
CREATE INDEX uploads_expiry ON uploads(expires_us);

CREATE TABLE datasets (
  dataset_id TEXT PRIMARY KEY NOT NULL,
  mode TEXT NOT NULL CHECK(mode IN ('profile','preview','materialize')),
  spec TEXT NOT NULL CHECK(json_valid(spec)), parents TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(parents)),
  status TEXT NOT NULL CHECK(status IN ('running','ready','failed','cancelled')),
  stage TEXT NOT NULL, progress INTEGER NOT NULL DEFAULT 0 CHECK(progress BETWEEN 0 AND 100),
  digest TEXT, report TEXT CHECK(json_valid(report) OR report IS NULL),
  error TEXT CHECK(json_valid(error) OR error IS NULL),
  observed_us INTEGER, valid_until_us INTEGER, created_us INTEGER NOT NULL,
  actor TEXT NOT NULL, idem_key TEXT, request_hash TEXT NOT NULL,
  UNIQUE(actor,idem_key),
  CHECK(mode <> 'materialize' OR (observed_us IS NOT NULL AND valid_until_us IS NOT NULL AND observed_us < valid_until_us)),
  CHECK(status <> 'ready' OR (progress=100 AND report IS NOT NULL AND (mode <> 'materialize' OR digest IS NOT NULL))),
  CHECK((status='failed')=(error IS NOT NULL))
) STRICT;
CREATE INDEX datasets_recent ON datasets(mode,status,created_us DESC);
CREATE TABLE dataset_rows (
  dataset_id TEXT NOT NULL REFERENCES datasets ON DELETE CASCADE,
  role TEXT NOT NULL CHECK(role IN ('catalog','subjects','events')),
  row_key TEXT NOT NULL, payload TEXT NOT NULL CHECK(json_valid(payload)),
  PRIMARY KEY(dataset_id,role,row_key)
) STRICT, WITHOUT ROWID;

CREATE TABLE builds (
  build_id TEXT PRIMARY KEY NOT NULL, dataset_id TEXT NOT NULL REFERENCES datasets,
  status TEXT NOT NULL CHECK(status IN ('running','ready','failed','cancelled')),
  stage TEXT NOT NULL, progress INTEGER NOT NULL DEFAULT 0 CHECK(progress BETWEEN 0 AND 100),
  mapping TEXT NOT NULL CHECK(json_valid(mapping)), strategy TEXT NOT NULL CHECK(json_valid(strategy)),
  scenes TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(scenes)),
  observed_us INTEGER NOT NULL, valid_until_us INTEGER NOT NULL CHECK(valid_until_us>observed_us),
  catalog_digest TEXT, sha256 TEXT, training TEXT CHECK(json_valid(training) OR training IS NULL),
  model_blob BLOB, report TEXT CHECK(json_valid(report) OR report IS NULL),
  error TEXT CHECK(json_valid(error) OR error IS NULL),
  created_us INTEGER NOT NULL, actor TEXT NOT NULL, idem_key TEXT, request_hash TEXT NOT NULL,
  UNIQUE(actor,idem_key),
  CHECK(status <> 'ready' OR (progress=100 AND sha256 IS NOT NULL AND catalog_digest IS NOT NULL AND report IS NOT NULL)),
  CHECK((status='failed')=(error IS NOT NULL))
) STRICT;
CREATE INDEX builds_recent ON builds(status,created_us DESC);
CREATE INDEX builds_dataset ON builds(dataset_id);
CREATE TABLE workspace (
  singleton INTEGER PRIMARY KEY CHECK(singleton=1),
  active_id TEXT REFERENCES builds, previous_id TEXT REFERENCES builds, catalog_id TEXT REFERENCES builds,
  generation INTEGER NOT NULL DEFAULT 0 CHECK(generation>=0),
  enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)),
  CHECK(enabled=0 OR (active_id IS NOT NULL AND catalog_id IS NOT NULL))
) STRICT;
INSERT INTO workspace(singleton) VALUES(1);
CREATE TABLE items (
  build_id TEXT NOT NULL REFERENCES builds ON DELETE CASCADE, item_id TEXT NOT NULL,
  title TEXT, category_id TEXT, group_id TEXT,
  is_active INTEGER NOT NULL CHECK(is_active IN (0,1)),
  features TEXT NOT NULL CHECK(json_valid(features)),
  neighbors TEXT NOT NULL CHECK(json_valid(neighbors)),
  behavior_pools TEXT CHECK(json_valid(behavior_pools) OR behavior_pools IS NULL),
  PRIMARY KEY(build_id,item_id)
) STRICT, WITHOUT ROWID;
CREATE TABLE subject_results (
  build_id TEXT NOT NULL REFERENCES builds ON DELETE CASCADE, subject_key TEXT NOT NULL,
  neighbors TEXT NOT NULL CHECK(json_valid(neighbors)),
  PRIMARY KEY(build_id,subject_key)
) STRICT, WITHOUT ROWID;
CREATE TABLE blocks (
  scope TEXT NOT NULL CHECK(scope IN ('item','subject')), entity_id TEXT NOT NULL,
  blocked_us INTEGER, allow_from_us INTEGER,
  PRIMARY KEY(scope,entity_id),
  CHECK((blocked_us IS NOT NULL AND allow_from_us IS NULL) OR
        (scope='subject' AND blocked_us IS NULL AND allow_from_us IS NOT NULL))
) STRICT, WITHOUT ROWID;

-- 仅启用反馈时写。构建清理后仍允许在保留期内按版本汇总，故 build_id 是历史标识。
CREATE TABLE decisions (
  request_id TEXT PRIMARY KEY NOT NULL, build_id TEXT NOT NULL, generation INTEGER NOT NULL,
  scene TEXT NOT NULL, decided_us INTEGER NOT NULL, expires_us INTEGER NOT NULL CHECK(expires_us>decided_us),
  returned_items TEXT NOT NULL CHECK(json_valid(returned_items))
) STRICT;
CREATE INDEX decisions_window ON decisions(build_id,scene,decided_us);
CREATE INDEX decisions_expiry ON decisions(expires_us);
CREATE TABLE feedback (
  event_id TEXT PRIMARY KEY NOT NULL, request_id TEXT NOT NULL REFERENCES decisions ON DELETE CASCADE,
  action TEXT NOT NULL CHECK(action IN ('impression','click','play','complete','dismiss')),
  item_id TEXT NOT NULL, position INTEGER NOT NULL CHECK(position BETWEEN 1 AND 20),
  session_key TEXT, event_us INTEGER NOT NULL, received_us INTEGER NOT NULL, digest TEXT NOT NULL
) STRICT;
CREATE INDEX feedback_request ON feedback(request_id,item_id,position,action,event_us);
CREATE UNIQUE INDEX one_impression ON feedback(request_id,position) WHERE action='impression';
CREATE UNIQUE INDEX one_display_per_item ON feedback(request_id,item_id) WHERE action='impression';
CREATE INDEX feedback_by_time ON feedback(action,event_us,event_id);
PRAGMA user_version = 1;
COMMIT;
