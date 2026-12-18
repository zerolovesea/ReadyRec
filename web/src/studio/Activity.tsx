import { createContext, useContext, useEffect, useId, useRef, useState } from 'react'
import {
  Activity,
  Check,
  ArrowUpRight,
  ChevronDown,
  Cpu,
  Pin,
  PinOff,
  Server,
  RefreshCw,
  X,
} from 'lucide-react'
import { Choice } from '../shared/Choice'
import { stateNames } from './trainer/catalog'
import { route, stateText, type Job } from './spark/model'
import { caption, display, priority } from './spark/measures'
import { Button, IconButton, useResource, type StudioProps, type API } from './ui'
import type { components } from './contracts'

type Item = components['schemas']['Activity']
type Go = StudioProps['go']
const activityDelay = (result?: { items: Item[] }) =>
  result?.items?.some((item) => item.active) ? 2500 : 12000
export function useActivity(api: API, project: string, page: string) {
  const [metrics, choose] = useState<Record<string, string>>({})
  const [pinned, pin] = useState('')
  const [collapsed, hide] = useState('')
  const { data, error, loading, refresh } = useResource<{ items: Item[] }>(
    api,
    project ? '/activity' : '',
    activityDelay,
  )
  const items = data?.items ?? []
  const key = (item: Item) => project + '/' + item.id
  const selected = items.find((item) => item.active && key(item) === pinned)
  const current = selected ?? items.find((item) => item.active)
  const headline = current && key(current) !== collapsed ? current : undefined
  const dismiss = () => {
    if (current) hide(key(current))
  }
  const metricFor = (item: Item) => {
    const preferred = metrics[key(item)]
    return item.series[preferred]?.length ? preferred : primaryMetric(item)
  }
  const selectMetric = (item: Item, metric: string) => {
    choose((old) => ({ ...old, [key(item)]: metric }))
    if (item.active) {
      hide('')
      if (item !== current) pin(key(item))
    }
  }
  const togglePin = (item: Item) => {
    if (item.active) {
      hide('')
      pin(selected === item ? '' : key(item))
    }
  }
  const running = items.filter((item) => item.active).length
  useEffect(() => {
    const resync = () => {
      if (!document.hidden) refresh()
    }
    document.addEventListener('visibilitychange', resync)
    return () => document.removeEventListener('visibilitychange', resync)
  }, [refresh])
  // Reflect new submissions and approvals immediately when navigation follows.
  const previous = useRef({ project, page })
  useEffect(() => {
    if (project && previous.current.project === project && previous.current.page !== page) refresh()
    previous.current = { project, page }
  }, [page, project, refresh])
  return {
    items,
    running,
    error,
    loading,
    refresh,
    metricFor,
    selectMetric,
    selected,
    togglePin,
    headline,
    dismiss,
  }
}
export const ActivityContext = createContext<ReturnType<typeof useActivity> | null>(null)
export function taskState(item: Item) {
  if (item.engine === 'local') return stateNames[item.state] ?? item.state
  if (item.snapshot && item.state === 'trained') return '训练完成'
  return stateText(item.algorithm, item.state as Job['state']) ?? item.state
}
function label(key: string) {
  return caption(key)
    .replace('曲线下面积 AUC', 'AUC')
    .replace('归一化折损增益', 'NDCG')
    .replace('均方根误差', 'RMSE')
    .replace('平均倒数排名', 'MRR')
    .replace('平均精度均值', 'MAP')
    .replace(' · ', ' ')
    .replace(' 损失', '损失')
}
export function primaryMetric(item: Item) {
  const keys = Object.keys(item.series).filter((key) => item.series[key].length)
  return ['train/loss', 'valid/loss', 'valid/auc', ...priority(keys)].find((key) => keys.includes(key))
}
function Trace({ values }: { values: number[] }) {
  const id = useId()
  if (values.length < 2) return null
  const lo = Math.min(...values),
    range = Math.max(...values) - lo
  const points = values
    .map((v, i) => 2 + (94 * i) / (values.length - 1) + ',' + (range ? 27 - 24 * ((v - lo) / range) : 15))
    .join(' ')
  return (
    <svg viewBox="0 0 100 30" className="rr-trace" aria-hidden>
      <defs>
        <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
          <stop stopColor="currentColor" stopOpacity=".19" />
          <stop offset="1" stopColor="currentColor" stopOpacity="0" />
        </linearGradient>
      </defs>
      <polygon points={'2,30 ' + points + ' 96,30'} fill={'url(#' + id + ')'} />
      <polyline points={points} fill="none" stroke="currentColor" strokeWidth="1.65" strokeLinejoin="round" />
      <circle
        cx="96"
        cy={range ? 27 - 24 * ((values[values.length - 1] - lo) / range) : 15}
        r="2.6"
        fill="currentColor"
      />
    </svg>
  )
}
function Value({ item, metric }: { item: Item; metric: string }) {
  const values = item.series[metric]
  return (
    <>
      <Trace values={values} />
      <span className="rr-reading">
        {label(metric)} <b key={values.at(-1)}>{display(metric, values.at(-1))}</b>
      </span>
    </>
  )
}
function Progress({ item }: { item: Item }) {
  return (
    <span
      className="rr-run-state"
      data-live={item.active}
      data-failed={['failed', 'unknown'].includes(item.state)}
    >
      {taskState(item)}
      {item.total > 0 && (
        <span>
          {' '}
          {item.step} / {item.total} {item.unit}
        </span>
      )}
    </span>
  )
}
function ProgressLine({ item }: { item: Item }) {
  if (!item.active || item.total <= 0) return null
  return (
    <span className="rr-run-track" aria-hidden="true">
      <i style={{ transform: 'scaleX(' + Math.min(1, item.step / item.total) + ')' }} />
    </span>
  )
}
export function ActivityToggle({ open, toggle }: { open: boolean; toggle: () => void }) {
  const {
    headline: latest,
    items,
    running,
    error,
    loading,
    selected,
    metricFor,
    dismiss,
  } = useContext(ActivityContext)!
  const metric = latest && metricFor(latest)
  // A short acknowledgment replaces the running glyph only for a task the
  // user actually saw in flight. Never replay an old completion on launch.
  const prior = useRef('')
  const [finished, finish] = useState('')
  useEffect(() => {
    const ended = items.find((item) => item.id === prior.current && !item.active)
    prior.current = latest?.id ?? ''
    if (
      ended &&
      !latest &&
      ['succeeded', 'trained', 'delivered', 'predicted', 'published'].includes(ended.state)
    )
      finish(ended.id)
  }, [items, latest])
  useEffect(() => {
    if (!finished) return
    const timer = window.setTimeout(() => finish(''), 1400)
    return () => clearTimeout(timer)
  }, [finished])
  return (
    <>
      <Button
        className="rr-pulse"
        data-completed={(!!finished && !running) || undefined}
        aria-expanded={open}
        aria-controls="rr-jobs"
        onClick={toggle}
        aria-label="后台任务与指标"
      >
        {selected ? <Pin /> : finished && !running ? <Check /> : <Activity />}
        <span className="rr-pulse-label">
          {error ? '同步中断' : loading ? '读取任务' : running ? running + ' 项运行中' : '后台任务'}
        </span>
        {latest && !error && (
          <>
            <span className="rr-pulse-job">{[latest.name, latest.version].filter(Boolean).join(' · ')}</span>
            <Progress item={latest} />
            <ProgressLine item={latest} />
            {metric && <Value item={latest} metric={metric} />}
          </>
        )}
        <ChevronDown />
      </Button>
      {latest && (
        <IconButton className="rr-dismiss" label="收起任务详情，继续后台运行" onClick={dismiss}>
          <X />
        </IconButton>
      )}
    </>
  )
}
export function ActivityList({ go, limit }: { go: Go; limit?: number }) {
  const { items, error, loading, refresh, selected, togglePin, metricFor, selectMetric } =
    useContext(ActivityContext)!
  if (error)
    return (
      <div className="row">
        <span role="alert">{error}</span>
        <Button onClick={refresh}>重试</Button>
      </div>
    )
  if (loading) return <small>正在同步任务…</small>
  if (!items.length)
    return (
      <div className="rr-no-tasks">
        <Activity />
        <b>还没有训练记录</b>
        <p>提交训练后，这里会同步本机和 Spark 的任务进度与指标。</p>
        <Button onClick={() => go('home')}>
          查看项目流程 <ArrowUpRight />
        </Button>
      </div>
    )
  return (
    <div className="rr-activity-list">
      {items.slice(0, limit).map((item) => {
        const keys = priority(Object.keys(item.series).filter((key) => item.series[key].length))
        const metric = metricFor(item)
        const cluster = item.engine !== 'local'
        const name = [item.name, item.version].filter(Boolean).join(' · ')
        return (
          <div className="rr-activity-item" key={item.id}>
            <button
              className="rr-activity-name"
              title={name}
              onClick={() => (cluster ? go('spark', route(item.id)) : go('experiments', item.id))}
            >
              {cluster ? <Server /> : <Cpu />}
              <span>
                <b>{name}</b>
                <small>
                  {cluster ? 'Spark' : '本机'} ·{' '}
                  {new Date(item.updated_at).toLocaleString('zh-CN', {
                    month: 'numeric',
                    day: 'numeric',
                    hour: '2-digit',
                    minute: '2-digit',
                    hour12: false,
                  })}
                </small>
              </span>
              <ArrowUpRight />
            </button>
            <Progress item={item} />
            {item.active && (
              <IconButton
                label={(selected === item ? '取消固定 ' : '固定到顶栏 ') + name}
                aria-pressed={selected === item}
                onClick={() => togglePin(item)}
                className="rr-pin"
              >
                {selected === item ? <PinOff /> : <Pin />}
              </IconButton>
            )}
            {metric && (
              <div className="rr-next-metric">
                {keys.length === 1 ? (
                  <Value item={item} metric={metric} />
                ) : (
                  <>
                    <Trace values={item.series[metric]} />
                    <Choice
                      aria-label={name + ' 关注指标'}
                      value={metric}
                      onValueChange={(key) => selectMetric(item, key)}
                    >
                      {keys.map((key) => (
                        <option key={key} value={key}>
                          {label(key)}
                        </option>
                      ))}
                    </Choice>
                    <span className="rr-reading">
                      <b key={metric}>{display(metric, item.series[metric].at(-1))}</b>
                    </span>
                  </>
                )}
              </div>
            )}
            <ProgressLine item={item} />
          </div>
        )
      })}
    </div>
  )
}
export function ActivityPanel({ go, close }: { go: Go; close?: () => void }) {
  const { running, refresh } = useContext(ActivityContext)!
  return (
    <section id="rr-jobs" className="rr-jobs" aria-label="后台任务">
      <div className="row">
        <b>后台任务与指标</b>
        <small>{running ? running + ' 项正在运行' : '当前项目 · 最近更新'}</small>
        <span className="spacer" />
        <Button onClick={() => go('experiments')}>
          实验对比 <ArrowUpRight />
        </Button>
        <IconButton label="刷新任务" onClick={refresh}>
          <RefreshCw />
        </IconButton>
        {close && (
          <IconButton label="关闭后台任务" onClick={close}>
            <X />
          </IconButton>
        )}
      </div>
      <ActivityList go={go} />
    </section>
  )
}
