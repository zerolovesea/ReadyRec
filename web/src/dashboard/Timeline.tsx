import { useState, type PointerEvent } from 'react'

type Point = { label: string; value: number | null }
const format = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 })
const unit = new Intl.NumberFormat('zh-CN', { notation: 'compact', maximumFractionDigits: 1 })

/** 只显示真实观测值。支持鼠标、触摸及方向键查询，未采样的时段不连线。 */
export function Timeline({
  initial,
  points,
  title,
  suffix = '',
  bars = false,
  legend = '本次会话',
}: {
  initial?: number
  points: Point[]
  title: string
  suffix?: string
  bars?: boolean
  legend?: string
}) {
  const [hover, set] = useState<number>()
  if (!points.length)
    return (
      <div className="waiting" role="status">
        等待工作区返回首个样本…
      </div>
    )
  const current = Math.min(hover ?? initial ?? points.length - 1, points.length - 1)
  const selected = points[current]
  const show = selected.value === null ? '无曝光' : format.format(selected.value) + suffix
  const max = Math.max(1, ...points.map((p) => p.value ?? 0))
  const scale = Math.pow(10, Math.floor(Math.log10(max)))
  const integer = !suffix
  const ceiling = integer ? Math.ceil(max / 4) * 4 : (Math.ceil((max / scale) * 2) * scale) / 2
  const x = (i: number) =>
    points.length === 1 ? 50 : bars ? (100 * (i + 0.5)) / points.length : (100 * i) / (points.length - 1)
  // 首尾各保留一个时间刻度。按间隔等分，避免追加的最后一次采样挤住前一个时间。
  const labelCount = Math.min(points.length, bars ? 5 : 4)
  const labels = Array.from({ length: labelCount }, (_, i) =>
    Math.round((i * (points.length - 1)) / Math.max(1, labelCount - 1)),
  )
  const y = (n: number | null) => 100 * (1 - (n ?? 0) / ceiling)
  const path = points
    .map((p, i) =>
      p.value === null ? '' : (i && points[i - 1].value !== null ? 'L' : 'M') + x(i) + ' ' + y(p.value),
    )
    .join(' ')
  function locate(event: PointerEvent<HTMLDivElement>) {
    const rect = event.currentTarget.getBoundingClientRect()
    if (rect.width <= 0 || !Number.isFinite(event.clientX)) return
    const w = (event.clientX - rect.left) / rect.width
    set(
      Math.max(
        0,
        Math.min(
          points.length - 1,
          bars ? Math.floor(w * points.length) : Math.round(w * (points.length - 1)),
        ),
      ),
    )
  }
  return (
    <figure className="timeline">
      <figcaption>
        <span>{title}</span>
        <span className="legend">
          <i /> {legend}
        </span>
      </figcaption>
      <div
        className="plot"
        role="slider"
        tabIndex={0}
        aria-label={title}
        aria-valuenow={current}
        aria-valuemin={0}
        aria-valuemax={points.length - 1}
        aria-valuetext={selected.label + ' ' + show}
        onKeyDown={(e) => {
          if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
            e.preventDefault()
            set(Math.max(0, Math.min(points.length - 1, current + (e.key === 'ArrowRight' ? 1 : -1))))
          }
        }}
        onPointerDown={locate}
        onPointerMove={locate}
        onPointerLeave={(event) => {
          if (event.pointerType !== 'touch') set(undefined)
        }}
      >
        {[0, 1, 2, 3, 4].map((i) => (
          <span key={i} className="axis" style={{ top: i * 25 + '%' }}>
            <small>
              {unit.format(((4 - i) * ceiling) / 4)}
              {suffix}
            </small>
          </span>
        ))}
        {!bars && points.length > 1 && (
          <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
            {!points.some((p) => p.value === null) && (
              <path d={path + ' V100 H0 Z'} fill="currentColor" opacity=".035" />
            )}
            <path
              vectorEffect="non-scaling-stroke"
              d={path}
              strokeWidth="2"
              fill="none"
              stroke="currentColor"
              className="line"
            />
          </svg>
        )}
        {points.map(
          (p, i) =>
            p.value !== null && (
              <span
                className={
                  bars
                    ? 'plot-bar'
                    : points[i - 1]?.value == null && points[i + 1]?.value == null
                      ? 'tick isolated'
                      : 'tick'
                }
                key={i}
                style={{ left: x(i) + '%', height: 100 - y(p.value) + '%' }}
              />
            ),
        )}
        <span className="cursor" style={{ left: x(current) + '%' }}>
          {selected.value !== null && <i style={{ top: y(selected.value) + '%' }} />}
        </span>
        <span
          className={'hint ' + (x(current) > 55 ? 'left' : '')}
          style={{ left: x(current) + '%', top: Math.min(y(selected.value), 68) + '%' }}
        >
          {selected.label}
          <b>{show}</b>
        </span>
        <div className={bars ? 'xlabels bars' : 'xlabels'}>
          {labels.map((i) => (
            <span key={i} style={{ left: x(i) + '%' }}>
              {points[i].label}
            </span>
          ))}
        </div>
      </div>
    </figure>
  )
}
