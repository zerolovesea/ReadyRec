import { Choice } from '../shared/Choice'
import { useMemo, useState } from 'react'
import { Archive as Box, ShieldCheck } from 'lucide-react'
import { Panel, Button, useResource } from './ui'
import { forProject, type Project } from './request'
import { algorithm } from './trainer/catalog'
import { Capacity } from './spark/Capacity'
import { Metrics } from './spark/Metrics'
import { quantity, stateText, status, time, type Job } from './spark/model'
import './spark/graph.css'

const kinds = {
  feature_version: '特征版本',
  run: '训练记录',
  spark_graph: 'Spark 集群',
  release: '发布证据',
  delivery: '文件交付',
  hive_check: 'Hive 核验',
}
type Evidence = {
  id?: string
  name?: string
  filename?: string
  delivery_id?: string
  version_name?: string
  state?: string
  verified_at?: string
  algorithm?: string
  feature_name?: string
  rows?: number
  created_at?: string
  updated_at?: string
  metrics?: Job['metrics']
  benchmarks?: Job['benchmarks']
}

function SparkEvidence({ item }: { item: Evidence }) {
  const label =
    item.state && Object.hasOwn(status, item.state)
      ? stateText(item.algorithm, item.state as Job['state'])
      : '状态未知'
  return (
    <details className="card sg-archive">
      <summary>
        {item.name} · {item.version_name} · {label}
      </summary>
      <div className="stack">
        <div className="row">
          {item.algorithm && <b>{algorithm(item.algorithm).name}</b>}
          <small>
            {item.feature_name} · {quantity(item.rows)} 行
          </small>
          <span className="spacer" />
          {item.updated_at && <small>更新于 {time(item.updated_at)}</small>}
        </div>
        {item.benchmarks?.length ? (
          <Capacity job={{ benchmarks: item.benchmarks }} />
        ) : item.metrics && Object.keys(item.metrics).length > 0 ? (
          <Metrics job={{ metrics: item.metrics }} />
        ) : (
          <small>此记录没有归档指标。</small>
        )}
      </div>
    </details>
  )
}
export default function Archive({ projects }: { projects: Project[] }) {
  const [id, choose] = useState(projects[0]?.id ?? '')
  const [kind, pick] = useState<keyof typeof kinds>('run')
  const api = useMemo(() => forProject(id), [id])
  const { data, error, loading } = useResource<{ items: Evidence[] }>(api, id ? '/history/' + kind : '')
  return (
    <div className="rr">
      <header className="rr-top">
        <img className="wordmark" alt="ReadyRec" src="/ReadyRec.svg" />
        <ShieldCheck />
        历史副本 · 只读
        <div className="spacer" />
        {id && (
          <Choice aria-label="项目" value={id} onValueChange={choose}>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </Choice>
        )}
      </header>
      <div className="rr-work" style={{ gridColumn: '1/-1' }}>
        <Panel
          toolbar={
            <>
              <Box />
              {(Object.keys(kinds) as (keyof typeof kinds)[]).map((k) => (
                <Button key={k} aria-pressed={kind === k} primary={kind === k} onClick={() => pick(k)}>
                  {kinds[k]}
                </Button>
              ))}
            </>
          }
        >
          <div className="rr-overview stack">
            <h2>
              {kinds[kind]} · {data?.items.length ?? 0}
            </h2>
            <p>
              仅展示备份时的记录。此副本已隔离在线接口、训练队列、文件交付与集群连接，历史状态不能代表当前服务。
            </p>
            {error && <p role="alert">{error}</p>}
            {loading && <small>正在读取历史副本…</small>}
            {data?.items.length === 0 && <small>没有此类归档记录。</small>}
            {data?.items.map((item, i) =>
              kind === 'spark_graph' ? (
                <SparkEvidence key={item.id || i} item={item} />
              ) : (
                <details className="card" key={item.id || item.delivery_id || i}>
                  <summary>
                    {item.name || item.filename || item.verified_at} {item.version_name} {item.state}
                  </summary>
                  <pre>{JSON.stringify(item, null, 2)}</pre>
                </details>
              ),
            )}
          </div>
        </Panel>
      </div>
    </div>
  )
}
