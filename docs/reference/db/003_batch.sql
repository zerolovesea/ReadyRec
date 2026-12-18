-- Only from user_version=2, after backup. One domain per database.
PRAGMA foreign_keys=ON;
BEGIN IMMEDIATE;
ALTER TABLE datasets ADD COLUMN protocol INTEGER NOT NULL DEFAULT 1 CHECK(protocol IN (1,2));
ALTER TABLE datasets ADD COLUMN grant_digest TEXT;
ALTER TABLE datasets ADD COLUMN feature_digest TEXT;
ALTER TABLE datasets ADD COLUMN input_digest TEXT;
CREATE TABLE models (
 model_id TEXT PRIMARY KEY, dataset_id TEXT NOT NULL REFERENCES datasets,
 kind TEXT NOT NULL CHECK(kind IN ('experiment','production')),
 baseline_id TEXT REFERENCES models,
 status TEXT NOT NULL CHECK(status IN ('running','ready','failed','cancelled')),
 approval TEXT NOT NULL DEFAULT 'pending' CHECK(approval IN ('pending','approved','revoked')),
 plan TEXT NOT NULL CHECK(json_valid(plan)), engine TEXT NOT NULL CHECK(engine IN ('go','spark','ai','native')),
 evaluation_k INTEGER NOT NULL DEFAULT 20 CHECK(evaluation_k BETWEEN 1 AND 20),
 training_cutoff_us INTEGER NOT NULL, feature_digest TEXT NOT NULL, training_digest TEXT NOT NULL,
 digest TEXT, report TEXT CHECK(json_valid(report)), error_code TEXT,
 actor TEXT NOT NULL, idem_key TEXT NOT NULL, request_hash TEXT NOT NULL, created_us INTEGER NOT NULL,
 reviewed_by TEXT, reviewed_us INTEGER, UNIQUE(actor,idem_key),
 CHECK(baseline_id IS NULL OR (kind='production' AND baseline_id<>model_id)),
 CHECK(status<>'ready' OR (length(coalesce(digest,''))=64 AND report IS NOT NULL)),
 CHECK(approval<>'approved' OR (status='ready' AND reviewed_by IS NOT NULL AND reviewed_us IS NOT NULL))
) STRICT;
CREATE INDEX model_source ON models(dataset_id,baseline_id);
ALTER TABLE builds ADD COLUMN model_id TEXT REFERENCES models;
ALTER TABLE builds ADD COLUMN catalog_complete INTEGER NOT NULL DEFAULT 0 CHECK(catalog_complete IN (0,1));
CREATE INDEX builds_by_model ON builds(model_id);
-- Artifacts live outside SQLite. One manifest head per role and one part per stable bucket.
CREATE TABLE manifests (
 manifest_id TEXT PRIMARY KEY, dataset_id TEXT REFERENCES datasets, model_id TEXT REFERENCES models,
 build_id TEXT REFERENCES builds, role TEXT NOT NULL, spec TEXT NOT NULL CHECK(json_valid(spec)),
 fingerprint TEXT NOT NULL, expected_parts INTEGER NOT NULL CHECK(expected_parts>0),
 digest TEXT, sealed_us INTEGER,
 CHECK((dataset_id IS NOT NULL)+(model_id IS NOT NULL)+(build_id IS NOT NULL)=1),
 CHECK((sealed_us IS NULL AND digest IS NULL) OR (sealed_us IS NOT NULL AND length(coalesce(digest,''))=64))
) STRICT;
CREATE UNIQUE INDEX manifest_role ON manifests(ifnull(dataset_id,''),ifnull(model_id,''),ifnull(build_id,''),role);
CREATE TABLE parts (
 manifest_id TEXT REFERENCES manifests ON DELETE CASCADE, bucket INTEGER CHECK(bucket>=0),
 attempt_id TEXT NOT NULL, relative_path TEXT NOT NULL, rows INTEGER NOT NULL CHECK(rows>=0),
 bytes INTEGER NOT NULL CHECK(bytes>=0), digest TEXT NOT NULL CHECK(length(digest)=64),
 PRIMARY KEY(manifest_id,bucket)
) STRICT, WITHOUT ROWID;
CREATE TRIGGER require_empty_manifest BEFORE INSERT ON manifests WHEN NEW.sealed_us IS NOT NULL
 BEGIN SELECT RAISE(ABORT,'SEAL_AFTER_PARTS'); END;
CREATE TRIGGER check_parts BEFORE UPDATE OF sealed_us ON manifests WHEN NEW.sealed_us IS NOT NULL
BEGIN
 SELECT CASE WHEN (SELECT count(*) FROM parts WHERE manifest_id=NEW.manifest_id)<>NEW.expected_parts
 OR (SELECT max(bucket) FROM parts WHERE manifest_id=NEW.manifest_id)>=NEW.expected_parts
 THEN RAISE(ABORT,'INCOMPLETE_PARTS') END;
END;
CREATE TRIGGER freeze_part_insert BEFORE INSERT ON parts
 WHEN EXISTS(SELECT 1 FROM manifests WHERE manifest_id=NEW.manifest_id AND sealed_us IS NOT NULL)
 BEGIN SELECT RAISE(ABORT,'SEALED'); END;
CREATE TRIGGER freeze_part_update BEFORE UPDATE ON parts
 BEGIN SELECT RAISE(ABORT,'REPLACE_UNSEALED_PART_BY_DELETE'); END;
CREATE TRIGGER freeze_part_delete BEFORE DELETE ON parts
 WHEN EXISTS(SELECT 1 FROM manifests WHERE manifest_id=OLD.manifest_id AND sealed_us IS NOT NULL)
 BEGIN SELECT RAISE(ABORT,'SEALED'); END;
CREATE TRIGGER freeze_manifest BEFORE UPDATE ON manifests WHEN OLD.sealed_us IS NOT NULL
 BEGIN SELECT RAISE(ABORT,'SEALED'); END;
CREATE TABLE attempts (
 attempt_id TEXT PRIMARY KEY, resource TEXT NOT NULL, phase TEXT NOT NULL, bucket INTEGER NOT NULL DEFAULT -1,
 engine TEXT NOT NULL, remote_id TEXT, fingerprint TEXT NOT NULL, updated_us INTEGER NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('registered','submitted','running','reconciling','succeeded','failed','cancelled'))
) STRICT;
CREATE UNIQUE INDEX one_attempt ON attempts(resource,phase,bucket)
 WHERE state IN ('registered','submitted','running','reconciling');
-- resource keys use kind/id, including upload, dataset, model, build, delivery and download.
CREATE TABLE lineage (
 parent TEXT, child TEXT, PRIMARY KEY(parent,child), CHECK(parent<>child)
) STRICT, WITHOUT ROWID;
CREATE INDEX by_child ON lineage(child,parent);
CREATE TABLE invalidations (
 resource TEXT PRIMARY KEY, reason TEXT NOT NULL, at_us INTEGER NOT NULL,
 cleanup TEXT NOT NULL CHECK(cleanup IN ('pending','done','retry'))
) STRICT;
CREATE TABLE downloads (
 download_id TEXT PRIMARY KEY, build_id TEXT NOT NULL, generation INTEGER NOT NULL,
 actor TEXT NOT NULL, recipient_ref TEXT NOT NULL, scope_digest TEXT NOT NULL,
 digest TEXT NOT NULL, created_us INTEGER NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('started','sent','interrupted','invalidated'))
) STRICT;
CREATE TABLE live_log (
 generation INTEGER PRIMARY KEY, action TEXT NOT NULL, active_id TEXT, catalog_id TEXT,
 enabled INTEGER NOT NULL CHECK(enabled IN (0,1)), actor TEXT NOT NULL, at_us INTEGER NOT NULL,
 confirmed_digest TEXT
) STRICT;
CREATE TABLE retired (
 build_id TEXT PRIMARY KEY, generation INTEGER NOT NULL, reason TEXT NOT NULL
) STRICT;
-- Keep the v1 ledger. Deployment binds a sink_id to a single immutable physical scope.
ALTER TABLE deliveries ADD COLUMN attempt_id TEXT;
ALTER TABLE deliveries ADD COLUMN manifest_ref TEXT;
CREATE INDEX delivery_recovery ON deliveries(status,updated_us);
-- Legacy workspaces must recheck completeness, grants and releases before resuming.
UPDATE workspace SET enabled=0,generation=generation+1 WHERE active_id IS NOT NULL;
INSERT INTO live_log SELECT generation,'upgrade',active_id,catalog_id,enabled,'migration',unixepoch()*1000000,NULL
 FROM workspace WHERE active_id IS NOT NULL;
PRAGMA user_version=3;
COMMIT;
