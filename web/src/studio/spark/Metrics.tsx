import { Choice } from '../../shared/Choice'
import { useState } from 'react'
import { Button } from '../ui'
import { CompareEpochs } from './TorchMonitor'
import { quantity, type Job } from './model'
import { caption, display, overview, priority, raw } from './measures'

export function SelectionReport({ job, open }: { job: Job; open: () => void }) {
  const values = job.metrics ?? {}
  const columns = job.plan.columns ?? []
  const kept: string[] = [],
    removed: string[] = []
  const complete =
    columns.length > 0 &&
    new Set(columns).size === columns.length &&
    (values['train/input_width'] === undefined || values['train/input_width'] === columns.length) &&
    Object.keys(values).filter((k) => k.startsWith('train/selected_')).length === columns.length &&
    columns.every((name, index) => {
      const mark = values['train/selected_' + index]
      if (mark !== 0 && mark !== 1) return false
      const group = mark === 1 ? kept : removed
      group.push(name)
      return true
    }) &&
    kept.length > 0 &&
    values['train/selected'] === kept.length &&
    Number.isFinite(values['train/retention']) &&
    Math.abs(values['train/retention'] - kept.length / columns.length) < 1e-5
  return (
    <section aria-label="独立特征筛选" className="stack">
      <div className="row">
        <b>训练分区筛选结果</b>
        <span className="spacer" />
        <Button onClick={open}>打开特征工程</Button>
      </div>
      {complete ? (
        <div className="sg-three">
          {[kept, removed].map((items, i) => {
            const title = i ? '未保留列' : '保留列'
            return (
              <div className="card stack sg-columns" key={title}>
                <b>
                  {title} · {items.length}
                </b>
                {items.length ? (
                  <ul aria-label={title}>
                    {items.map((name) => (
                      <li key={name}>
                        <code>{name}</code>
                      </li>
                    ))}
                  </ul>
                ) : (
                  <small>无</small>
                )}
              </div>
            )
          })}
        </div>
      ) : (
        <p role="alert">筛选标记不完整或与统计值不符，请刷新任务后核对。</p>
      )}
      <small>本次仅生成筛选报告，原特征版本保持不变。可在特征工程调整字段并另存新版本。</small>
    </section>
  )
}
type MetricJob = Pick<Job, 'metrics'> & Partial<Pick<Job, 'plan'>>

function SnapshotMatrix({ job }: { job: MetricJob }) {
  const fold = job.plan?.snapshot?.folds.test
  const [tp, fn, fp, tn] = ['tp', 'fn', 'fp', 'tn'].map((key) => job.metrics?.['test/' + key] ?? NaN)
  if (
    !fold ||
    ![tp, fn, fp, tn].every((n) => Number.isSafeInteger(n) && n >= 0) ||
    tp + fn + fp + tn !== fold
  )
    return null
  return (
    <section className="stack sg-matrix" aria-label="测试集混淆矩阵">
      <div className="row">
        <b>测试集混淆矩阵</b>
        <small>
          决策阈值 {job.plan?.config.params.threshold} · {quantity(fold)} 个主体
        </small>
      </div>
      <div className="sg-table">
        <table aria-label="测试集分类结果">
          <thead>
            <tr>
              <th scope="col">真实标签</th>
              <th scope="col">预测为正</th>
              <th scope="col">预测为负</th>
              <th scope="col">合计</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <th scope="row">正样本</th>
              <td>
                {quantity(tp)} <small>命中</small>
              </td>
              <td>
                {quantity(fn)} <small>漏报</small>
              </td>
              <td>{quantity(tp + fn)}</td>
            </tr>
            <tr>
              <th scope="row">负样本</th>
              <td>
                {quantity(fp)} <small>误报</small>
              </td>
              <td>
                {quantity(tn)} <small>正确排除</small>
              </td>
              <td>{quantity(fp + tn)}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <small>同一时点按主体切分。正负样本比例会影响精确率和准确率，跨日效果还需在后续日期验证。</small>
    </section>
  )
}

export function Metrics({ job }: { job: MetricJob }) {
  const values = job.metrics ?? {}
  const keys = Object.keys(values)
  const [all, more] = useState(false)
  return (
    <div className="stack">
      <div className="row">
        <b>实测指标</b>
        <small>已返回 {keys.length} 项</small>
        <span className="spacer" />
        {keys.length > 0 && (
          <Button aria-expanded={all} onClick={() => more(!all)}>
            {all ? '收起' : '全部指标'}
          </Button>
        )}
      </div>
      {!keys.length ? (
        <p className="muted">等待集群返回。仅展示实际采集值。</p>
      ) : (
        <>
          <div className="sg-kpis">
            {overview(keys).map((k) => (
              <div key={k} title={k + ' · ' + raw(k, values[k])}>
                <small>{caption(k)}</small>
                <b>{display(k, values[k])}</b>
              </div>
            ))}
          </div>
          {job.plan?.snapshot && <SnapshotMatrix job={job} />}
          {all && (
            <div className="sg-table" role="region" tabIndex={0} aria-label="全部实测指标">
              <table>
                <thead>
                  <tr>
                    <th>指标</th>
                    <th>测量值</th>
                    <th>原始值</th>
                    <th>字段</th>
                  </tr>
                </thead>
                <tbody>
                  {priority(keys).map((k) => (
                    <tr key={k}>
                      <td>{caption(k)}</td>
                      <td>{display(k, values[k])}</td>
                      <td>{raw(k, values[k])}</td>
                      <td>{k}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </div>
  )
}

type Datum = { label: string; context?: string; value?: number; color?: number }
export function MeasureBars({ rows, metric }: { rows: Datum[]; metric: string }) {
  const points = rows.flatMap((r) => (r.value == null || !Number.isFinite(r.value) ? [] : [r.value]))
  const min = Math.min(0, ...points),
    max = Math.max(0, ...points)
  const axis = (n: number) => (100 * (n - min)) / (max - min || 1) + '%'
  return (
    <figure className="sg-bars" tabIndex={0} aria-label={caption(metric) + '对比'}>
      {rows.map(({ label, context, value, color }, i) => (
        <div
          key={i}
          title={[context, label, value == null ? '无数据' : raw(metric, value)].filter(Boolean).join(' · ')}
        >
          <span>
            {label}
            {context && <small>{context}</small>}
          </span>
          <span className="sg-track" aria-hidden="true">
            {value != null && Number.isFinite(value) && (
              <i
                data-color={color}
                style={{
                  left: axis(Math.min(0, value)),
                  width: (100 * Math.abs(value)) / (max - min || 1) + '%',
                }}
              />
            )}
          </span>
          <strong>{display(metric, value)}</strong>
        </div>
      ))}
    </figure>
  )
}

export function Compare({ jobs }: { jobs: Job[] }) {
  const [chosen, select] = useState('')
  const [size, filter] = useState('')
  const runs = jobs.filter((j) => !j.benchmarks?.length && Object.keys(j.metrics ?? {}).length)
  const sameSize = (j: Job) => !size || String(j.plan.rows) === size
  const scoped = jobs.filter(sameSize)
  const group = runs.filter(sameSize)
  const keys = priority(Array.from(new Set(group.flatMap((j) => Object.keys(j.metrics ?? {})))))
  const metric = keys.includes(chosen) ? chosen : keys[0]
  if (!runs.length)
    return (
      <div className="stack">
        <small>训练完成后可对比不同版本的实测指标。</small>
        <CompareEpochs jobs={scoped} />
      </div>
    )
  return (
    <div className="stack">
      <div className="row sg-controls">
        <Choice aria-label="对比指标" value={metric || ''} onValueChange={select}>
          {keys.map((k) => (
            <option key={k} value={k}>
              {caption(k)}
            </option>
          ))}
        </Choice>
        <Choice aria-label="按输入规模筛选" value={size} onValueChange={filter}>
          <option value="">全部规模</option>
          {[...new Set(runs.map((j) => j.plan.rows))].map((rows) => (
            <option key={rows} value={rows}>
              {quantity(rows)} 行
            </option>
          ))}
        </Choice>
      </div>
      <CompareEpochs jobs={scoped} />
      <small>各版本最新实测值。请结合输入规模、特征与样本切分解读差异。横线表示未返回。</small>
      {metric && (
        <MeasureBars
          metric={metric}
          rows={group.map((j) => ({
            label: j.plan.snapshot
              ? j.plan.config.version_name
              : j.plan.config.name + ' · ' + j.plan.config.version_name,
            context: j.plan.snapshot
              ? '快照 · ' + j.plan.columns.length + ' 列 · ' + quantity(j.plan.rows) + ' 行'
              : (j.plan.hive ? 'Hive · ' : '') + j.plan.feature_name + ' · ' + quantity(j.plan.rows) + ' 行',
            value: j.metrics[metric],
          }))}
        />
      )}
    </div>
  )
}
