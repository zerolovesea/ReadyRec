import { Choice } from '../../shared/Choice'
import { useCallback, useState } from 'react'
import { RelationReports } from './relations'
import { AlertCenter, current, type Alerts } from './alerts'
import { Bell, ChartNoAxesColumn, Plus, RefreshCw, SlidersHorizontal, TriangleAlert } from 'lucide-react'
import { Button, Field, IconButton, Panel, useResource, type StudioProps } from '../ui'
import { time, states } from './types'

const catalogs = {
  发布批次: { subjects: '覆盖主体', rows: '明细行' },
  查询决策: {
    requests: '请求',
    empty: '空名单',
    empty_rate: '空名单率',
    p95_ms: 'P95 毫秒',
    p99_ms: 'P99 毫秒',
  },
  展示与成交: {
    impressions: '曝光',
    clicked: '点击曝光',
    ctr: '点击率',
    pending: '待归因',
    orders: '成交单',
    converted: '成交曝光',
    conversion_rate: '成交曝光率',
    revenue_per_impression: '每次曝光成交额（元）',
    amount_cents: '成交额（元）',
  },
}
const names = { ...catalogs['发布批次'], ...catalogs['查询决策'], ...catalogs['展示与成交'] }
type Metric = keyof typeof names
type Layout = {
  id: string
  name: string
  dimension: 'release' | 'scene'
  scene: string
  metrics: Metric[]
  interval: number
  minimum: number
  ctr_floor: number
}
type Derived = 'ctr' | 'conversion_rate' | 'empty_rate' | 'revenue_per_impression'
type Summary = {
  name: string
  scene: string
  state: string
  release_id: string
  generation: number
} & Record<Derived, number | null> &
  Record<Exclude<Metric, Derived>, number>
type Snapshot = {
  items: Summary[]
  layouts: Layout[]
  as_of: string
  last_event_at?: string
  alert_rules?: number
  alerts?: Alerts
}
const initial: Layout = {
  id: '',
  name: '版本效果',
  dimension: 'release',
  scene: '',
  metrics: ['subjects', 'requests', 'impressions', 'clicked', 'ctr', 'pending'],
  interval: 0,
  minimum: 100,
  ctr_floor: 0,
}
function display(row: Summary, key: Metric) {
  const value = row[key]
  if (value == null) return key === 'empty_rate' ? '无请求' : '无曝光'
  if (key === 'revenue_per_impression') return value.toFixed(4)
  if (key === 'ctr' || key === 'conversion_rate' || key === 'empty_rate')
    return (value * 100).toFixed(2) + '%'
  if (key === 'amount_cents') return (value / 100).toFixed(2)
  if (key === 'p95_ms' || key === 'p99_ms') return row.requests ? value.toFixed(2) : '无请求'
  return value.toLocaleString()
}
function rollup(items: Summary[], layout: Layout) {
  const rows = items.filter((x) => !layout.scene || x.scene === layout.scene)
  if (layout.dimension === 'release') return rows
  const byScene = new Map<string, Summary>()
  for (const row of rows) {
    const current = byScene.get(row.scene)
    if (!current) {
      byScene.set(row.scene, { ...row, release_id: row.scene })
      continue
    }
    for (const key of Object.keys(names) as Metric[])
      if (
        key !== 'ctr' &&
        key !== 'empty_rate' &&
        key !== 'conversion_rate' &&
        key !== 'revenue_per_impression' &&
        key !== 'p95_ms' &&
        key !== 'p99_ms'
      )
        current[key] += row[key]
    current.empty_rate = current.requests ? current.empty / current.requests : null
    current.conversion_rate = current.impressions ? current.converted / current.impressions : null
    current.revenue_per_impression = current.impressions
      ? current.amount_cents / current.impressions / 100
      : null
    current.ctr = current.impressions ? current.clicked / current.impressions : null
  }
  return Array.from(byScene.values())
}
export function Reports(props: StudioProps) {
  const [relations, toggle] = useState(false)
  return relations ? (
    <RelationReports {...props} back={() => toggle(false)} />
  ) : (
    <ServiceReports {...props} openRelations={() => toggle(true)} />
  )
}
function ServiceReports({ go, api, notice, openRelations }: StudioProps & { openRelations: () => void }) {
  const [layout, set] = useState(initial)
  const [customize, edit] = useState(false)
  const [busy, pending] = useState(false)
  const [monitoring, watch] = useState(false)
  const load = useCallback(
    async <T,>(path: string) => {
      const snapshot = await api<Snapshot>(path)
      snapshot.alerts = snapshot.alert_rules
        ? await api<Alerts>('/alerts/evaluate', {})
        : { items: [], as_of: snapshot.as_of }
      return snapshot as T
    },
    [api],
  )
  const { data, error, refresh, loading } = useResource<Snapshot>(load, '/reports', layout.interval * 1000)
  const unconfirmed =
    data?.alerts?.items.filter((a) => current(a) && !current(a)?.acknowledged_at).length || 0
  const [message, fail] = useState('')
  const rows = rollup(data?.items || [], layout)
  const scenes = Array.from(new Set(data?.items.map((x) => x.scene)))
  const focus = layout.metrics[0]
  const scale = focus ? Math.max(...rows.map((x) => x[focus] || 0), 0.00001) : 1
  const warn = rows.filter(
    (x) => x.impressions >= layout.minimum && x.ctr !== null && x.ctr < layout.ctr_floor,
  )
  function choose(v: Layout) {
    set(v)
    edit(false)
    fail('')
  }
  async function save() {
    pending(true)
    fail('')
    try {
      const result = await api<Layout>('/reports', layout)
      refresh()
      choose(result)
      notice('报表已保存')
    } catch (e) {
      fail((e as Error).message)
    } finally {
      pending(false)
    }
  }
  function adjust(m: Metric, selected: boolean) {
    const next = layout.metrics.filter((x) => x !== m)
    if (selected) next.push(m)
    set({ ...layout, metrics: next })
  }
  const isGrouped = layout.dimension === 'scene'
  if (monitoring)
    return (
      <AlertCenter
        api={api}
        go={go}
        notice={notice}
        refresh={refresh}
        loading={loading}
        sources={data?.items || []}
        alerts={data?.alerts}
        error={error}
        interval={layout.interval}
        setInterval={(interval) => set({ ...layout, interval })}
        back={() => watch(false)}
      />
    )
  return (
    <Panel
      className="dlv-list"
      sidebar={
        <>
          <h2 className="side-title">报表</h2>
          {[initial, ...(data?.layouts || [])].map((v) => (
            <button
              className={'dlv-version ' + (v.id === layout.id ? 'current' : '')}
              key={v.id}
              onClick={() => choose(v)}
            >
              <b>{v.name}</b>
              <small>
                {v.scene || '全部场景'} · {v.interval ? v.interval + ' 秒刷新' : '手动刷新'}
              </small>
            </button>
          ))}
        </>
      }
      toolbar={
        <>
          <Button
            onClick={() => {
              set({ ...initial, name: '新建报表' })
              edit(true)
              fail('')
            }}
          >
            <Plus />
            新建报表
          </Button>
          <Button onClick={openRelations}>数据表分析</Button>
          <Button onClick={() => watch(true)}>
            <Bell />
            效果告警{unconfirmed > 0 && <b className="dlv-bell-count">{unconfirmed}</b>}
          </Button>
          <span className="spacer" />
          {data && <small>更新于 {time(data.as_of)}</small>}
          <IconButton label="刷新指标" onClick={refresh}>
            <RefreshCw />
          </IconButton>
          <Button primary onClick={() => edit(!customize)}>
            <SlidersHorizontal />
            {customize ? '收起配置' : '配置指标'}
          </Button>
        </>
      }
      inspector={
        customize && (
          <>
            <h2 className="side-title">报表设置</h2>
            <div className="pad stack">
              <Field label="名称">
                <input
                  maxLength={40}
                  value={layout.name}
                  onChange={(e) => set({ ...layout, name: e.target.value })}
                />
              </Field>
              <Field label="场景">
                <Choice value={layout.scene} onValueChange={(choice) => set({ ...layout, scene: choice })}>
                  <option value="">全部场景</option>
                  {scenes.map((x) => (
                    <option key={x}>{x}</option>
                  ))}
                </Choice>
              </Field>
              <Field label="分组维度">
                <Choice
                  value={layout.dimension}
                  onValueChange={(choice) => {
                    const v = choice as Layout['dimension']
                    set({
                      ...layout,
                      dimension: v,
                      metrics: layout.metrics.filter((x) => v === 'release' || !x.endsWith('_ms')),
                    })
                  }}
                >
                  <option value="release">模型发布版本</option>
                  <option value="scene">场景</option>
                </Choice>
              </Field>
              {Object.entries(catalogs).map(([name, metrics]) => (
                <div key={name}>
                  <b>{name}</b>
                  <div className="dlv-metrics">
                    {(Object.keys(metrics) as Metric[])
                      .filter((m) => !isGrouped || !m.endsWith('_ms'))
                      .map((m) => (
                        <label
                          key={m}
                          className="row"
                          draggable
                          onDragStart={(e) => e.dataTransfer.setData('application/rr-metric', m)}
                        >
                          <input
                            type="checkbox"
                            checked={layout.metrics.includes(m)}
                            onChange={(e) => adjust(m, e.target.checked)}
                          />
                          {names[m]}
                        </label>
                      ))}
                  </div>
                </div>
              ))}
              <Field label="刷新周期">
                <Choice
                  value={layout.interval}
                  onValueChange={(choice) => set({ ...layout, interval: +choice })}
                >
                  {[0, 5, 30, 60].map((v) => (
                    <option key={v} value={v}>
                      {v ? v + ' 秒' : '手动'}
                    </option>
                  ))}
                </Choice>
              </Field>
              <Field
                label="CTR 标记阈值（%）"
                hint="仅在报表中标记，0 表示关闭。需要确认与历史记录时请使用效果告警。"
              >
                <input
                  type="number"
                  min={0}
                  max={100}
                  step={0.1}
                  value={Number((layout.ctr_floor * 100).toFixed(6))}
                  onChange={(e) => set({ ...layout, ctr_floor: +e.target.value / 100 })}
                />
              </Field>
              <Field label="最少曝光数">
                <input
                  type="number"
                  min={1}
                  value={layout.minimum}
                  onChange={(e) => set({ ...layout, minimum: +e.target.value })}
                />
              </Field>
              {message && <p role="alert">{message}</p>}
              <Button primary busy={busy} onClick={save}>
                {layout.id ? '保存更改' : '保存为新报表'}
              </Button>
            </div>
          </>
        )
      }
    >
      <div className="dlv-content stack">
        <div className="row">
          <ChartNoAxesColumn size={17} />
          <h2>{layout.name}</h2>
          <span className="spacer" />
          <small>
            {layout.scene || '全部场景'} · {layout.interval ? layout.interval + ' 秒刷新' : '手动刷新'}
          </small>
        </div>
        {error && <p role="alert">未能刷新，所示数据可能已过期。{error}</p>}
        {warn.length > 0 && (
          <p role="alert" className="row">
            <TriangleAlert size={14} />
            {warn.map((x) => (isGrouped ? x.scene : x.name)).join('、')} 的点击率低于阈值。
          </p>
        )}
        <div
          className="row dlv-drop"
          onDragOver={(e) => e.preventDefault()}
          onDrop={(e) => {
            e.preventDefault()
            const m = e.dataTransfer.getData('application/rr-metric') as Metric
            if (Object.hasOwn(names, m) && (!isGrouped || !m.endsWith('_ms'))) adjust(m, true)
          }}
        >
          {layout.metrics.map((m) => (
            <Button
              className={m === focus ? 'active' : ''}
              key={m}
              onClick={() => set({ ...layout, metrics: [m, ...layout.metrics.filter((x) => x !== m)] })}
            >
              {names[m]}
            </Button>
          ))}
          <small>{customize ? '拖入指标或点选指标置顶' : '点选指标对比'}</small>
        </div>
        {loading ? (
          <p>正在读取指标…</p>
        ) : !rows.length ? (
          <div className="dlv-empty">
            <h2>尚无符合条件的发布记录</h2>
            <p>发布后可查看覆盖与请求，曝光、点击和订单需要按实际事件上报。</p>
            <Button primary onClick={() => go('deploy')}>
              部署与推理
            </Button>
          </div>
        ) : (
          <>
            {focus && (
              <div className="dlv-detail stack">
                <strong>{names[focus]}</strong>
                {rows.map((x) => (
                  <div className="dlv-bar" key={x.release_id}>
                    <span>{isGrouped ? x.scene : x.name + ' · G' + x.generation}</span>
                    <div>
                      <i style={{ width: ((x[focus] || 0) / scale) * 100 + '%' }} />
                    </div>
                    <b>{display(x, focus)}</b>
                  </div>
                ))}
              </div>
            )}
            <div className="dlv-table">
              <table>
                <thead>
                  <tr>
                    <th>{isGrouped ? '场景' : '发布版本'}</th>
                    {layout.metrics.map((m) => (
                      <th key={m}>{names[m]}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {rows.map((x) => (
                    <tr key={x.release_id}>
                      <td>
                        {isGrouped ? (
                          x.scene
                        ) : (
                          <button
                            type="button"
                            className="dlv-link"
                            onClick={() => go('deploy', x.release_id)}
                          >
                            {x.name} · {x.scene} · G{x.generation} · {states[x.state]}
                          </button>
                        )}
                      </td>
                      {layout.metrics.map((m) => (
                        <td key={m}>{display(x, m)}</td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <small>
              {data?.last_event_at && <>最近反馈于 {time(data.last_event_at)}。 </>}
              按发布版本累计，每次曝光只计一次点击和一次成交曝光，成交单与金额按订单累计。仅归因曝光后 24
              小时内的反馈。接口请求和文件下载不计曝光。请求延迟按服务处理时间记录。分场景覆盖为各版主体数之和，未跨版本去重。
            </small>
          </>
        )}
      </div>
    </Panel>
  )
}
