-- 可执行的时间边界算例。仅用于空的 SQLite 测试库，时间采用相对同一原点的秒数。
-- 生产适配时按域、来源和场景限定输入，转换为 UTC 微秒。所有表都已去重。
CREATE TABLE shown (
    request_id TEXT, item TEXT, pos INTEGER, decision INTEGER NOT NULL,
    shown_at INTEGER NOT NULL, received INTEGER NOT NULL,
    PRIMARY KEY(request_id,item,pos),
    CHECK (decision <= shown_at AND shown_at <= received)
) STRICT, WITHOUT ROWID;
CREATE TABLE feature (
    item TEXT, start INTEGER, revision INTEGER, stop INTEGER, available INTEGER NOT NULL,
    value REAL, PRIMARY KEY(item,start,revision), CHECK(stop IS NULL OR stop > start)
) STRICT, WITHOUT ROWID;
CREATE TABLE action (
    event_id TEXT PRIMARY KEY, request_id TEXT NOT NULL, item TEXT NOT NULL, pos INTEGER NOT NULL,
    task TEXT NOT NULL, occurred INTEGER NOT NULL, received INTEGER NOT NULL,
    CHECK(occurred <= received)
) STRICT;
CREATE TABLE objective (task TEXT PRIMARY KEY, window_s INTEGER NOT NULL CHECK(window_s>0)) STRICT;
CREATE TABLE watermark (
    task TEXT, through_s INTEGER, received INTEGER NOT NULL,
    PRIMARY KEY(task,through_s), CHECK(through_s<=received)
) STRICT, WITHOUT ROWID;

-- 先找决策时已知的最新修订，再判断有效区间。修订缩短区间时不能复活旧记录。
CREATE VIEW visible AS
WITH ranked AS (
    SELECT e.request_id,e.item,e.pos,e.decision,f.stop,f.value,
           row_number() OVER (PARTITION BY e.request_id,e.item,e.pos,f.start
                              ORDER BY f.revision DESC) AS rn
    FROM shown e JOIN feature f ON e.item=f.item AND f.start<=e.decision
                              AND f.available<=e.decision
)
SELECT request_id,item,pos,value FROM ranked
WHERE rn=1 AND (stop IS NULL OR decision<stop);

-- 09:00 是原点。B 仅返回，未展示。A 的特征在 09:05 才到，点击在 09:03 发生。
INSERT INTO shown VALUES ('q','A',1,0,0,1);
INSERT INTO feature VALUES ('A',-600,1,NULL,300,0.8);
INSERT INTO action VALUES ('c1','q','A',1,'click',180,182);
INSERT INTO objective VALUES ('click',1800),('complete',86400);
INSERT INTO watermark VALUES ('click',1800,1900),('complete',86400,86400);
