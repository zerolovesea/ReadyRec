import {
  projectionInvalidated,
  invalidationNotice,
  sparkRolledBack,
  rollbackNotice,
} from '../task/availability'
import { useEffect, useState } from 'react'
import { ArrowRight, ArrowUpRight, CalendarDays, Plus, Server } from 'lucide-react'
import { Build } from '../api/check-v2'
import type { V2 } from '../api/client'
import type { Control } from '../task/Live'
import { useAction } from '../shared/hooks'
import { Failure, display } from '../shared/ui'
import { Timeline } from './Timeline'
import { Sequence } from './Sequence'
import { feedback, short } from './insight'

type Props = {
  control: Control
  create: () => void
  open: (id: string) => void
  next: (i: number) => void
  ops: () => void
  resume: () => void
  busy: boolean
}
const format = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 })

/** 总览限定为已知版本的场景统计。不将构建覆盖或导出的行数当作用户曝光。 */
export function Overview({ control, create, open, next, ops, resume, busy }: Props) {
  const { workspace: w, protocol, client } = control
  const [selection, select] = useState(0)
  const small = 'pending_tables' in w ? w : undefined
  const spark = 'spark' in w ? w.spark : undefined
  const rollback = sparkRolledBack(w)
  const current = small?.latest_build
  const latest =
    'recent_jobs' in w
      ? w.recent_jobs.find((j) => j.kind === 'builds' && j.status === 'ready')?.id
      : small?.latest_ready_id
  const invalid = projectionInvalidated(w)
  const target = invalid
    ? undefined
    : (w.publishable_id ?? (rollback ? undefined : (w.live.active_id ?? latest)))
  const [result, save] = useState<V2['Build']>()
  const { run, error, busy: loading } = useAction()
  useEffect(() => {
    if (protocol === 'v2' && target)
      void run(
        (signal) => client.request('/v2/builds/' + encodeURIComponent(target), Build, { signal }),
        save,
      )
  }, [target, protocol, client, run])
  const online = result?.build_id === target ? result : undefined
  const counters = small?.feedback_summary?.filter((row) => row.build_id === w.live.active_id) ?? []
  const summary = small?.feedback_series?.filter((row) => row.build_id === w.live.active_id) ?? []
  const activity = summary.length > 0 || counters.some((r) => r.requests || r.impressions)
  const coverage = online?.coverage ?? []
  const report = current?.report
  const reportID = activity
    ? w.live.active_id
    : (online?.build_id ?? (report ? current?.build_id : undefined))
  const version =
    reportID === w.live.active_id
      ? w.live.enabled
        ? '线上版本'
        : '已暂停版本'
      : reportID === w.publishable_id
        ? '待审核版本'
        : '历史版本'
  const byScene = activity
    ? (summary.length ? [] : counters).map((row) => ({ label: row.scene, stats: feedback([row]) }))
    : report
      ? report.scene_reports.map((row) => ({
          label: row.scene,
          stats: [report.active_count, row.covered_count, row.matched_subjects, row.limited_count],
        }))
      : coverage.map((row) => ({
          label: row.scene,
          stats: [row.processed, row.nonempty, row.cold, row.rows],
        }))
  const stats = activity
    ? feedback(summary.length ? summary : counters)
    : report
      ? [report.active_count, report.covered_count, report.matched_subjects ?? 0, report.limited_count]
      : coverage.length
        ? [0, 1, 2, 3].map((i) => byScene.reduce((n, s) => n + s.stats[i], 0))
        : []
  const labels = activity
    ? ['推荐请求', '实际曝光', '推荐点击', '曝光点击率']
    : report
      ? ['上架内容', '有推荐的内容', '匹配人数', '受限内容']
      : ['处理人次', '有结果人次', '冷启动人次', '名单明细']
  const status = rollback
    ? '已回退 · 停用'
    : w.live.enabled
      ? '推荐已启用'
      : w.live.active_id
        ? '推荐已暂停'
        : '尚未发布'
  const hasWork = Boolean(small?.latest_dataset_id || ('recent_jobs' in w && w.recent_jobs.length))
  const files = small?.pending_tables.length
  const hours = Array.from(new Set(summary.map((s) => s.start))).sort()
  const series = activity && hours.length > 0
  const single = coverage.length === 1 ? coverage[0] : undefined
  const points = single
    ? [
        { label: '已处理', value: single.processed },
        { label: '有结果', value: single.nonempty },
        { label: '冷启动', value: single.cold },
        { label: '条数不足', value: single.short },
        { label: '空结果', value: single.empty },
      ]
    : series
      ? hours.map((start) => {
          const value = feedback(summary.filter((b) => b.start === start))[selection]
          return {
            label: new Date(start).toLocaleString('zh-CN', {
              month: '2-digit',
              day: '2-digit',
              hour: '2-digit',
              minute: '2-digit',
              hour12: false,
            }),
            value: value ?? null,
          }
        })
      : byScene
          .filter((s) => s.stats[selection] !== undefined)
          .map((s) => ({ label: s.label, value: s.stats[selection] }))
  if (invalid)
    return (
      <div
        className="projection-invalid"
        data-spark-purpose={spark?.purpose}
        data-date={spark?.business_date}
      >
        <div className="title">
          <h1>推荐总览</h1>
        </div>
        <section className="prerequisite">
          <img src="/process-2.svg" width="198" height="172" alt="" />
          <h2>主体投影已失效</h2>
          <p>{invalidationNotice}</p>
          <button className="primary" onClick={ops}>
            查看运维与回执
          </button>
        </section>
      </div>
    )
  return (
    <>
      <div className="title">
        <h1>推荐总览</h1>
        <div className="tools">
          {reportID && !activity && (
            <span className="caption" title={reportID}>
              {version} · {short(reportID)}
            </span>
          )}
          {activity && (
            <span className="caption">
              <CalendarDays size={15} />
              {series
                ? '最近 48 小时'
                : display(counters[0].start).slice(5, 10) + ' 至 ' + display(counters[0].end).slice(5, 10)}
            </span>
          )}
          {spark ? (
            <button className="primary" disabled={busy} onClick={create}>
              <Server size={16} />
              {rollback ? (w.publishable_id ? '核对新名单' : '准备新名单') : 'Spark 任务'}
            </button>
          ) : target ? (
            <button className="primary" disabled={busy} onClick={() => open(target)}>
              预览推荐 <ArrowUpRight size={16} />
            </button>
          ) : (
            <button className="primary" disabled={busy} onClick={create}>
              <Plus size={16} />
              新任务
            </button>
          )}
        </div>
      </div>
      {rollback && (
        <p className="warning" role="status">
          {rollbackNotice}
        </p>
      )}
      <Failure error={error} />
      {stats.length > 0 ? (
        <div className="overview">
          <div className="stats">
            {labels.map((name, i) =>
              single ? (
                <div className="metric" key={name}>
                  <span>{name}</span>
                  <b>{format.format(stats[i])}</b>
                </div>
              ) : (
                <button className="quiet" aria-pressed={selection === i} key={name} onClick={() => select(i)}>
                  <span>{name}</span>
                  <b>
                    {stats[i] === undefined
                      ? '—'
                      : format.format(stats[i]) + (i === 3 && activity ? '%' : '')}
                  </b>
                </button>
              ),
            )}
          </div>
          {points.some((p) => p.value !== null) ? (
            <Timeline
              key={selection}
              initial={single ? 1 : undefined}
              title={
                single
                  ? '名单覆盖 · ' + single.scene
                  : labels[selection] +
                    (activity ? ' · 按请求时间归因' : report ? ' · 最近构建' : ' · 全场景合计')
              }
              suffix={activity && selection === 3 ? '%' : ''}
              bars={!series}
              legend={single ? '人次 · 各项可重叠' : series ? '每小时' : '按场景'}
              points={points}
            />
          ) : (
            <p>尚无曝光，暂无点击率。</p>
          )}
        </div>
      ) : loading ? (
        <div className="waiting" role="status">
          正在读取名单覆盖…
        </div>
      ) : (
        <section className="first-run">
          <div className="start-copy">
            <h2>{spark ? spark.name : hasWork || files ? '继续准备推荐' : '开始第一份推荐'}</h2>
            <p>
              {spark
                ? [
                    spark.purpose === 'public_replay' ? '公开数据回放' : '推荐任务',
                    spark.queue,
                    spark.business_date,
                  ].join(' · ')
                : hasWork
                  ? '已保存的任务可以从版本管理中恢复。'
                  : files
                    ? '已有 ' + files + ' 张表可用，确认字段映射后即可继续。'
                    : protocol === 'v1'
                      ? '从一张内容表开始，核对推荐结果后再发布。'
                      : '导入已登记的课程任务，按学习历史生成每日名单。'}
            </p>
          </div>
          <Sequence batch={protocol === 'v2'} start={next} />
          <button onClick={resume} className="primary">
            {spark
              ? hasWork
                ? '继续 Spark 任务'
                : '核对登记配置'
              : hasWork
                ? '查看最近任务'
                : files
                  ? '继续映射'
                  : protocol === 'v1'
                    ? '连接数据源'
                    : '创建课程任务'}
            <ArrowRight size={16} />
          </button>
        </section>
      )}
      <div className="summary-line">
        <span>
          <i className={'signal ' + (!rollback && w.live.enabled ? 'green' : '')} />
          {status}
        </span>
        {rollback ? (
          <span title={w.live.catalog_id ?? ''}>最新目录 {short(w.live.catalog_id)}</span>
        ) : (
          w.live.active_id && (
            <button className="quiet" title={w.live.active_id} onClick={() => open(w.live.active_id ?? '')}>
              {spark && !w.live.enabled ? '已暂停版本' : '线上版本'} {short(w.live.active_id)}
              <ArrowUpRight size={14} />
            </button>
          )
        )}
        <span>
          {protocol === 'v1'
            ? '小表推荐'
            : spark
              ? spark.purpose === 'public_replay'
                ? 'Spark · 公开回放'
                : 'Spark 批处理'
              : '课程批处理'}
        </span>
        <button className="quiet trailing" onClick={ops}>
          查看运维
          <ArrowRight size={15} />
        </button>
      </div>
    </>
  )
}
