import { Choice } from '../../shared/Choice'
import { Indicator } from '../Motion'
import { caption } from '../spark/measures'
import { Evaluation, MetricDetails } from './Evaluation'
import { MetricHistory } from './MetricHistory'
import { SparkHistory } from '../spark/History'
import { useState } from 'react'
import { ForestSummary } from './ForestSummary'
import { Comparison } from './Comparison'
import { PredictionRows } from './PredictionRows'
import {
  ArrowRight,
  BadgeCheck,
  Box,
  Copy,
  FlaskConical,
  ListRestart,
  Play,
  Search,
  ShieldCheck,
} from 'lucide-react'
import { type StudioProps, Panel, Button, Field, Modal, useResource } from '../ui'
import type { FeatureVersion, Snapshot } from '../data/types'
import type { Run, Replay, OutcomeEvaluation } from './types'
import { algorithm, stateNames, taskNames } from './catalog'

function value(x: number | undefined) {
  return x === undefined ? '—' : x.toLocaleString('zh-CN', { maximumFractionDigits: 6 })
}
const replayMetrics: Record<string, string> = {
  'replay/subjects': '主体数',
  'replay/outputs': '输出数',
  'replay/mean_score': '平均预测值',
}
function metricsTable(m: Record<string, number>) {
  const pairs = Object.entries(m)
  if (!pairs.length) return <p className="muted">没有可用的独立指标。</p>
  return (
    <table>
      <thead>
        <tr>
          <th>指标</th>
          <th>数值</th>
        </tr>
      </thead>
      <tbody>
        {pairs.map(([key, x]) => (
          <tr key={key}>
            <td title={key}>{replayMetrics[key] ?? caption(key)}</td>
            <td>{value(x)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function EvaluateOutcomes({
  api,
  path,
  snapshots,
}: {
  api: StudioProps['api']
  path: string
  snapshots: Snapshot[]
}) {
  const [id, choose] = useState('')
  const [selected, evaluate] = useState('')
  const { data, error, loading, refresh } = useResource<OutcomeEvaluation>(
    api,
    selected ? path + '?snapshot_id=' + encodeURIComponent(selected) : '',
  )
  return (
    <div className="stack">
      <Field label="真实结果快照" hint="按训练配方的主体、物品和事件时间匹配成熟标签，沿用原预测输入。">
        <Choice
          value={id}
          onValueChange={(value) => {
            choose(value)
            evaluate('')
          }}
        >
          <option value="">选择已补录标签的快照</option>
          {snapshots.map((s) => (
            <option value={s.id} key={s.id}>
              {s.name || s.base} · {s.id.slice(-8)}
            </option>
          ))}
        </Choice>
      </Field>
      <div className="row">
        <Button disabled={!id} busy={loading} onClick={() => (id === selected ? refresh() : evaluate(id))}>
          补评估
        </Button>
        {data && (
          <small role="status">
            匹配 {data.matched} / {data.rows} 行 · {new Date(data.as_of).toLocaleString()}
          </small>
        )}
      </div>
      {error && <p role="alert">{error}</p>}
      {data && metricsTable(data.metrics)}
    </div>
  )
}

function VersionDetail({
  run,
  items,
  refresh,
  ...props
}: StudioProps & { run: Run; items: Run[]; refresh: () => void }) {
  const { go, api, notice } = props
  const [query, search] = useState(''),
    [tab, select] = useState(0)
  const [decision, decide] = useState<'' | 'approved' | 'rejected' | 'revoked'>(''),
    [reason, explain] = useState('')
  const [error, show] = useState(''),
    [busy, wait] = useState(false),
    [choice, choose] = useState('')
  const endpoint = '/model-versions/' + encodeURIComponent(run.id)
  const versions = useResource<{ items: FeatureVersion[] }>(api, '/feature-versions')
  const replays = useResource<{ items: Replay[] }>(api, endpoint + '/replays')
  const input = versions.data?.items.find((v) => v.id === (choice || run.feature_version))
  const supervised = run.task === 'classification' || run.task === 'regression'
  const snapshots = useResource<{ items: Snapshot[] }>(api, tab === 2 && supervised ? '/snapshots' : '')
  const snapshot = snapshots.data?.items.find((s) => choice === 'snapshot:' + s.id)
  const prediction = supervised && (!!snapshot || input?.label_kind === 'none')
  const review = run.approval === 'pending'
  const deployment = run.approved && run.task !== 'selection'
  const canReplay = review || run.approved
  async function approve() {
    if (!decision || busy || !reason.trim()) return
    wait(true)
    show('')
    try {
      await api(
        endpoint + '/approval',
        { decision, reason: reason.trim(), digest: run.digest, revision: run.revision },
        'PUT',
      )
      notice(run.version_name + ' ' + stateNames[decision])
      decide('')
      explain('')
      refresh()
    } catch (e) {
      show((e as Error).message)
    } finally {
      wait(false)
    }
  }
  async function replay() {
    const request = snapshot ? { snapshot_id: snapshot.id } : input && { feature_version: input.id }
    if (!request || busy) return
    wait(true)
    show('')
    try {
      await api(endpoint + '/replay', request)
      notice(prediction ? '新数据预测完成，历史评估保持不变' : '试算完成，历史评估保持不变')
      replays.refresh()
    } catch (e) {
      show((e as Error).message)
    } finally {
      wait(false)
    }
  }
  const filtered = items.filter((r) =>
    (r.name + ' ' + r.version_name).toLowerCase().includes(query.toLowerCase()),
  )
  const sidebar = (
    <>
      <div className="side-title">
        模型版本 <small>{items.length}</small>
      </div>
      <div className="sg-index">
        <SparkHistory go={go} api={api} label="Spark 版本" />
      </div>
      <div className="fit-search">
        <Search size={15} />
        <input
          type="search"
          placeholder="搜索模型"
          aria-label="搜索模型"
          value={query}
          onChange={(e) => search(e.target.value)}
        />
      </div>
      <div className="fit-group">
        {filtered.map((v) => (
          <button
            key={v.id}
            type="button"
            className={'fit-choice ' + (v.id === run.id ? 'on' : '')}
            onClick={() => go('versions', v.id)}
            title={v.name + ' · ' + v.version_name}
          >
            {v.approved ? <BadgeCheck size={16} /> : <Box size={16} />}
            <span>
              {v.name} · {v.version_name}
            </span>
          </button>
        ))}
        {!filtered.length && <p className="muted pad">未找到版本</p>}
      </div>
    </>
  )
  const toolbar = (
    <>
      <Button onClick={() => go('experiments', run.id)}>
        <FlaskConical size={15} />
        查看实验
      </Button>
      <Button onClick={() => go('models', run.id)}>
        <Copy size={15} />
        复制训练
      </Button>
      <span className="spacer" />
      {review && (
        <>
          <Button onClick={() => decide('rejected')}>驳回</Button>
          <Button primary onClick={() => decide('approved')}>
            <ShieldCheck size={15} />
            批准模型
          </Button>
        </>
      )}
      {run.approved && (
        <Button danger onClick={() => decide('revoked')}>
          撤销批准
        </Button>
      )}
      {deployment && (
        <Button primary onClick={() => go('deploy', run.id)}>
          部署与推理
          <ArrowRight size={15} />
        </Button>
      )}
    </>
  )
  const last = Object.fromEntries(Object.entries(run.metrics).map(([name, v]) => [name, v[v.length - 1]]))
  const test = Object.fromEntries(Object.entries(last).filter(([name]) => name.startsWith('test/')))
  return (
    <Panel sidebar={sidebar} toolbar={toolbar} className="fit-versions">
      <section className="fit-record">
        <div>
          <div className="ev-title">
            <h2>{run.name}</h2>
            <span>{run.version_name}</span>
            <span className="ev-state" data-approved={run.approved}>
              {stateNames[run.approval]}
            </span>
          </div>
          <div className="ev-info">
            <span>
              {taskNames[run.task]}
              {run.name !== algorithm(run.algorithm).name && ' · ' + algorithm(run.algorithm).name}
            </span>
            <button type="button" onClick={() => go('features', run.feature_version)}>
              {run.feature_name || run.feature_version}
              <ArrowRight size={13} />
            </button>
            <span>训练 {value(run.counts.train)} 行</span>
            <time dateTime={run.created_at}>{new Date(run.created_at).toLocaleString()}</time>
          </div>
        </div>
        <div className="tabs">
          <Indicator value={tab} selector="button.active" />
          {['评估报告', '输入与输出', '历史回放', '审批记录'].map((label, i) => (
            <button
              key={label}
              type="button"
              aria-pressed={tab === i}
              className={tab === i ? 'active' : ''}
              onClick={() => {
                show('')
                select(i)
              }}
            >
              {label}
            </button>
          ))}
        </div>
        {error && !decision && (
          <p role="alert" className="danger">
            {error}
          </p>
        )}
        {tab === 0 && (
          <>
            <Evaluation values={last} threshold={run.params.threshold} />
            <MetricHistory series={run.metrics} elapsed={run.elapsed_us} />
            <MetricDetails values={last} />
            <Comparison api={api} run={run} items={items} />

            {!!run.trials?.length && (
              <>
                <h3>超参数搜索</h3>

                <table>
                  <thead>
                    <tr>
                      <th>试验</th>
                      <th>学习率</th>
                      <th>L2</th>
                      <th>{run.trials[0].metric}</th>
                      <th>结果</th>
                    </tr>
                  </thead>
                  <tbody>
                    {run.trials.map((trial, i) => (
                      <tr key={trial.id}>
                        <td>{i + 1}</td>
                        <td>{value(trial.rate)}</td>
                        <td>{value(trial.l2)}</td>
                        <td>{value(trial.value ?? undefined)}</td>
                        <td>
                          {trial.id === run.best_trial
                            ? '已选定'
                            : trial.state === 'succeeded'
                              ? '已完成'
                              : '无有效结果'}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </>
            )}
            {run.forest_report && <ForestSummary report={run.forest_report} config={run} />}
          </>
        )}
        {tab === 1 && (
          <>
            <div className="stack">
              <strong>拟合输入</strong>
              {run.selected.length ? (
                <p>{run.selected.join('，')}</p>
              ) : (
                <p>主体、物品、分组、事件时间与历史正反馈</p>
              )}
              <strong>输出</strong>
              <p>
                {
                  {
                    recommendation: '按主体排序的候选物品与分数，按 Top ' + run.top_k + ' 评估。',
                    selection: '筛选后的有序字段清单。可复制筛选条件继续配置训练。',
                    classification: '每条样本的正类概率，分类阈值 ' + run.params.threshold + '。',
                    regression: '与目标列单位一致的数值预测。',
                    anomaly:
                      '每行产生 0 到 1 的异常分。异常分严格大于 ' +
                      value(run.forest_report?.cutoff) +
                      ' 时标记，分数越大越异常。',
                    clustering: '从 1 开始的整数簇号，轮廓系数仅对每个保留分区的前 512 条有效记录估计。',
                  }[run.task]
                }
              </p>
              <details className="fit-comparison">
                <summary>版本标识</summary>
                <div className="stack">
                  <strong>模型包摘要</strong>
                  <code>{run.digest}</code>
                  <strong>特征签名</strong>
                  <code>{run.signature}</code>
                  <strong>输入快照</strong>
                  <code>{run.snapshot_id}</code>
                </div>
              </details>
            </div>
          </>
        )}
        {tab === 2 && (
          <>
            <p>
              使用封存的模型和变换参数试算，新数据不会改变历史成绩。
              {supervised && '选择原始快照即可预测无标签数据，批准模型后可查看逐行结果。'}
            </p>
            {snapshots.error && (
              <p role="alert" className="danger">
                {snapshots.error} <Button onClick={snapshots.refresh}>重试</Button>
              </p>
            )}
            {versions.error && (
              <p role="alert" className="danger">
                {versions.error}
              </p>
            )}
            <Field
              label="试算输入"
              hint={
                snapshot
                  ? '沿用训练配方、主体键与时间规则，请核对列的业务含义和单位。历史标签窗口需要带标签的特征版本。'
                  : prediction
                    ? '无标签输入，预测前将核对主体键、字段顺序与变换定义。'
                    : !input
                      ? '选择与训练输入签名一致的特征版本。'
                      : input.signature !== run.signature
                        ? '签名不同，请检查字段、标签与变换定义。'
                        : '输入签名一致'
              }
            >
              <Choice
                value={snapshot ? choice : input?.id || ''}
                onValueChange={(id) => {
                  show('')
                  choose(id)
                }}
              >
                {!snapshot && !input && <option value="">请选择输入</option>}
                {!!snapshots.data?.items.length && (
                  <optgroup label="无标签预测 · 原始快照">
                    {snapshots.data.items.map((s) => (
                      <option value={'snapshot:' + s.id} key={s.id}>
                        {s.name || s.base} · {s.tables.find((t) => t.name === s.base)?.rows.toLocaleString()}{' '}
                        行 · {s.id.slice(-8)}
                      </option>
                    ))}
                  </optgroup>
                )}
                <optgroup label="特征版本">
                  {versions.data?.items.map((v) => (
                    <option value={v.id} key={v.id}>
                      {v.name} · {v.rows.toLocaleString()} 行
                    </option>
                  ))}
                </optgroup>
              </Choice>
            </Field>
            <div className="row">
              <Button
                primary
                busy={busy}
                disabled={!canReplay || (!prediction && (!input || input.signature !== run.signature))}
                onClick={replay}
              >
                <ListRestart size={15} />
                {prediction ? '开始预测' : '开始试算'}
              </Button>
              {!canReplay && <small>该模型已驳回或撤销</small>}
            </div>
            {replays.error && (
              <p role="alert" className="danger">
                {replays.error}
              </p>
            )}
            {replays.data?.items.map((item, i) => (
              <details key={item.id} open={i === 0}>
                <summary>
                  {item.feature_name} · {item.rows.toLocaleString()} 行 ·{' '}
                  {new Date(item.created_at).toLocaleString()}
                </summary>
                {metricsTable(item.metrics)}
                {item.snapshot_id && <PredictionRows api={api} run={run} replay={item} endpoint={endpoint} />}
                {item.snapshot_id && run.approved && snapshots.data && (
                  <EvaluateOutcomes
                    api={api}
                    path={endpoint + '/replays/' + encodeURIComponent(item.id) + '/evaluation'}
                    snapshots={snapshots.data.items.filter(
                      (s) => s.id !== item.snapshot_id && s.id !== run.snapshot_id,
                    )}
                  />
                )}
              </details>
            ))}
          </>
        )}
        {tab === 3 && (
          <>
            {!run.decisions.length && (
              <p className="muted">暂无审批记录。批准模型后还需单独确认发布和外部写入。</p>
            )}
            {run.decisions.map((d) => (
              <div key={d.at}>
                <strong>{stateNames[d.decision]} · 本人确认</strong>
                <small>{new Date(d.at).toLocaleString()}</small>
                <p>{d.reason}</p>
              </div>
            ))}
          </>
        )}
      </section>
      {decision && (
        <Modal
          title={{ approved: '确认批准模型', rejected: '驳回模型', revoked: '撤销模型批准' }[decision]}
          close={() => {
            if (!busy) {
              decide('')
              show('')
            }
          }}
        >
          <div className="stack pad fit-modal">
            <h3>
              {run.name} · {run.version_name}
            </h3>
            <p>
              {run.feature_name} · {taskNames[run.task]} · {algorithm(run.algorithm).name}
            </p>
            <details className="fit-comparison">
              <summary>模型摘要</summary>
              <code>{run.digest}</code>
            </details>
            {decision === 'approved' && (
              <>
                {Object.keys(test).length ? (
                  metricsTable(test)
                ) : (
                  <p className="muted">本版本没有独立测试成绩，请评估风险后再批准。</p>
                )}
                <p>
                  {run.task === 'selection'
                    ? '此版本输出筛选列，不直接发布预测。'
                    : '仅允许后续编排使用此模型，本次批准不会自动上线。'}
                </p>
              </>
            )}
            {decision === 'revoked' && (
              <p role="alert">取消后，引用该模型的服务将失去读取授权。已交付的外部副本仍需单独处置。</p>
            )}
            <Field label="审核意见">
              <textarea
                rows={3}
                maxLength={400}
                value={reason}
                placeholder="填写核对范围、判断依据和限制"
                onChange={(e) => explain(e.target.value)}
              />
            </Field>
            {error && (
              <p role="alert" className="danger">
                {error}
              </p>
            )}
            <div className="row">
              <span className="spacer" />
              <Button
                disabled={busy}
                onClick={() => {
                  decide('')
                  show('')
                }}
              >
                取消
              </Button>
              <Button
                busy={busy}
                primary={decision === 'approved'}
                danger={decision !== 'approved'}
                disabled={!reason.trim()}
                onClick={approve}
              >
                {{ approved: '确认批准', revoked: '确认撤销', rejected: '确认驳回' }[decision]}
              </Button>
            </div>
          </div>
        </Modal>
      )}
    </Panel>
  )
}

export function Versions(props: StudioProps) {
  const { data, error, refresh } = useResource<{ items: Run[] }>(props.api, '/runs', 5000)
  const items = data?.items.filter((r) => r.state === 'succeeded') ?? []
  const run = props.id ? items.find((r) => r.id === props.id) : items[0]
  if (error)
    return (
      <Panel>
        <div role="alert" className="pad danger">
          {error} <Button onClick={refresh}>重试</Button>
        </div>
      </Panel>
    )
  if (!data)
    return (
      <Panel>
        <div className="pad muted">正在读取版本…</div>
      </Panel>
    )
  if (!run)
    return (
      <Panel>
        <div className="fit-empty stack">
          <Box size={24} />
          <SparkHistory go={props.go} api={props.api} label="Spark 版本" />
          <h2>{props.id ? '当前实验尚未入库' : '尚无可审核模型'}</h2>
          <p className="muted">训练成功并通过重载校验后，模型会自动入库。</p>
          {items.length > 0 && <Button onClick={() => props.go('versions')}>查看其他版本</Button>}
          {data.items.length ? (
            <Button primary onClick={() => props.go('experiments', props.id)}>
              <FlaskConical size={15} />
              查看实验
            </Button>
          ) : (
            <Button primary onClick={() => props.go('models')}>
              <Play size={15} />
              配置训练
            </Button>
          )}
        </div>
      </Panel>
    )
  return <VersionDetail key={run.id} {...props} run={run} items={items} refresh={refresh} />
}
