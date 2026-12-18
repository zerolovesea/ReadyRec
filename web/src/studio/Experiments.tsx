import { Choice } from '../shared/Choice'
import { SparkHistory } from './spark/History'
import { useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowDownUp,
  ChartLine,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Check,
  Eye,
  EyeOff,
  FileText,
  Filter,
  GripVertical,
  ListTree,
  Plus,
  Search,
  Settings2,
  Table2,
} from 'lucide-react'
import {
  useResource,
  type StudioProps,
  type InspectorHandle,
  Panel,
  Button,
  IconButton,
  Field,
  Modal,
} from './ui'
import type { Run } from './trainer/types'
import { stateNames } from './trainer/catalog'
import { MetricPlot, displayName, short, fmt, type Line, type Horizontal } from './MetricPlot'
import './experiments.css'

import { palette } from './plotPalette'
const order = ['loss', 'auc', 'recall', 'precision', 'accuracy', 'f1', 'ks', 'rmse', 'mae', 'mse', 'r2']
function rank(a: string) {
  const i = order.indexOf(a.split('/')[1])
  return i < 0 ? 99 : i
}
function active(r: Run) {
  return ['queued', 'preparing', 'running', 'validating', 'cancelling'].includes(r.state)
}
function dots(a: string, n: number) {
  return short(a, n)
}
type Selection = { first: number; before: string[]; goal: boolean }
export function pickRange(s: Selection, j: number, runs: Run[]) {
  const ids = new Set(s.before)
  for (let i = Math.min(s.first, j); i <= Math.max(s.first, j); i++) {
    if (!runs[i]) continue
    if (s.goal) ids.add(runs[i].id)
    else ids.delete(runs[i].id)
  }
  return [...ids]
}
function Directory({
  groups,
  locate,
}: {
  groups: Record<string, string[]>
  locate: (group: string) => void
}) {
  const [index, focus] = useState(-1),
    keys = Object.keys(groups),
    root = useRef<HTMLDivElement>(null)
  return (
    <div ref={root} className="plot-directory" onPointerLeave={() => focus(-1)} onBlur={() => focus(-1)}>
      {keys.map((k, i) => {
        const d = Math.abs(index - i),
          wave = index < 0 || d > 3 ? 0 : (1 + Math.cos((d * Math.PI) / 4)) / 2
        return (
          <button
            key={k}
            aria-label={'定位 ' + k}
            onPointerEnter={() => focus(i)}
            onFocus={() => focus(i)}
            onClick={() => locate(k)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                focus(-1)
                return
              }
              const next = { Home: 0, End: keys.length - 1, ArrowDown: i + 1, ArrowUp: i - 1 }[e.key]
              if (next != null) {
                e.preventDefault()
                root.current
                  ?.querySelectorAll('button')
                  .item(Math.max(0, Math.min(next, keys.length - 1)))
                  ?.focus()
              }
            }}
          >
            <i
              style={{
                transform: 'scaleX(' + (1 + wave * 1.75) + ')',
                transitionDuration: wave ? '120ms' : '200ms',
              }}
            />
            {index === i && (
              <span>
                {k} · {groups[k].length} 个指标
              </span>
            )}
          </button>
        )
      })}
    </div>
  )
}
export default function Experiments({ api, go, id, notice, project }: StudioProps) {
  const [poll, interval] = useState(1500)
  const { data, error, refresh } = useResource<{ items: Run[] }>(api, '/runs', poll)
  const all = useMemo(() => data?.items ?? [], [data])
  const [picked, pick] = useState(id),
    current = picked ? all.find((r) => r.id === picked) : all[0]
  const panel = useRef<InspectorHandle>(null)
  const key = 'studio.experiments.' + project
  const [horizontal, setHorizontal] = useState<Horizontal>('step')
  const [capacity, setCapacity] = useState(3)
  const grid = useRef<HTMLDivElement>(null)
  const [mode, setMode] = useState(1),
    [q, query] = useState(''),
    [filter, find] = useState(''),
    [only, limit] = useState(false),
    [ascending, sort] = useState(false),
    [highlight, glow] = useState('')
  const [visible, show] = useState<string[] | null>(null),
    [checked, select] = useState<string[]>([])
  const [expanded, expand] = useState(''),
    [alpha, smooth] = useState(0),
    [dialog, open] = useState(''),
    [selectedMetric, choose] = useState(''),
    [pinned, pin] = useState<string[]>([])
  useEffect(() => {
    const el = grid.current
    if (!el) return
    const bounds = new ResizeObserver(([entry]) => {
      const width = entry.contentRect.width
      setCapacity(width <= 591 ? 1 : width <= 756 ? 2 : 3)
    })
    bounds.observe(el)
    return () => bounds.disconnect()
  }, [mode, all.length, current?.id])
  const [closed, fold] = useState<string[]>([]),
    [cols, columns] = useState(3),
    [logSearch, search] = useState(''),
    [page, paginate] = useState<Record<string, number>>({})
  const [ordering, reorder] = useState<string[]>([])
  const origin = useRef<Selection | null>(null),
    anchor = useRef<Selection | null>(null)
  const list = useRef<HTMLDivElement>(null),
    refs = useRef<Record<string, HTMLElement | null>>({})
  useEffect(() => {
    interval(all.some(active) ? 1500 : 12000)
    if (!all.length || !current) return
    show((old) => {
      if (old) return old
      let saved: string[] = []
      try {
        const ids: unknown = JSON.parse(localStorage.getItem(key) || '[]')
        if (Array.isArray(ids)) saved = ids.filter((i) => typeof i === 'string')
      } catch {
        localStorage.removeItem(key)
      }
      if (id)
        return [
          current.id,
          ...all
            .filter((r) => r.id !== current.id && r.cohort === current.cohort)
            .slice(0, 2)
            .map((r) => r.id),
        ]
      return saved.some((i) => all.some((r) => r.id === i))
        ? saved
        : all
            .filter((r) => r.cohort === all[0].cohort)
            .slice(0, 3)
            .map((r) => r.id)
    })
  }, [all, key, id, current])
  useEffect(() => {
    if (visible) localStorage.setItem(key, JSON.stringify([...new Set(visible)]))
  }, [visible, key])
  useEffect(() => {
    function cancel(e: KeyboardEvent) {
      if (e.key === 'Escape' && origin.current) {
        select(origin.current.before)
        origin.current = null
      }
    }
    window.addEventListener('keydown', cancel)
    return () => window.removeEventListener('keydown', cancel)
  }, [])
  const runs = all.filter(
    (r) => (!only || active(r)) && displayName(r).toLowerCase().includes(q.toLowerCase()),
  )
  if (ascending) runs.reverse()
  const checkedHere = runs.filter((r) => checked.includes(r.id)).length
  const shown = all.filter((r) => visible?.includes(r.id))
  const lines: Line[] = shown.map((r) => ({
    run: r,
    color: palette[(all.length - 1 - all.indexOf(r)) % palette.length],
  }))
  const metrics = [...new Set(shown.flatMap((r) => Object.keys(r.metrics ?? {})))].sort(
    (a, b) => rank(a) - rank(b),
  )
  const groups: Record<string, string[]> = {}
  for (const metric of [...new Set([...pinned.filter((k) => metrics.includes(k)), ...metrics])]) {
    if (!metric.toLowerCase().includes(filter.toLowerCase())) continue
    const group = metric.split('/')[0]
    ;(groups[group] ??= []).push(metric)
  }
  const orderKeys = [
    ...new Set([
      ...ordering.filter((k) => groups[k]),
      ...['train', 'valid', 'test'].filter((k) => groups[k]),
      ...Object.keys(groups),
    ]),
  ]
  const disagree = new Set(shown.map((r) => r.cohort)).size > 1
  const compare = (ids: string[]) => {
    if (!ids.length) return
    show(ids)
    setMode(1)
    open('')
  }
  const change = (i: number) => {
    const a = origin.current
    if (a) select(pickRange(a, i, runs))
  }
  const sidebar = (
    <>
      <div className="side-title">
        实验 <small>{all.length}</small>
      </div>
      <div className="sg-index">
        <SparkHistory go={go} api={api} label="Spark 实验" />
      </div>
      <div className="ex-tools">
        <div className="ex-modes">
          {[Table2, ChartLine, FileText].map((Icon, i) => (
            <IconButton
              key={i}
              className={mode === i ? 'on' : ''}
              label={['实验表格', '指标曲线', '训练日志'][i]}
              onClick={() => setMode(i)}
            >
              <Icon />
            </IconButton>
          ))}
        </div>
        <label className="ex-search">
          <Search />
          <input placeholder="搜索实验" value={q} onChange={(e) => query(e.target.value)} />
        </label>
        <div className="row">
          <IconButton label="仅运行中" aria-pressed={only} onClick={() => limit(!only)}>
            <Filter />
          </IconButton>
          <IconButton label="反转时间排序" onClick={() => sort(!ascending)}>
            <ArrowDownUp />
          </IconButton>
          <span className="spacer" />
          <Button disabled={!checked.length} onClick={() => compare(checked)}>
            对比{checked.length ? ' ' + checked.length : ''}
          </Button>
        </div>
      </div>
      <div className="ex-head">
        <input
          type="checkbox"
          aria-label="全选当前列表"
          ref={(el) => {
            if (el) el.indeterminate = checkedHere > 0 && checkedHere < runs.length
          }}
          disabled={!runs.length}
          checked={!!runs.length && checkedHere === runs.length}
          onChange={(e) => select(e.target.checked ? runs.map((r) => r.id) : [])}
        />
        <IconButton
          label="显示或隐藏全部曲线"
          onClick={() => show(shown.length ? [] : runs.map((r) => r.id))}
        >
          {shown.length ? <Eye /> : <EyeOff />}
        </IconButton>
        实验名称
      </div>
      <div ref={list} className="ex-rows">
        {runs.map((r, i) => {
          const state = checked.includes(r.id),
            on = visible?.includes(r.id),
            name = displayName(r)
          return (
            <div
              className={
                'ex-row ' + (state ? 'sel ' : '') + (on ? '' : 'off ') + (picked === r.id ? 'picked' : '')
              }
              key={r.id}
              onMouseEnter={() => glow(r.id)}
              onMouseLeave={() => glow('')}
            >
              <button
                className="ex-pick"
                role="checkbox"
                aria-checked={state}
                aria-label={'选择 ' + name}
                onPointerDown={(e) => {
                  if (e.button !== 0) return
                  e.currentTarget.focus()
                  e.currentTarget.setPointerCapture(e.pointerId)
                  origin.current = { first: i, before: checked, goal: !state }
                  change(i)
                }}
                onPointerMove={(e) => {
                  if (!origin.current || !list.current) return
                  const rect = list.current.getBoundingClientRect()
                  change(Math.max(0, Math.min(runs.length - 1, Math.floor((e.clientY - rect.top) / 38))))
                }}
                onPointerUp={() => (origin.current = null)}
                onPointerCancel={() => {
                  if (origin.current) select(origin.current.before)
                  origin.current = null
                }}
                onClick={(e) => {
                  if (!e.detail) select(pickRange({ first: i, before: checked, goal: !state }, i, runs))
                }}
                onKeyUp={(e) => {
                  if (!e.shiftKey) anchor.current = null
                }}
                onKeyDown={(e) => {
                  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
                  e.preventDefault()
                  const j = i + (e.key === 'ArrowUp' ? -1 : 1)
                  if (j < 0 || j >= runs.length) return
                  if (e.shiftKey) {
                    anchor.current ??= { first: i, before: checked, goal: true }
                    select(pickRange(anchor.current, j, runs))
                  } else anchor.current = null
                  list.current?.querySelectorAll<HTMLButtonElement>('.ex-pick')[j].focus()
                }}
              >
                <i>{state && <Check />}</i>
              </button>
              <IconButton
                label={(on ? '隐藏 ' : '显示 ') + name}
                onClick={() => show(on ? visible!.filter((v) => v !== r.id) : [...(visible ?? []), r.id])}
              >
                {on ? <Eye /> : <EyeOff />}
              </IconButton>
              <button
                className="ex-name"
                title={name + ' · ' + stateNames[r.state]}
                onClick={() => {
                  pick(r.id)
                  if (!on) show([r.id])
                  if (mode === 0) setMode(1)
                  panel.current?.revealCanvas()
                }}
              >
                <span
                  style={{
                    background: on ? palette[(all.length - 1 - all.indexOf(r)) % palette.length] : undefined,
                  }}
                />
                {dots(name, 14)}
                {active(r) && <i />}
              </button>
            </div>
          )
        })}
      </div>
    </>
  )
  const toolbar = (
    <>
      <Button onClick={() => open('catalog')}>
        <ListTree />
        指标目录
      </Button>
      <label className="ex-search">
        <Search />
        <input placeholder="搜索图表" value={filter} onChange={(e) => find(e.target.value)} />
      </label>
      <Button
        aria-pressed={dialog === 'settings'}
        onClick={() => open(dialog === 'settings' ? '' : 'settings')}
      >
        <Settings2 />
        设置
      </Button>
      <Button primary onClick={() => open('chart')}>
        <Plus />
        创建图表
      </Button>
    </>
  )
  function locate(group: string) {
    fold((v) => v.filter((k) => k !== group))
    open('')
    refs.current[group]?.scrollIntoView({ block: 'start' })
  }
  function move(from: string, to: string) {
    if (!from || from === to || !orderKeys.includes(from)) return
    const next = orderKeys.filter((k) => k !== from)
    next.splice(orderKeys.indexOf(to), 0, from)
    reorder(next)
  }
  const details = current && (
    <section className="ex-current" aria-label="当前实验">
      <div className="row">
        <strong>{displayName(current)}</strong>
        <span className="muted">{stateNames[current.state] ?? current.state}</span>
        {current.feature_version && (
          <button className="ex-input" onClick={() => go('features', current.feature_version)}>
            {current.feature_name || current.feature_version}
            <ChevronRight />
          </button>
        )}
        <span className="spacer" />
        <Button onClick={() => setMode(mode === 2 ? 1 : 2)}>{mode === 2 ? '查看曲线' : '查看日志'}</Button>
        <Button onClick={() => go('models', current.id)}>
          {['failed', 'cancelled'].includes(current.state) ? '调整配置' : '复制实验'}
        </Button>
        {active(current) && (
          <Button
            danger
            onClick={() =>
              void api('/runs/' + current.id + '/cancel', {})
                .then(() => {
                  refresh()
                  open('')
                })
                .catch((e) => notice(e.message))
            }
          >
            取消训练
          </Button>
        )}
        {current.state === 'succeeded' && (
          <Button primary onClick={() => go('versions', current.id)}>
            {current.approval === 'pending' ? '评估与审批' : '查看模型'}
            <ChevronRight />
          </Button>
        )}
        {current.state === 'succeeded' && current.approved && current.task !== 'selection' && (
          <Button onClick={() => go('deploy', current.id)}>部署与推理</Button>
        )}
      </div>
      {current.error && <p role="alert">{current.error}</p>}
      {mode === 2 && <small className="muted">提交于 {new Date(current.created_at).toLocaleString()}</small>}
    </section>
  )
  return (
    <Panel sidebar={sidebar} toolbar={toolbar} className="ex" inspectorRef={panel}>
      {error && (
        <p className="pad" role="alert">
          {error}
        </p>
      )}
      {mode !== 0 && details}
      {data && picked && !current ? (
        <div className="ex-empty stack">
          <p role="alert">当前项目中找不到这个实验。</p>
          <Button onClick={() => go('experiments')}>查看全部实验</Button>
        </div>
      ) : !current ? (
        <div className="ex-empty stack">
          <h2>{data ? '还没有实验' : '正在读取实验…'}</h2>
          <p>选择特征版本并训练一个模型，图表将根据实际指标生成。</p>
          <Button onClick={() => go('models')} primary>
            新建实验
          </Button>
        </div>
      ) : mode === 2 ? (
        <div className="stack pad">
          <input placeholder="搜索日志" value={logSearch} onChange={(e) => search(e.target.value)} />
          <pre>
            {current.logs?.filter((v) => v.toLowerCase().includes(logSearch.toLowerCase())).join('\n') ||
              '暂无匹配日志'}
          </pre>
        </div>
      ) : mode === 0 ? (
        <table>
          <thead>
            <tr>
              {['实验名称', '特征版本', '状态', '指标', '开始时间', '操作'].map((k) => (
                <th key={k}>{k}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {runs.map((r) => (
              <tr key={r.id}>
                <td>{displayName(r)}</td>
                <td>{r.feature_name}</td>
                <td>{stateNames[r.state]}</td>
                <td>
                  {Object.entries(r.metrics ?? {})
                    .filter(([k]) => k.startsWith('test/'))
                    .slice(0, 2)
                    .map(([k, v]) => (
                      <div key={k}>
                        {k} {fmt(v.at(-1))}
                      </div>
                    ))}
                </td>
                <td>{new Date(r.created_at).toLocaleString()}</td>
                <td>
                  {r.state === 'succeeded' ? (
                    <Button onClick={() => go('versions', r.id)}>
                      {r.approval === 'pending' ? '评估与审批' : '查看模型'}
                    </Button>
                  ) : (
                    <Button
                      onClick={() => {
                        pick(r.id)
                        setMode(2)
                      }}
                    >
                      查看日志
                    </Button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : (
        <div className="ex-body" ref={grid}>
          {disagree ? (
            <div className="ex-empty stack">
              <h2>评价范围不同</h2>
              <p>目标、切分或样本不同，不能直接叠加指标。</p>
              <Button
                onClick={() => compare(all.filter((r) => r.cohort === current.cohort).map((r) => r.id))}
              >
                仅比较同一范围
              </Button>
            </div>
          ) : !orderKeys.length ? (
            <div className="ex-empty stack">
              {!shown.length
                ? '点击实验旁的眼睛显示曲线。'
                : filter
                  ? '没有匹配的指标。'
                  : '等待训练器上报指标。'}
            </div>
          ) : (
            orderKeys.map((group, i) => {
              const per = Math.min(cols, capacity) * 2,
                count = Math.ceil(groups[group].length / per),
                at = Math.min(page[group] || 0, count - 1),
                close = closed.includes(group)
              return (
                <section
                  key={group}
                  ref={(el) => {
                    refs.current[group] = el
                  }}
                  className="ex-group"
                  onDragOver={(e) => e.preventDefault()}
                  onDrop={(e) => {
                    e.preventDefault()
                    move(e.dataTransfer.getData('text/metric-group'), group)
                  }}
                >
                  <div className="ex-title">
                    <IconButton
                      label="拖动或用方向键排序"
                      draggable
                      onDragStart={(e) => e.dataTransfer.setData('text/metric-group', group)}
                      onKeyDown={(e) => {
                        if (e.key === 'ArrowUp' || e.key === 'ArrowDown')
                          move(group, orderKeys[i + (e.key === 'ArrowUp' ? -1 : 1)])
                      }}
                    >
                      <GripVertical />
                    </IconButton>
                    <button
                      aria-expanded={!close}
                      onClick={() => fold(close ? closed.filter((k) => k !== group) : [...closed, group])}
                    >
                      {close ? <ChevronRight /> : <ChevronDown />}
                      {group}
                    </button>
                    <span className="spacer" />
                    {count > 1 && (
                      <>
                        <IconButton
                          label="上一页"
                          disabled={!at}
                          onClick={() => paginate({ ...page, [group]: at - 1 })}
                        >
                          <ChevronLeft />
                        </IconButton>
                        <small>
                          {at + 1} / {count}
                        </small>
                        <IconButton
                          label="下一页"
                          disabled={at >= count - 1}
                          onClick={() => paginate({ ...page, [group]: at + 1 })}
                        >
                          <ChevronRight />
                        </IconButton>
                        <small>每页 2 行</small>
                      </>
                    )}
                  </div>
                  {!close && (
                    <div
                      className={'ex-grid cols-' + Math.min(cols, capacity, groups[group].length - at * per)}
                    >
                      {groups[group].slice(at * per, (at + 1) * per).map((k) => (
                        <MetricPlot
                          key={k}
                          lines={lines}
                          metric={k}
                          expand={() => expand(k)}
                          highlight={highlight}
                          alpha={alpha}
                          sync={group}
                          horizontal={
                            horizontal === 'epoch' && !['train', 'valid'].includes(group)
                              ? 'step'
                              : horizontal
                          }
                        />
                      ))}
                    </div>
                  )}
                </section>
              )
            })
          )}
          {orderKeys.length > 1 && !disagree && <Directory groups={groups} locate={locate} />}
        </div>
      )}
      {dialog && (
        <Modal
          inline
          title={
            ({ catalog: '指标目录', settings: '图表设置', chart: '创建图表' } as Record<string, string>)[
              dialog
            ]
          }
          close={() => open('')}
        >
          {dialog === 'catalog' && (
            <div className="menu-list">
              {orderKeys.map((k) => (
                <Button key={k} onClick={() => locate(k)}>
                  {k} · {groups[k].length}
                </Button>
              ))}
              {!orderKeys.length && <p>没有可见指标。</p>}
            </div>
          )}
          {dialog === 'settings' && (
            <div className="ex-inline-settings">
              <Field
                label="横轴"
                hint="按实际采样时间对齐。缺少计时记录时保留空白，单次统计仅使用步数或耗时。"
              >
                <Choice value={horizontal} onValueChange={(choice) => setHorizontal(choice as Horizontal)}>
                  <option value="step">训练步数</option>
                  <option
                    value="epoch"
                    disabled={
                      !shown.every((r) => ['linear', 'logistic', 'fm', 'kmeans'].includes(r.algorithm))
                    }
                  >
                    迭代轮次
                  </option>
                  <option value="elapsed">执行耗时（秒）</option>
                </Choice>
              </Field>
              <Field label="每行最多图表数">
                <Choice
                  value={cols}
                  onValueChange={(choice) => {
                    columns(+choice)
                    paginate({})
                  }}
                >
                  {[1, 2, 3].map((n) => (
                    <option key={n}>{n}</option>
                  ))}
                </Choice>
              </Field>
              <Field label={'曲线平滑 · ' + alpha.toFixed(2)} hint="越大越平滑，悬停仍显示原始值。">
                <input
                  type="range"
                  style={{ '--fill': (alpha / 0.95) * 100 + '%' } as React.CSSProperties}
                  value={alpha}
                  min={0}
                  max={0.95}
                  step={0.05}
                  onChange={(e) => smooth(+e.target.value)}
                />
              </Field>
            </div>
          )}
          {dialog === 'chart' && (
            <div className="stack">
              <Field label="选择指标" hint="将所选指标的对比图固定到分组首位。">
                <Choice value={selectedMetric || metrics[0]} onValueChange={choose}>
                  {metrics.map((m) => (
                    <option key={m}>{m}</option>
                  ))}
                </Choice>
              </Field>
              <Button
                primary
                disabled={!metrics.length}
                onClick={() => {
                  const m = selectedMetric || metrics[0]
                  pin([m, ...pinned.filter((k) => k !== m)])
                  find('')
                  paginate({})
                  locate(m.split('/')[0])
                }}
              >
                创建并置顶
              </Button>
            </div>
          )}
        </Modal>
      )}
      {expanded && (
        <Modal wide title="指标详情" close={() => expand('')}>
          <div className="stack">
            <MetricPlot
              metric={expanded}
              lines={lines}
              alpha={alpha}
              highlight={highlight}
              sync="detail"
              horizontal={horizontal === 'epoch' && !/^(train|valid)\//.test(expanded) ? 'step' : horizontal}
            />
            <div className="ex-table">
              <table>
                <thead>
                  <tr>
                    <th>Step</th>
                    {shown.map((r) => (
                      <th key={r.id}>{displayName(r)}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {Array.from(
                    { length: Math.max(0, ...shown.map((r) => r.metrics[expanded]?.length || 0)) },
                    (_, i) => (
                      <tr key={i}>
                        <td>{i + 1}</td>
                        {shown.map((r) => (
                          <td key={r.id}>{fmt(r.metrics[expanded]?.[i])}</td>
                        ))}
                      </tr>
                    ),
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </Modal>
      )}
    </Panel>
  )
}
