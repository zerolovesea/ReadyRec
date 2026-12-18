import { Choice } from '../../shared/Choice'
import { useState } from 'react'
import { ArrowLeft, GripVertical, Table2, Plus, Play } from 'lucide-react'
import { Button, Field, Panel, useResource, type StudioProps } from '../ui'
import type { Snapshot } from '../data/types'
import { time } from './types'
const measures = {
  count: '记录数',
  distinct: '不同值个数',
  sum: '求和',
  mean: '平均值',
  min: '最小值',
  max: '最大值',
  missing: '缺失率',
}
type Spec = {
  id: string
  name: string
  snapshot_id: string
  table: string
  reference_id: string
  dimension: string
  field: string
  measure: keyof typeof measures
  minimum: number
  limit: number
}
type Group = {
  name: string
  missing_name: boolean
  n: number
  missing: number
  value: number | null
  baseline: number | null
}
type Aggregate = {
  id: string
  items: Group[]
  total: number
  reference_total: number
  missing: number
  visible: number
  suppressed: number
  drift: number | null
  as_of: string
}

const blank: Spec = {
  id: '',
  name: '数据分布',
  snapshot_id: '',
  table: '',
  reference_id: '',
  dimension: '',
  field: '',
  measure: 'count',
  minimum: 1,
  limit: 20,
}

function columns(s: Snapshot | undefined, table: string): string[] {
  if (!s) return []
  if (table) return s.tables.find((x) => x.name === table)?.columns || []
  const names = [...(s.tables.find((x) => x.name === s.base)?.columns || [])]
  for (const join of s.joins || []) {
    for (const name of s.tables.find((x) => x.name === join.right)?.columns || []) {
      if (name !== join.foreign) names.push(names.includes(name) ? join.right + '.' + name : name)
    }
  }
  return names
}
export function RelationReports({ api, notice, go, back }: StudioProps & { back: () => void }) {
  const snapshots = useResource<{ items: Snapshot[] }>(api, '/snapshots')
  const reports = useResource<{ items: Spec[] }>(api, '/relation-reports')
  const [spec, update] = useState(blank)
  const [complete, setResult] = useState<{ spec: Spec; data: Aggregate }>()
  const [busy, work] = useState(false)
  const [error, fail] = useState('')
  const [metric, target] = useState<'field' | 'dimension'>('dimension')
  const source = snapshots.data?.items.find((x) => x.id === spec.snapshot_id) || snapshots.data?.items[0]
  const fields = columns(source, spec.table)
  const active = { ...spec, snapshot_id: spec.snapshot_id || source?.id || '' }
  const result =
    complete && JSON.stringify(active) === JSON.stringify(complete.spec) ? complete.data : undefined
  function patch(change: Partial<Spec>) {
    update({ ...active, ...change, id: '' })
    fail('')
  }
  async function run(save: boolean, input = active) {
    work(true)
    fail('')
    try {
      const data = await api<Aggregate>('/report-runs', input)
      if (save) {
        const next = await api<Spec>('/relation-reports', { ...input, id: '' })
        reports.refresh()
        update(next)
        setResult({ spec: next, data })
        notice('已保存新报表版本')
      } else setResult({ spec: input, data })
    } catch (e) {
      fail((e as Error).message)
    } finally {
      work(false)
    }
  }
  const pick = (kind: 'field' | 'dimension', name: string) => {
    if (name && !fields.includes(name)) return
    if (kind === 'dimension') patch({ dimension: name })
    else
      patch({
        field: name,
        measure: name === '' ? 'count' : spec.measure === 'count' ? 'distinct' : spec.measure,
      })
  }
  const selector = (kind: 'field' | 'dimension') => (
    <div
      className="dlv-slot"
      onDragOver={(e) => e.preventDefault()}
      onDrop={(e) => {
        e.preventDefault()
        pick(kind, e.dataTransfer.getData('application/readyrec-field'))
      }}
    >
      <Field label={kind === 'dimension' ? '分组维度' : '指标字段'}>
        <Choice
          onFocus={() => target(kind)}
          value={spec[kind]}
          onValueChange={(choice) => pick(kind, choice)}
        >
          <option value="">{kind === 'dimension' ? '全部行汇总' : '按行计数'}</option>
          {fields.map((x) => (
            <option key={x}>{x}</option>
          ))}
        </Choice>
      </Field>
    </div>
  )
  const render = (v: number | null) =>
    v === null
      ? '—'
      : spec.measure === 'missing'
        ? (100 * v).toFixed(2) + '%'
        : v.toLocaleString('zh-CN', { maximumFractionDigits: 5 })
  const max = Math.max(...(result?.items.map((x) => Math.abs(x.value || 0)) || []), 0.000001)
  const problem = error || reports.error || snapshots.error
  return (
    <Panel
      className="dlv-list"
      sidebar={
        <>
          <h2 className="side-title">数据报表</h2>
          {reports.data?.items.map((v) => (
            <button
              type="button"
              className={'dlv-version ' + (spec.id === v.id ? 'current' : '')}
              key={v.id}
              disabled={busy}
              onClick={() => {
                update(v)
                void run(false, v)
              }}
            >
              <b>{v.name}</b>
              <small>
                {v.table || '已关联结果'} · {measures[v.measure]}
              </small>
            </button>
          ))}
          {!reports.data?.items.length && (
            <p className="pad muted">保存后的版本会列在这里。调整任何字段可另存版本。</p>
          )}
        </>
      }
      toolbar={
        <>
          <Button onClick={back}>
            <ArrowLeft />
            服务指标
          </Button>
          <Button
            disabled={busy}
            onClick={() => {
              update(blank)
              setResult(undefined)
              fail('')
            }}
          >
            <Plus />
            新报表
          </Button>
          <span className="spacer" />
          <Button busy={busy} disabled={!source} onClick={() => run(false)}>
            <Play />
            运行报表
          </Button>
          <Button primary disabled={busy || !source || !!spec.id} onClick={() => run(true)}>
            保存版本
          </Button>
        </>
      }
      inspector={
        source && (
          <>
            <h2 className="side-title">分组与聚合</h2>
            <fieldset disabled={busy} className="stack pad dlv-fieldset">
              <Field label="报表名称">
                <input value={spec.name} onChange={(e) => patch({ name: e.target.value })} />
              </Field>
              <Field label="快照">
                <Choice
                  value={active.snapshot_id}
                  onValueChange={(choice) =>
                    patch({
                      snapshot_id: choice,
                      table: '',
                      reference_id: '',
                      dimension: '',
                      field: '',
                      measure: 'count',
                    })
                  }
                >
                  {snapshots.data?.items.map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.name} · {x.id.slice(-6)}
                    </option>
                  ))}
                </Choice>
              </Field>
              <Field label="来源">
                <Choice
                  value={spec.table}
                  onValueChange={(choice) =>
                    patch({ table: choice, dimension: '', field: '', measure: 'count' })
                  }
                >
                  <option value="">已确认的关联结果</option>
                  {source.tables.map((t) => (
                    <option key={t.name}>{t.name}</option>
                  ))}
                </Choice>
              </Field>
              {selector('dimension')}
              {selector('field')}
              <Field label="聚合方式">
                <Choice
                  value={spec.measure}
                  onValueChange={(choice) => patch({ measure: choice as keyof typeof measures })}
                >
                  {Object.entries(measures)
                    .filter(([k]) => (spec.field ? k !== 'count' : k === 'count'))
                    .map(([k, v]) => (
                      <option value={k} key={k}>
                        {v}
                      </option>
                    ))}
                </Choice>
              </Field>
              <Field label="对照快照" hint="比较同名字段与各组占比，显示总变差距离。">
                <Choice value={spec.reference_id} onValueChange={(choice) => patch({ reference_id: choice })}>
                  <option value="">不对比</option>
                  {snapshots.data?.items
                    .filter((x) => x.id !== active.snapshot_id)
                    .map((x) => (
                      <option key={x.id} value={x.id}>
                        {x.name} · {x.id.slice(-6)}
                      </option>
                    ))}
                </Choice>
              </Field>
              <Field label="最少样本量">
                <input
                  type="number"
                  min={1}
                  value={spec.minimum}
                  onChange={(e) => patch({ minimum: +e.target.value })}
                />
              </Field>
              <Field label="最多显示分组">
                <input
                  type="number"
                  min={1}
                  max={100}
                  value={spec.limit}
                  onChange={(e) => patch({ limit: +e.target.value })}
                />
              </Field>
            </fieldset>
          </>
        )
      }
    >
      <div className="dlv-content stack">
        {problem && (
          <p role="alert">
            {problem}
            {result ? ' · 保留上次结果，尚未刷新' : ''}
          </p>
        )}
        {!source ? (
          snapshots.loading ? (
            <p>正在读取快照…</p>
          ) : (
            <div className="dlv-empty">
              <h2>请先接入数据</h2>
              <Button primary onClick={() => go('data')}>
                前往数据关联
              </Button>
            </div>
          )
        ) : (
          <>
            <div className="row">
              <Table2 size={17} />
              <h2>{spec.name}</h2>
              <small>
                {source.name} · {spec.table || '已关联结果'}
              </small>
            </div>
            <div className="dlv-detail stack">
              <div className="row">
                <strong>可用字段</strong>
                <span className="spacer" />
                <Button
                  className={metric === 'dimension' ? 'active' : ''}
                  onClick={() => target('dimension')}
                >
                  设为维度
                </Button>
                <Button className={metric === 'field' ? 'active' : ''} onClick={() => target('field')}>
                  设为指标
                </Button>
              </div>
              <div className="row">
                {fields.map((x) => (
                  <Button
                    key={x}
                    draggable
                    disabled={busy}
                    onDragStart={(e) => e.dataTransfer.setData('application/readyrec-field', x)}
                    onClick={() => pick(metric, x)}
                  >
                    <GripVertical />
                    {x}
                  </Button>
                ))}
              </div>
              <small>点选字段或拖入右侧分组与指标区。需要跨表分析时，先在数据关联页保存关联关系。</small>
            </div>
            <div className="row">
              <b>
                {spec.dimension || '全部'} / {spec.field} {measures[spec.measure]}
              </b>
              <span className="spacer" />
              {result && <small>{time(result.as_of)}</small>}
            </div>
            {!result ? (
              <p className="muted">请运行报表查看结果。配置变更会清除旧结果。</p>
            ) : (
              <>
                <small>
                  {result.total.toLocaleString()} 行 · 缺失 {result.missing} 行 · {result.visible}{' '}
                  组达到样本门槛 · 已隐藏 {result.suppressed} 组
                </small>
                {result.reference_total > 0 && (
                  <p>
                    对照快照共 {result.reference_total.toLocaleString()} 行。
                    {result.drift != null
                      ? '分组总变差距离 ' + result.drift.toFixed(5) + '，0 表示分布相同。'
                      : ''}
                  </p>
                )}
                <div className="dlv-detail stack">
                  {result.items.slice(0, 12).map((x) => (
                    <div key={x.name} className="dlv-bar">
                      <span>{x.missing_name ? '缺失' : x.name}</span>
                      <div>
                        <i
                          style={{
                            width: (Math.abs(x.value || 0) / max) * 100 + '%',
                            background: x.value !== null && x.value < 0 ? 'var(--bad)' : undefined,
                          }}
                        />
                      </div>
                      <b>{render(x.value)}</b>
                    </div>
                  ))}
                  {!result.items.length && <small>没有满足最小样本量的分组。</small>}
                  <small>按样本数排序，图中展示前 12 组。负值用红色标明，长度按绝对值计算。</small>
                </div>
                <div className="dlv-table">
                  <table>
                    <thead>
                      <tr>
                        <th>分组</th>
                        <th>样本数</th>
                        <th>缺失数</th>
                        <th>本次</th>
                        <th>对照</th>
                        <th>差值</th>
                      </tr>
                    </thead>
                    <tbody>
                      {result.items.map((x) => (
                        <tr key={x.name}>
                          <td>{x.missing_name ? '缺失' : x.name}</td>
                          <td>{x.n}</td>
                          <td>{x.missing}</td>
                          <td>{render(x.value)}</td>
                          <td>{render(x.baseline)}</td>
                          <td>
                            {render(x.value == null || x.baseline == null ? null : x.value - x.baseline)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </>
            )}
          </>
        )}
      </div>
    </Panel>
  )
}
