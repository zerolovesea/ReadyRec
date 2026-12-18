-- SQLite 合成算例。时间为自同一日 00:00 起的分钟数，键均为虚构代号。
-- 单一获准用途，当前授权、事件去重、来源完整性已由上游检查。不是应用迁移。
CREATE TABLE anchor (
  sample TEXT PRIMARY KEY, domain TEXT NOT NULL, num TEXT NOT NULL, t INTEGER NOT NULL
) STRICT;
CREATE TABLE binding (
  domain TEXT, num TEXT, start INTEGER, rev INTEGER, stop INTEGER,
  known INTEGER NOT NULL, subject TEXT NOT NULL,
  PRIMARY KEY(domain,num,start,rev), CHECK(stop IS NULL OR stop>start)
) STRICT, WITHOUT ROWID;
CREATE TABLE activity (
  domain TEXT, source TEXT, event_id TEXT, num TEXT NOT NULL, at INTEGER NOT NULL,
  known INTEGER NOT NULL, PRIMARY KEY(domain,source,event_id), CHECK(at<=known)
) STRICT, WITHOUT ROWID;
CREATE TABLE preference (
  domain TEXT, subject TEXT, tag TEXT, PRIMARY KEY(domain,subject,tag)
) STRICT, WITHOUT ROWID;
CREATE TABLE observation (
  domain TEXT, subject TEXT, feature TEXT, at INTEGER, rev INTEGER,
  known INTEGER NOT NULL, value REAL,
  PRIMARY KEY(domain,subject,feature,at,rev), CHECK(at<=known)
) STRICT, WITHOUT ROWID;

INSERT INTO anchor VALUES ('early','music','N01',600),('later','music','N01',660),
  ('handover','music','N01',720),('cold','music','N02',720);
INSERT INTO binding VALUES ('music','N01',0,1,NULL,0,'A'),('music','N01',0,2,720,720,'A'),
  ('music','N01',720,1,NULL,720,'B'),('music','N02',0,1,NULL,0,'C'),
  ('other','N01',0,1,NULL,0,'X');
INSERT INTO preference VALUES ('music','A','live'),('music','A','jazz'),('music','B','pop');
INSERT INTO activity VALUES ('music','app','1','N01',505,510),
  ('music','app','2','N01',555,560),('music','app','3','N01',565,569),
  ('music','app','4','N01',590,610),('music','app','5','N01',720,720);
INSERT INTO observation VALUES ('music','A','score',540,1,545,8),
  ('music','A','score',570,1,575,12),('music','A','score',570,2,630,15),
  ('music','A','balance',570,1,572,999),('music','B','score',720,1,720,3);

-- 同一决策的查询键和事件键分别解析。先筛可知修订，再按各自业务时刻取区间。
CREATE VIEW points AS
SELECT sample,domain,num,t,t AS point,'' AS source,'' AS eid FROM anchor
UNION ALL
SELECT a.sample,a.domain,a.num,a.t,e.at,e.source,e.event_id
FROM anchor a JOIN activity e USING(domain,num)
WHERE e.at>=a.t-180 AND e.at<a.t AND e.known<=a.t;

CREATE VIEW resolved AS
WITH versions AS (
  SELECT p.sample,p.source,p.eid,p.point,b.subject,b.stop,
    row_number() OVER (PARTITION BY p.sample,p.source,p.eid,b.start ORDER BY b.rev DESC) AS rn
  FROM points p JOIN binding b USING(domain,num)
  WHERE b.known<=p.t AND b.start<=p.point
)
SELECT sample,source,eid,subject FROM versions
WHERE rn=1 AND (stop IS NULL OR point<stop);

-- 先检查该视图。出现冲突或缺口应隔离，不能挑一条继续。
CREATE VIEW identity_issues AS
SELECT p.sample,p.source,p.eid,count(r.subject) AS matches
FROM points p LEFT JOIN resolved r USING(sample,source,eid)
GROUP BY p.sample,p.source,p.eid HAVING count(r.subject)<>1;

CREATE VIEW profiles AS
WITH base AS (
  SELECT a.*,r.subject FROM anchor a JOIN resolved r USING(sample)
  WHERE r.source='' AND r.eid=''
    AND NOT EXISTS (SELECT 1 FROM identity_issues i WHERE i.sample=a.sample)
), counts AS (
  SELECT b.sample,count(*) AS plays FROM base b JOIN resolved r USING(sample,subject)
  WHERE r.source<>'' GROUP BY b.sample
), tags AS (
  SELECT b.sample,count(*) AS ntags FROM base b JOIN preference p USING(domain,subject)
  GROUP BY b.sample
), readings AS (
  SELECT b.sample,o.value,o.at,o.rev,
    row_number() OVER (PARTITION BY b.sample ORDER BY o.at DESC,o.rev DESC) AS rn
  FROM base b JOIN observation o USING(domain,subject)
  WHERE o.feature='score' AND o.at<=b.t AND o.known<=b.t AND b.t-o.at<120
)
SELECT b.sample,b.subject,coalesce(c.plays,0) AS plays,coalesce(g.ntags,0) AS ntags,
       f.value,f.at,f.rev FROM base b
LEFT JOIN counts c USING(sample) LEFT JOIN tags g USING(sample)
LEFT JOIN readings f ON f.sample=b.sample AND f.rn=1;
