import { useEffect, useMemo, useRef, useState } from 'react'
import uPlot from 'uplot'
import 'uplot/dist/uPlot.min.css'
import { Expand } from 'lucide-react'
import { IconButton } from './ui'
import type { Run } from './trainer/types'

type PlotRun = Pick<Run, 'id' | 'name' | 'version_name' | 'metrics' | 'elapsed_us'>
export const displayName = (r: Pick<Run, 'name' | 'version_name'>) =>
  r.version_name ? r.name + '-' + r.version_name : r.name
export const short = (v: string, n = 16) =>
  v.length <= n ? v : v.slice(0, Math.floor(n * 0.6)) + '…' + v.slice(-Math.floor(n * 0.4))
export function fmt(n: number | undefined) {
  return n == null ? '—' : Number.isInteger(n) ? n.toLocaleString() : Number(n.toPrecision(5)).toString()
}
export function tickLabels(ticks: number[]) {
  for (let precision = 4; precision <= 12; precision++) {
    const rounded = ticks.map((n) => String(Number(n.toPrecision(precision))))
    if (new Set(rounded).size === ticks.length) return rounded
  }
  return ticks.map(String)
}
export function smooth(values: number[], alpha: number) {
  if (!alpha) return values
  const out: number[] = []
  values.forEach((n, i) => out.push(i ? n * (1 - alpha) + out[i - 1] * alpha : n))
  return out
}
export type Line = { run: Run; color: string }
export type Horizontal = 'step' | 'epoch' | 'elapsed'
export const axisName = { step: 'Step', epoch: 'Epoch', elapsed: '耗时 (s)' }

// Keep a missing observation distinct from a zero and never infer a time from the step.
export function alignSeries(values: number[][], times?: number[][]) {
  const xs = times
    ? [...new Set(times.flat())].sort((a, b) => a - b)
    : Array.from({ length: Math.max(0, ...values.map((row) => row.length)) }, (_, i) => i + 1)
  const ys = values.map((v, j) => {
    if (!times) return xs.map((_, i) => v[i] ?? null)
    const byTime = new Map(times[j].map((t, i) => [t, v[i]]))
    return xs.map((t) => byTime.get(t) ?? null)
  })
  return { xs, ys }
}
export type PlotLine = { run: PlotRun; color: string; epochs?: number[] }
type PlotProps = {
  horizontal?: Horizontal
  metric: string
  label?: string
  lines: PlotLine[]
  expand?: () => void
  highlight: string
  alpha: number
  sync: string
}
export function MetricPlot({
  metric,
  label,
  lines,
  expand,
  highlight,
  alpha,
  sync,
  horizontal = 'step',
}: PlotProps) {
  const host = useRef<HTMLDivElement>(null),
    tip = useRef<HTMLDivElement>(null)
  const [index, point] = useState(-1)
  const data = lines.filter((l) => l.run.metrics?.[metric]?.length)
  const sameModel = data.length > 1 && data.every(({ run }) => run.name === data[0].run.name)
  const elapsed = horizontal === 'elapsed'
  const missingTime =
    elapsed && data.some(({ run }) => run.elapsed_us?.[metric]?.length !== run.metrics[metric].length)
  const series = JSON.stringify(
    data.map(({ run, color, epochs }) => ({
      epochs: horizontal === 'epoch' ? epochs : undefined,
      nums: run.metrics[metric],
      color,
      active: highlight === run.id,
      times: elapsed ? run.elapsed_us?.[metric] : undefined,
    })),
  )
  const { values, aligned, raw } = useMemo(() => {
    const values = JSON.parse(series) as {
      nums: number[]
      color: string
      active: boolean
      times?: number[]
      epochs?: number[]
    }[]
    const times =
      elapsed && !missingTime
        ? values.map((x) => x.times!.map((t) => t / 1e6))
        : values.every((x) => x.epochs?.length === x.nums.length)
          ? values.map((x) => x.epochs!)
          : undefined
    const nums = values.map((x) => x.nums)
    const raw = alignSeries(nums, times)
    return {
      values,
      raw,
      aligned: alpha
        ? alignSeries(
            nums.map((v) => smooth(v, alpha)),
            times,
          )
        : raw,
    }
  }, [series, elapsed, missingTime, alpha])
  const plot = useRef<uPlot | null>(null)
  useEffect(() => {
    const el = host.current
    if (!el || !values.length || missingTime) return
    const length = aligned.xs.length
    const data: uPlot.AlignedData = [aligned.xs, ...aligned.ys]
    const setup = () => {
      const css = getComputedStyle(el),
        muted = css.getPropertyValue('--muted'),
        rule = css.getPropertyValue('--line')
      const axis = {
        stroke: muted,
        font: '11px -apple-system, sans-serif',
        ticks: { show: false },
        grid: { stroke: rule, width: 1 },
        gap: 6,
      }
      plot.current?.destroy()
      plot.current = new uPlot(
        {
          width: el.clientWidth || 270,
          height: el.clientHeight || 190,
          padding: [10, 17, 0, 4],
          scales: {
            x: {
              time: false,
              ...(length === 1
                ? { range: [0, Math.max(0.000001, 2 * aligned.xs[0])] as [number, number] }
                : {}),
            },
          },
          axes: [
            {
              ...axis,
              grid: { show: false },
              size: 26,
              space: 31,
              filter: (_, ticks) => ticks.map((v) => (elapsed || Number.isInteger(v) ? v : null)),
            },
            {
              ...axis,
              size: 51,
              space: 26,
              values: (_, ticks) => tickLabels(ticks),
            },
          ],
          cursor: {
            show: true,
            y: false,
            drag: { x: false, y: false, setScale: false },
            sync: { key: sync + horizontal, scales: ['x', null] },
            points: { size: 6 },
          },
          legend: { show: false },
          series: [
            {},
            ...values.map(({ color, active, nums }) => ({
              spanGaps: elapsed,
              stroke: color,
              width: active ? 2.6 : 1.5,
              points: { show: nums.length <= 2, size: nums.length === 1 ? 7 : 4, fill: color },
              alpha: highlight && !active ? 0.42 : 1,
            })),
          ],
          hooks: {
            setCursor: [
              (u) => {
                const at = u.cursor.idx ?? -1
                point(at)
                if (tip.current) {
                  const x = (u.cursor.left ?? 0) + 50,
                    tw = tip.current.offsetWidth || 155
                  tip.current.style.left =
                    Math.max(
                      6,
                      Math.min(el.clientWidth - tw - 6, x + tw + 12 >= el.clientWidth ? x - tw - 10 : x + 10),
                    ) + 'px'
                }
              },
            ],
          },
        },
        data,
        el,
      )
    }
    setup()
    const resize = new ResizeObserver(() => {
      if (el.clientWidth && el.clientHeight)
        plot.current?.setSize({ width: el.clientWidth, height: el.clientHeight })
    })
    resize.observe(el)
    const theme = new MutationObserver(setup)
    theme.observe(el.closest('.rr') ?? el, { attributes: true, attributeFilter: ['class'] })
    return () => {
      resize.disconnect()
      theme.disconnect()
      plot.current?.destroy()
      plot.current = null
    }
  }, [values, aligned, missingTime, elapsed, sync, highlight, horizontal])
  return (
    <section className={'metric-chart ' + (expand ? '' : 'detail-chart')}>
      <div className="chart-title" title={metric}>
        {label ?? metric}
        {label && !expand && <code className="muted"> · {metric}</code>}
        {expand && (
          <IconButton label={'展开 ' + metric} onClick={expand}>
            <Expand />
          </IconButton>
        )}
      </div>
      <div className="chart-legend">
        {data.slice(0, 6).map(({ run, color }) => (
          <span key={run.id} title={displayName(run)} style={{ color }}>
            <span className="plot-key">{short(displayName(run), 13)}</span>
            <span className="plot-key-compact">
              {short(sameModel ? run.version_name : displayName(run), 8)}
            </span>
          </span>
        ))}
        {data.length > 6 && <small>+{data.length - 6}</small>}
      </div>
      <div
        className="plot-host"
        ref={host}
        role="img"
        aria-label={metric + '，横轴 ' + axisName[horizontal]}
        tabIndex={0}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            expand?.()
            return
          }
          const u = plot.current
          if (!u) return
          if (e.key === 'Escape') {
            u.setCursor({ left: -10, top: -10 })
            return
          }
          if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
            e.preventDefault()
            const i = Math.max(0, Math.min(u.data[0].length - 1, index + (e.key === 'ArrowRight' ? 1 : -1)))
            u.setCursor({ left: u.valToPos(u.data[0][i], 'x'), top: 10 })
          }
        }}
      />
      {data.length > 0 && !missingTime && <small className="plot-step">{axisName[horizontal]}</small>}
      {missingTime && <span className="plot-empty">旧实验缺少计时，请切换到步数</span>}
      {!data.length && <span className="plot-empty">没有已显示的记录</span>}
      {index >= 0 && raw.xs[index] != null && !missingTime && (
        <div ref={tip} className="plot-tip">
          <b>
            {axisName[horizontal]} {fmt(raw.xs[index])} · 原值
          </b>
          {data.map(({ run, color }, j) => (
            <div className="row" key={run.id}>
              <span style={{ color }}>{short(displayName(run), 12)}</span>
              <span className="spacer" />
              {fmt(raw.ys[j][index] ?? undefined)}
            </div>
          ))}
        </div>
      )}
    </section>
  )
}
