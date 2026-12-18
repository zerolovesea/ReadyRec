-- 绑定 :cutoff 为本段可知时刻。features 重叠和违反水位承诺的迟报由调用者拒绝。
WITH base AS (
    SELECT e.*,o.task,e.shown_at+o.window_s AS end_s
    FROM shown e CROSS JOIN objective o WHERE e.received<=:cutoff
), ready AS (
    SELECT b.*,
           (SELECT min(w.received) FROM watermark w
            WHERE w.task=b.task AND w.through_s>=b.end_s) AS complete_at
    FROM base b
)
SELECT r.request_id,r.item,r.pos,r.task,f.value,
       CASE WHEN r.complete_at<=:cutoff THEN EXISTS (
           SELECT 1 FROM action a
           WHERE a.request_id=r.request_id AND a.item=r.item AND a.pos=r.pos
             AND a.task=r.task AND a.occurred>=r.shown_at AND a.occurred<r.end_s
             AND a.received<=:cutoff
       ) ELSE 0 END AS y,
       CASE WHEN r.complete_at<=:cutoff THEN 1 ELSE 0 END AS mask
FROM ready r LEFT JOIN visible f USING(request_id,item,pos)
ORDER BY r.request_id,r.item,r.pos,r.task;
