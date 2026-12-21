import { type PointerEvent, useId, useMemo, useState } from 'react'
import { Choice } from '../../shared/Choice'
import { caption } from '../spark/measures'
import './metric-history.css'

type Series = Record<string, number[]>
type Line = { key: string; label: string; data: number[]; time?: number[] }
type History = { id: string; label: string; lines: Line[] }

function histories(series: Series, elapsed?: Series): History[] {
  const groups = new Map<string, Line[]>()
  for (const [key, data] of Object.entries(series)) {
    const match = /^(train|valid)\/(.+)$/.exec(key)
    if (!match || key === 'train/selected' || !data || data.length < 2 || !data.every(Number.isFinite))
      continue
    const [, stage, name] = match
    const lines = groups.get(name) ?? []
    lines.push({ key, label: stage === 'train' ? '训练' : '验证', data, time: elapsed?.[key] })
    groups.set(name, lines)
  }
  const result: History[] = []
  const rank = (name: string) => (name === 'loss' ? 0 : name.endsWith('loss') ? 1 : 2)
  for (const [name, lines] of [...groups].sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b))) {
    lines.sort((a, b) => a.key.localeCompare(b.key))
    const [a, b] = lines
    // Do not interpolate a missing validation sample, even if the lengths happen to match.
    const aligned =
      b &&
      a.data.length === b.data.length &&
      ((!a.time && !b.time) ||
        (a.time?.length === a.data.length &&
          b.time?.length === b.data.length &&
          a.time.every((t, i) => t === b.time?.[i])))
    if (b && !aligned) {
      for (const line of lines) result.push({ id: line.key, label: caption(line.key), lines: [line] })
    } else {
      result.push({ id: name, label: caption(a.key).replace(/^(训练|验证) · /, ''), lines })
    }
  }
  return result
}

export function MetricHistory({ series, elapsed }: { series: Series; elapsed?: Series }) {
  const options = useMemo(() => histories(series, elapsed), [series, elapsed])
  const [metric, choose] = useState('')
  const active = options.find((item) => item.id === metric) ?? options[0]
  if (!active) return null
  return (
    <section className="metric-history" aria-label="训练曲线">
      <div className="mh-title">
        <h3>训练曲线</h3>
        {options.length === 1 ? (
          <span>{active.label}</span>
        ) : (
          <Choice aria-label="曲线指标" value={active.id} onValueChange={choose}>
            {options.map((option) => (
              <option key={option.id} value={option.id}>
                {option.label}
              </option>
            ))}
          </Choice>
        )}
      </div>
      <Trace key={active.id} history={active} />
    </section>
  )
}

const axis = new Intl.NumberFormat('zh-CN', { maximumSignificantDigits: 5, useGrouping: false })
const tick = (x: number) =>
  Math.abs(x) >= 1e5 || (x !== 0 && Math.abs(x) < 0.0001) ? x.toExponential(2) : axis.format(x)

function Trace({ history }: { history: History }) {
  const uid = useId()
  const [cursor, move] = useState<number>()
  const { lines, label } = history
  const last = lines[0].data.length - 1
  const at = Math.min(cursor ?? last, last)
  const { paths, y, levels } = useMemo(() => {
    let min = Infinity,
      max = -Infinity
    for (const { data } of lines)
      for (const v of data) {
        min = Math.min(min, v)
        max = Math.max(max, v)
      }
    const y = (v: number) => (max === min ? 50 : ((max - v) / (max - min)) * 100)
    const paths = lines.map(({ data }) =>
      data.map((v, i) => (i ? 'L' : 'M') + (i / last) * 1000 + ' ' + y(v)).join(''),
    )
    return { paths, y, levels: max === min ? [max] : [max, (max + min) / 2, min] }
  }, [lines, last])
  const left = (at / last) * 100 + '%'
  const time = lines[0].time?.[at]
  const stamp = time !== undefined && Number.isFinite(time) ? time / 1e6 + ' 秒' : ''
  const description = lines.map((line) => line.label + ' ' + line.data[at]).join('，')
  const ticks = Math.min(4, last)
  function locate(event: PointerEvent<HTMLDivElement>) {
    const box = event.currentTarget.getBoundingClientRect()
    if (!box.width || !Number.isFinite(event.clientX)) return
    const step = Math.round(((event.clientX - box.left) / box.width) * last)
    move(Math.max(0, Math.min(last, step)))
  }
  return (
    <>
      <div className="mh-values">
        {lines.map((line) => (
          <span key={line.key} className={line.label === '验证' ? 'mh-valid' : ''}>
            <i />
            {line.label}
            <b title={String(line.data[at])}>{Number(line.data[at].toPrecision(5))}</b>
          </span>
        ))}
        <span>
          采样点 {at + 1} / {last + 1}
        </span>
      </div>
      <div className="mh-frame">
        <div className="mh-axis" aria-hidden>
          {levels.map((v, i) => (
            <span key={i} style={{ top: y(v) + '%' }}>
              {tick(v)}
            </span>
          ))}
        </div>
        <div
          className="mh-plot"
          role="slider"
          tabIndex={0}
          aria-label={label + '采样点'}
          aria-valuemin={1}
          aria-valuemax={last + 1}
          aria-valuenow={at + 1}
          aria-valuetext={['采样点 ' + (at + 1), stamp, description].filter(Boolean).join('，')}
          onPointerMove={locate}
          onPointerDown={locate}
          onPointerLeave={(event) => {
            if (event.pointerType === 'mouse') move(undefined)
          }}
          onBlur={() => move(undefined)}
          onKeyDown={(event) => {
            switch (event.key) {
              case 'Home':
                move(0)
                break
              case 'End':
                move(last)
                break
              case 'ArrowLeft':
              case 'ArrowDown':
                move(Math.max(0, at - 1))
                break
              case 'ArrowRight':
              case 'ArrowUp':
                move(Math.min(last, at + 1))
                break
              default:
                return
            }
            event.preventDefault()
          }}
        >
          <svg viewBox="0 0 1000 100" preserveAspectRatio="none" aria-hidden>
            {[0, 25, 50, 75, 100].map((n) => (
              <path key={n} d={'M0 ' + n + 'H1000'} className="mh-rule" />
            ))}
            {lines.map((line, i) => (
              <g key={line.key} className={line.label === '验证' ? 'mh-valid' : ''}>
                <defs>
                  <linearGradient id={uid + i} x1="0" x2="0" y1="0" y2="100" gradientUnits="userSpaceOnUse">
                    <stop stopColor="currentColor" stopOpacity=".12" />
                    <stop offset="1" stopColor="currentColor" stopOpacity=".008" />
                  </linearGradient>
                </defs>
                <path d={paths[i] + 'L1000 100H0Z'} fill={'url(#' + uid + i + ')'} />
                <path className="mh-line" d={paths[i]} />
              </g>
            ))}
          </svg>
          <span className="mh-guide" style={{ left }} />
          {lines.map((line) => (
            <i
              key={line.key}
              className={line.label === '验证' ? 'mh-valid' : ''}
              style={{ left, top: y(line.data[at]) + '%' }}
            />
          ))}
          <div className="mh-ticks" aria-hidden>
            {Array.from({ length: ticks + 1 }, (_, i) => {
              const n = Math.round((i * last) / ticks)
              return (
                <span key={n} style={{ left: (n / last) * 100 + '%' }}>
                  {n + 1}
                </span>
              )
            })}
          </div>
        </div>
      </div>
    </>
  )
}
