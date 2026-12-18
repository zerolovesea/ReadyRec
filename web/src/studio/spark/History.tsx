import { useState } from 'react'
import { ChevronRight, Database, History, Server } from 'lucide-react'
import { Button, Modal, useResource, type StudioProps } from '../ui'
import {
  active,
  isBenchmark,
  modelLabel,
  modelSearch,
  quantity,
  root,
  route,
  time,
  usesGPU,
  type Graph,
  type Job,
} from './model'
import { Compare } from './Metrics'
import { jobStateText, SnapshotTraining } from './Snapshot'
import './graph.css'

type Props = Pick<StudioProps, 'go' | 'api'>
export function JobList({ jobs, id, go }: { jobs: Job[]; id?: string; go: StudioProps['go'] }) {
  return (
    <div className="sg-jobs">
      {jobs.map((job) => (
        <button
          key={job.id}
          aria-current={id === job.id ? 'page' : undefined}
          onClick={() => go('spark', route(job.id))}
        >
          <span className={job.plan.snapshot ? 'sg-job-snapshot' : undefined}>
            <strong>{job.plan.config.name}</strong>
            <small>{job.plan.config.version_name}</small>
          </span>
          <small>
            {job.plan.cascade && '混合编排 · '}
            {usesGPU(job.plan) && 'GPU · '}
            {jobStateText(job)} ·{' '}
            {isBenchmark(job)
              ? (job.benchmarks?.length ?? 0) + ' / 27 轮'
              : job.plan.snapshot
                ? '快照 · ' + quantity(job.plan.rows) + ' 行'
                : job.plan.hive
                  ? 'Hive · ' + quantity(job.plan.rows) + ' 行'
                  : quantity(job.plan.rows / 10000) + ' 万行'}
          </small>
          <small>{time(job.created_at)}</small>
        </button>
      ))}
      {!jobs.length && <small className="pad">还没有集群任务</small>}
    </div>
  )
}
export function SparkHistory({
  api,
  go,
  label = '任务记录',
  offerSnapshot = false,
}: Props & { label?: string; offerSnapshot?: boolean }) {
  const [open, show] = useState(false)
  const [comparing, compare] = useState(false)
  const [query, filter] = useState('')
  const [snapshot, choose] = useState<Job['plan']['snapshot']>()
  const { data, error, loading, refresh } = useResource<Graph>(
    api,
    open || offerSnapshot ? root : '',
    open ? 5000 : 0,
  )
  const first = data?.snapshots?.[0]
  const jobs =
    data?.items?.filter((x) =>
      [
        x.id,
        modelSearch(x.plan),
        x.plan.config.name,
        x.plan.config.version_name,
        x.plan.feature_name,
        x.plan.snapshot && '集群快照训练 ' + x.plan.snapshot.name,
        jobStateText(x),
      ]
        .join(' ')
        .toLowerCase()
        .includes(query.toLowerCase()),
    ) ?? []
  return (
    <>
      <Button onClick={() => show(true)}>
        <History />
        {label}
      </Button>
      {offerSnapshot && !open && first && (
        <Button
          onClick={() => {
            choose(first)
            show(true)
          }}
        >
          <Database />
          集群快照训练
        </Button>
      )}
      {open && snapshot ? (
        <SnapshotTraining
          api={api}
          go={go}
          graph={data}
          error={error}
          source={snapshot}
          back={() => choose(undefined)}
          done={() => {
            choose(undefined)
            show(false)
          }}
        />
      ) : (
        open && (
          <Modal wide title="Spark 集群任务" close={() => show(false)}>
            <div className="stack">
              <div className="row">
                <input
                  type="search"
                  aria-label="搜索集群任务"
                  placeholder="搜索模型、特征或任务号"
                  value={query}
                  onChange={(e) => filter(e.target.value)}
                />
                <Button aria-pressed={comparing} onClick={() => compare(!comparing)}>
                  {comparing ? '返回列表' : '指标对比'}
                </Button>
              </div>
              {error && (
                <p role="alert">
                  {error}
                  <Button onClick={refresh}>重试</Button>
                </p>
              )}
              {loading ? (
                <small>正在读取…</small>
              ) : jobs.length && comparing ? (
                <Compare jobs={jobs} />
              ) : jobs.length ? (
                <div className="sg-table">
                  <table>
                    <thead>
                      <tr>
                        <th>模型 / 版本</th>
                        <th>算法</th>
                        <th>特征</th>
                        <th>数据量</th>
                        <th>状态</th>
                        <th>创建时间</th>
                        <th>操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {jobs.map((j) => (
                        <tr key={j.id}>
                          <td>
                            {j.plan.snapshot
                              ? j.plan.config.version_name
                              : j.plan.config.name + ' · ' + j.plan.config.version_name}
                          </td>
                          <td>
                            {usesGPU(j.plan) && 'GPU · '}
                            {isBenchmark(j) ? '三算法容量验收' : modelLabel(j.plan)}
                          </td>
                          <td>
                            {j.plan.snapshot
                              ? '快照 · ' + j.plan.snapshot.name
                              : (j.plan.hive ? 'Hive · ' : '') + j.plan.feature_name}
                          </td>
                          <td>{isBenchmark(j) ? '10 万 / 100 万 / 180 万' : quantity(j.plan.rows)}</td>
                          <td>
                            {active(j) && <i className="sg-live" />}
                            {jobStateText(j)}
                          </td>
                          <td>{time(j.created_at)}</td>
                          <td>
                            <Button
                              onClick={() => {
                                show(false)
                                go('spark', route(j.id))
                              }}
                            >
                              查看
                              <ChevronRight />
                            </Button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              ) : (
                <p className="muted">{query ? '没有匹配的任务' : '暂无自定义 Spark 任务。'}</p>
              )}
              <div className="row">
                <span className="spacer" />
                {first && (
                  <Button onClick={() => choose(first)}>
                    <Database />
                    集群快照训练
                  </Button>
                )}
                <Button
                  onClick={() => {
                    show(false)
                    go('spark', 'graph')
                  }}
                  primary
                >
                  <Server />
                  新建 Spark 任务
                </Button>
              </div>
            </div>
          </Modal>
        )
      )}
    </>
  )
}
