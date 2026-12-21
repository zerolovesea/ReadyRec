import { Choice } from '../shared/Choice'
import { SparkHistory } from './spark/History'
import { useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowDown,
  ArrowDownUp,
  ArrowUp,
  ChartLine,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Check,
  CodeXml,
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
import type { Run, RunPage } from './trainer/types'
import { stateNames } from './trainer/catalog'
import { MetricPlot, displayName, short, type Line, type Horizontal } from './MetricPlot'
import { metricLabel, display } from './spark/measures'
import './experiments.css'

import { palette } from './plotPalette'
const order = [
  'auc',
  'accuracy',
  'recall',
  'precision',
  'f1',
  'ks',
  'ndcg',
  'hr',
  'mrr',
  'map',
  'rmse',
  'mae',
  'mse',
  'r2',
  'loss',
]
function rank(a: string) {
  const i = order.indexOf(a.split('/')[1]?.split('@')[0])
  return i < 0 ? 99 : i
}
const groupNames: Record<string, string> = {
  train: '训练集',
  valid: '验证集',
  test: '测试集',
  model: '模型',
  index: '索引',
  other: '其他指标',
}
const groupOf = (key: string) => (key.includes('/') ? key.split('/')[0] : 'other')
const groupLabel = (group: string) => groupNames[group] ?? group
function isLossAlias(metric: string, runs: Run[]) {
  if (!metric.endsWith('/logloss')) return false
  const lossKey = metric.slice(0, -7) + 'loss'
  return runs.every((run) => {
    const values = run.metrics?.[metric]
    if (!values?.length) return true
    const loss = run.metrics[lossKey]
    return (
      run.params?.loss === 'bce' && loss?.length === values.length && values.every((v, i) => loss[i] === v)
    )
  })
}
function direction(key: string) {
  const name = key.split('/').at(-1)?.split('@')[0] ?? ''
  if (['loss', 'logloss', 'rmse', 'mae', 'mse', 'brier', 'ece'].includes(name)) return -1
  if (
    [
      'auc',
      'gauc',
      'aupr',
      'accuracy',
      'precision',
      'recall',
      'average_precision',
      'f1',
      'ks',
      'ndcg',
      'hr',
      'mrr',
      'map',
      'r2',
      'silhouette',
    ].includes(name)
  )
    return 1
  return 0
}
function exact(n?: number) {
  return n != null && Number.isFinite(n) ? String(n) : '—'
}

function Scores({
  lines,
  metrics,
  group,
  highlight,
  raw,
  elapsed,
}: {
  lines: Line[]
  metrics: string[]
  group: string
  highlight: string
  raw: boolean
  elapsed: boolean
}) {
  const label = (key: string) => (raw ? key : metricLabel(key))
  const name = group === 'other' ? groupLabel(group) : groupLabel(group) + '指标'
  const score = (run: Run, key: string, best?: number) => {
    const n = run.metrics?.[key]?.[0]
    const time = run.elapsed_us?.[key]?.[0]
    return (
      <>
        <span
          className="ex-score-value"
          data-best={best != null && n === best}
          title={key + ' · ' + exact(n)}
        >
          {raw ? exact(n) : display(key, n)}
        </span>
        {elapsed && n != null && <small>{time == null ? '耗时未知' : time / 1e6 + ' 秒'}</small>}
      </>
    )
  }
  if (lines.length === 1) {
    const { run } = lines[0]
    return (
      <dl className="ex-scores" aria-label={name} data-raw={raw}>
        {metrics.map((key) => (
          <div key={key}>
            <dt title={key}>{label(key)}</dt>
            <dd>{score(run, key)}</dd>
          </div>
        ))}
      </dl>
    )
  }
  return (
    <div className="ex-matrix" data-raw={raw}>
      <table aria-label={name}>
        <thead>
          <tr>
            <th scope="col">指标</th>
            {lines.map(({ run, color }) => (
              <th key={run.id} scope="col" data-highlight={highlight === run.id}>
                <i style={{ background: color }} />
                {displayName(run)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {metrics.map((key) => {
            const values = lines.map(({ run }) => run.metrics?.[key]?.[0]).filter(Number.isFinite)
            const goal = direction(key)
            const best =
              goal && new Set(values).size > 1
                ? goal > 0
                  ? Math.max(...values)
                  : Math.min(...values)
                : undefined
            return (
              <tr key={key}>
                <th scope="row" title={key}>
                  {label(key)}
                  {best != null &&
                    (goal > 0 ? <ArrowUp aria-label="越高越好" /> : <ArrowDown aria-label="越低越好" />)}
                </th>
                {lines.map(({ run }) => (
                  <td key={run.id} data-highlight={highlight === run.id}>
                    {score(run, key, best)}
                  </td>
                ))}
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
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
            aria-label={'定位 ' + groupLabel(k)}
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
                {groupLabel(k)} · {groups[k].length} 个指标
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
  const [cursors, turn] = useState([''])
  const cursor = cursors.at(-1) || ''
  const { data, error, refresh } = useResource<RunPage>(
    api,
    '/runs?limit=50' + (cursor ? '&cursor=' + encodeURIComponent(cursor) : ''),
    poll,
  )
  const [focusID, focus] = useState(id)
  const outside = data?.summary && focusID && !data.items.some((r) => r.id === focusID)
  const linked = useResource<Run>(api, outside ? '/runs/' + encodeURIComponent(focusID) : '', poll)
  const all = useMemo(
    () => (linked.data ? [linked.data, ...(data?.items ?? [])] : (data?.items ?? [])),
    [data, linked.data],
  )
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
      setCapacity(width <= 591 ? 1 : width < 896 ? 2 : 3)
    })
    bounds.observe(el)
    return () => bounds.disconnect()
  }, [mode, all.length, current?.id])
  const [closed, fold] = useState<string[]>([]),
    [cols, columns] = useState(3),
    [logSearch, search] = useState(''),
    [page, paginate] = useState<Record<string, number>>({})
  const [ordering, reorder] = useState<string[]>([])
  const [rawGroups, setRawGroups] = useState<string[]>([])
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
      if (focusID)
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
  }, [all, key, focusID, current])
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
  const selected = all.filter((r) => visible?.includes(r.id))
  const ids = selected.filter((r) => r !== linked.data).map((r) => encodeURIComponent(r.id))
  const history = useResource<{ items: Run[] }>(
    api,
    mode === 1 && data?.summary && ids.length ? '/runs?ids=' + ids.join(',') : '',
    poll,
  )
  const logs = useResource<{ items: string[] }>(
    api,
    mode === 2 && current && data?.summary ? '/runs/' + encodeURIComponent(current.id) + '/logs' : '',
    poll,
  )
  const shown = data?.summary
    ? selected.flatMap((r) =>
        r === linked.data ? [r] : (history.data?.items.filter((item) => item.id === r.id) ?? []),
      )
    : selected
  const failure = error || linked.error || history.error || logs.error
  const lines: Line[] = shown.map((r) => ({
    run: r,
    color: palette[(all.length - 1 - all.findIndex((item) => item.id === r.id)) % palette.length],
  }))
  const metrics = [
    ...new Set(shown.flatMap((r) => Object.keys(r.metrics ?? {}).filter((k) => r.metrics[k]?.length))),
  ]
    .filter((k) => !isLossAlias(k, shown))
    .sort((a, b) => rank(a) - rank(b))
  const groups: Record<string, string[]> = {}
  for (const metric of [...new Set([...pinned.filter((k) => metrics.includes(k)), ...metrics])]) {
    const group = groupOf(metric)
    if (
      filter &&
      ![metric, metricLabel(metric), groupLabel(group)].some((s) =>
        s.toLowerCase().includes(filter.trim().toLowerCase()),
      )
    )
      continue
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
  function changePage(next: string[]) {
    origin.current = anchor.current = null
    select([])
    show(null)
    focus('')
    pick('')
    paginate({})
    turn(next)
    if (list.current) list.current.scrollTop = 0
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
        {(cursor || data?.next_cursor) && (
          <div className="row">
            <IconButton
              label="上一页实验"
              disabled={!cursor}
              onClick={() => changePage(cursors.slice(0, -1))}
            >
              <ChevronLeft />
            </IconButton>
            <span className="spacer" />
            <small>第 {cursors.length} 页</small>
            <span className="spacer" />
            <IconButton
              label="下一页实验"
              disabled={!data?.next_cursor}
              onClick={() => data?.next_cursor && changePage([...cursors, data.next_cursor])}
            >
              <ChevronRight />
            </IconButton>
          </div>
        )}
        <div className="ex-modes">
          {[Table2, ChartLine, FileText].map((Icon, i) => (
            <IconButton
              key={i}
              className={mode === i ? 'on' : ''}
              label={['实验表格', '实验指标', '训练日志'][i]}
              onClick={() => setMode(i)}
            >
              <Icon />
            </IconButton>
          ))}
        </div>
        <label className="ex-search">
          <Search />
          <input
            placeholder={cursor || data?.next_cursor ? '搜索本页实验' : '搜索实验'}
            value={q}
            onChange={(e) => query(e.target.value)}
          />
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
          label="显示或隐藏全部指标"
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
                    background: on
                      ? palette[(all.length - 1 - all.findIndex((item) => item.id === r.id)) % palette.length]
                      : undefined,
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
        <input placeholder="搜索指标" value={filter} onChange={(e) => find(e.target.value)} />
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
        <Button onClick={() => setMode(mode === 2 ? 1 : 2)}>{mode === 2 ? '查看指标' : '查看日志'}</Button>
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
      {failure && (
        <p className="pad" role="alert">
          {failure}
        </p>
      )}
      {mode !== 0 && details}
      {data && picked && !current && !linked.loading ? (
        <div className="ex-empty stack">
          <p role="alert">当前项目中找不到这个实验。</p>
          <Button onClick={() => go('experiments')}>查看全部实验</Button>
        </div>
      ) : !current ? (
        <div className="ex-empty stack">
          <h2>{data && !linked.loading ? '还没有实验' : '正在读取实验…'}</h2>
          <p>选择特征版本并训练一个模型，图表将根据实际指标生成。</p>
          <Button onClick={() => go('models')} primary>
            新建实验
          </Button>
        </div>
      ) : mode === 2 ? (
        <div className="stack pad">
          <input placeholder="搜索日志" value={logSearch} onChange={(e) => search(e.target.value)} />
          <pre>
            {(logs.data?.items ?? current.logs)
              ?.filter((v) => v.toLowerCase().includes(logSearch.toLowerCase()))
              .join('\n') || '暂无匹配日志'}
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
                    .filter(([k]) => k.startsWith('test/') && !isLossAlias(k, [r]))
                    .slice(0, 2)
                    .map(([k, v]) => (
                      <div key={k} title={k + ' · ' + exact(v.at(-1))}>
                        {metricLabel(k)} {display(k, v.at(-1))}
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
          {history.loading ? (
            <div className="ex-empty">正在读取曲线…</div>
          ) : disagree ? (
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
                ? '点击实验旁的眼睛显示指标。'
                : filter
                  ? '没有匹配的指标。'
                  : '等待训练器上报指标。'}
            </div>
          ) : (
            orderKeys.map((group, i) => {
              const scores: string[] = [],
                charts: string[] = []
              for (const key of groups[group]) {
                if (shown.some((run) => run.metrics?.[key]?.length > 1)) charts.push(key)
                else scores.push(key)
              }
              const raw = rawGroups.includes(group)
              const per = Math.min(cols, capacity) * 2,
                count = Math.ceil(charts.length / per),
                at = Math.max(0, Math.min(page[group] || 0, count - 1)),
                close = closed.includes(group)
              return (
                <section
                  key={group}
                  ref={(el) => {
                    refs.current[group] = el
                  }}
                  className="ex-group"
                  data-solo={cols > 1 && !scores.length && charts.length === 1 && !close}
                  data-chart-first={charts.length > 0}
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
                      {groupLabel(group)}
                    </button>
                    <small>{groups[group].length}</small>
                    {scores.length > 0 && lines.length === 1 && (
                      <small className="ex-score-run">{displayName(lines[0].run)}</small>
                    )}
                    <span className="spacer" />
                    {!close && scores.length > 0 && (
                      <Button
                        className="ex-raw"
                        aria-label={groupLabel(group) + '原始值'}
                        aria-pressed={raw}
                        onClick={() =>
                          setRawGroups(raw ? rawGroups.filter((k) => k !== group) : [...rawGroups, group])
                        }
                      >
                        <CodeXml /> 原始值
                      </Button>
                    )}
                    {!close && count > 1 && (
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
                  {!close && scores.length > 0 && (
                    <Scores
                      lines={lines}
                      metrics={scores}
                      group={group}
                      highlight={highlight}
                      raw={raw}
                      elapsed={horizontal === 'elapsed'}
                    />
                  )}
                  {!close && charts.length > 0 && (
                    <div className={'ex-grid cols-' + Math.min(cols, capacity, charts.length - at * per)}>
                      {charts.slice(at * per, (at + 1) * per).map((k) => (
                        <MetricPlot
                          key={k}
                          lines={lines}
                          metric={k}
                          label={metricLabel(k)}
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
                  {groupLabel(k)} · {groups[k].length}
                </Button>
              ))}
              {!orderKeys.length && <p>没有可见指标。</p>}
            </div>
          )}
          {dialog === 'settings' && (
            <div className="ex-inline-settings">
              <Field label="横轴" hint="按耗时对齐时，仅使用实际采样时间。">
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
                    <option key={m} value={m}>
                      {groupLabel(groupOf(m))} · {metricLabel(m)}
                    </option>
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
                  locate(groupOf(m))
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
              label={metricLabel(expanded)}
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
                    { length: Math.max(0, ...shown.map((r) => r.metrics?.[expanded]?.length || 0)) },
                    (_, i) => (
                      <tr key={i}>
                        <td>{i + 1}</td>
                        {shown.map((r) => (
                          <td key={r.id}>{exact(r.metrics?.[expanded]?.[i])}</td>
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
