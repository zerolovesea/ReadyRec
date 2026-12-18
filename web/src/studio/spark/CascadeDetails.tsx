import { useState } from 'react'
import { gpuCount, shortName, title } from '../trainer/cascade'
import { isTorch, networkSummary } from '../trainer/torch'
import { Button } from '../ui'
import type { components } from './contracts'
import { quantity, type Job, type Plan } from './model'
import { Metrics } from './Metrics'
import { TorchMonitor } from './TorchMonitor'

type Run = components['schemas']['NodeRun']
const states: Record<Run['state'], string> = {
  queued: '等待中',
  training: '训练中',
  trained: '已训练',
  predicting: '推理中',
  predicted: '已推理',
  failed: '失败',
  cancelled: '已取消',
  unknown: '待核实',
}
export function CascadeFacts({ plan: p }: { plan: Plan }) {
  const steps = p.cascade?.nodes ?? []
  const gpu = gpuCount(steps)
  return (
    <div className="stack sg-facts">
      <div className="row">
        <b>
          {p.config.name} · {p.config.version_name}
        </b>
        <small>
          混合编排 · {steps.length} 个节点 · {gpu} 个 GPU 模型
        </small>
      </div>
      <div className="sg-kpis">
        <div>
          <small>输入行数</small>
          <b>{quantity(p.rows)}</b>
        </div>
        <div>
          <small>候选输出</small>
          <b>Top {p.config.params.top_k}</b>
        </div>
        <div>
          <small>每类上限</small>
          <b>{p.config.params.group_limit}</b>
        </div>
      </div>
      <small>
        {p.hive ? 'Hive' : 'MovieLens'} · {p.feature_name} · {p.columns.length} 列 · default 队列
      </small>
      {p.folds && (
        <small>
          训练 {quantity(p.folds.train)} · 验证 {quantity(p.folds.valid)} · 测试 {quantity(p.folds.test)}
        </small>
      )}
      <div className="sg-table" tabIndex={0}>
        <table aria-label="混合编排执行顺序">
          <thead>
            <tr>
              <th>节点</th>
              <th>模型与版本</th>
              <th>上游</th>
              <th>池 / 输出</th>
              <th>融合权重</th>
              <th>训练资源</th>
            </tr>
          </thead>
          <tbody>
            {steps.map((n, i) => (
              <tr key={n.id}>
                <td>
                  {title[n.stage]} · {n.id}
                </td>
                <td>
                  {shortName(n.config.algorithm)} · {n.config.version_name}
                  <small className="sg-architecture">{networkSummary(n.config, p.columns)}</small>
                </td>
                <td>{n.inputs.join('、') || '特征'}</td>
                <td>
                  {n.config.params.pool} / {n.limit}
                </td>
                <td>{i === steps.length - 1 ? '—' : n.weight}</td>
                <td>
                  {n.executors} × {n.cores} 核 · {n.memory_mb / 1024} GiB
                  {isTorch(n.config.algorithm) ? ' + GPU' : ''}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <small>
        训练按节点单独拟合。批量推理时合并上游候选，按加权倒数排名去重、截断，再交给下游打分。最终多样性系数{' '}
        {steps.at(-1)?.diversity}。
      </small>
      <details>
        <summary>核对节点参数与签名</summary>
        <div className="stack">
          <small>特征签名 {p.signature}</small>
          <small>计划摘要 {p.digest}</small>
          {steps.map((n) => (
            <div key={n.id}>
              <b>
                {n.id} · {n.config.name} · {n.config.version_name}
              </b>
              <pre>{JSON.stringify({ ...n.config.params, gpu: p.node_gpus?.[n.id] }, null, 2)}</pre>
            </div>
          ))}
        </div>
      </details>
    </div>
  )
}
export function CascadeRuns({ job }: { job: Job }) {
  const [chosen, select] = useState('')
  const steps = job.plan.cascade?.nodes ?? []
  const runs = new Map((job.node_runs ?? []).map((run) => [run.id, run]))
  const live = job.node_runs?.find((r) => ['training', 'predicting', 'failed', 'unknown'].includes(r.state))
  const step = steps.find((n) => n.id === (chosen || live?.id)) ?? steps.at(-1)
  if (!step) return null
  const run = runs.get(step.id),
    gpu = job.plan.node_gpus?.[step.id]
  const plan = { ...job.plan, config: step.config, gpu, cascade: undefined }
  const metrics = run?.metrics ?? {}
  const count =
    job.node_runs?.filter((r) => r.state === 'predicted' || (job.phase === 'train' && r.state === 'trained'))
      .length ?? 0
  return (
    <section className="stack sg-cascade-runs" aria-label="节点运行情况">
      <div className="row">
        <b>节点运行情况</b>
        <small>
          {job.phase === 'train' ? '训练' : '推理'}已完成 {count} / {steps.length}
        </small>
        <span className="spacer" />
        {live && (
          <Button aria-pressed={!chosen} onClick={() => select('')}>
            跟随运行节点
          </Button>
        )}
      </div>
      <div className="sg-node-tabs" role="group" aria-label="查看节点指标">
        {steps.map((n) => {
          const r = runs.get(n.id)
          return (
            <Button key={n.id} aria-pressed={n === step} onClick={() => select(n.id)}>
              <small>
                {title[n.stage]} · {n.id}
              </small>
              <b>{shortName(n.config.algorithm)}</b>
              <span>
                {r?.state === 'training' || r?.state === 'predicting' ? <i className="sg-live" /> : null}
                {r ? states[r.state] : '等待中'} · {isTorch(n.config.algorithm) ? 'GPU' : 'Spark'}
              </span>
            </Button>
          )
        })}
      </div>
      <div className="row">
        <b>
          {step.config.name} · {step.config.version_name}
        </b>
        <small>
          {step.executors} 个执行器 × {step.cores} 核 · {step.memory_mb / 1024} GiB
        </small>
        {run?.train_app && <small>训练 {run.train_app}</small>}
        {run?.app && run.app !== run.train_app && <small>YARN {run.app}</small>}
      </div>
      <small>验证与测试指标来自该节点的独立离线评估。整图名单覆盖率在全部节点推理完成后统计。</small>
      {run?.error && <p role="alert">{run.error}</p>}
      {gpu && (run?.torch || run?.state === 'training') && (
        <TorchMonitor
          key={'torch-' + step.id}
          job={{ ...job, plan, torch: run.torch, metrics }}
          nodeState={run.state}
        />
      )}
      {Object.keys(metrics).length > 0 && <Metrics key={'metrics-' + step.id} job={{ metrics }} />}
    </section>
  )
}
