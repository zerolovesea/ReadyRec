import { useMemo, useState, type RefObject } from 'react'
import { ChevronDown, ChevronRight, ChevronUp } from 'lucide-react'
import { IconButton, type InspectorHandle } from '../ui'
import { type Layer, type Parameter } from './architecture'

export const rowHeight = 40

export function useLayerInspector(
  form: RefObject<HTMLFormElement | null>,
  inspector: RefObject<InspectorHandle | null>,
) {
  const [selected, select] = useState('')
  function edit(parameter: Parameter) {
    const target = form.current?.querySelector<HTMLElement>(`[data-fit-key="${parameter}"]`)
    if (!target) return
    let section = target.closest('details')
    while (section) {
      section.open = true
      section = section.parentElement?.closest('details') ?? null
    }
    inspector.current?.focus(target)
  }
  return {
    selected,
    edit,
    onFocus: (el: HTMLElement) => select(el.dataset.fitKey || ''),
    clear: () => select(''),
  }
}

export function LayerNavigator({
  rows,
  index,
  edit,
  busy,
}: {
  rows: Layer[]
  index: number
  edit: (parameter: Parameter) => void
  busy: boolean
}) {
  const layer = rows[index]
  return (
    <div className="fit-layer-nav" role="group" aria-label="图层导航">
      <small>
        {index + 1} / {rows.length}
      </small>
      <b>{layer.title}</b>
      <span key={layer.parameter + layer.value} className="fit-value">
        {layer.value}
      </span>
      <IconButton label="上一层" disabled={busy || !index} onClick={() => edit(rows[index - 1].parameter)}>
        <ChevronUp size={15} />
      </IconButton>
      <IconButton
        label="下一层"
        disabled={busy || index === rows.length - 1}
        onClick={() => edit(rows[index + 1].parameter)}
      >
        <ChevronDown size={15} />
      </IconButton>
    </div>
  )
}

type Point = { x: number; y: number; path: number; index: number }
function points({ paths }: Layer, row: number): Point[] {
  const pitch = 228 / paths.length
  return paths.flatMap((count, path) =>
    Array.from({ length: count }, (_, index) => ({
      path,
      index,
      y: (row + 0.5) * rowHeight,
      x: pitch * (path + 0.5) + (index - (count - 1) / 2) * Math.min(46, (pitch - 13) / count),
    })),
  )
}

function bend(from: Point, to: Point) {
  const mid = (from.y + to.y) * 0.5
  return `C${from.x} ${mid} ${to.x} ${mid} ${to.x} ${to.y}`
}

function drawing(rows: Layer[]) {
  const levels = rows.map(points)
  // Forks use isolated paths until the model merges them. Tree vertices
  // have a single parent. The moving samples travel over the same links.
  const connects = (i: number, from: Point, to: Point) => {
    const current = rows[i],
      prev = rows[i - 1]
    if (current.shape === 'tree' && prev.shape === 'tree') return from.index === Math.floor(to.index / 2)
    if (current.parameter === 'group_limit') return from.index % current.paths[0] === to.index
    return prev.paths.length !== current.paths.length || from.path === to.path
  }
  const wires = levels.map((dots, i) =>
    i === 0
      ? ''
      : dots
          .flatMap((to) =>
            levels[i - 1]
              .filter((from) => connects(i, from, to))
              .map((from) => `M${from.x} ${from.y}${bend(from, to)}`),
          )
          .join(''),
  )
  const signals =
    levels.length < 2
      ? []
      : [0, 1].map((side) => {
          let path = ''
          let last: Point | undefined
          levels.forEach((dots, i) => {
            const choices = dots.filter((to) => !last || connects(i, last, to))
            const fraction = side === 0 ? (i % 2 ? 0.41 : 0.12) : i % 2 ? 0.6 : 0.87
            const next = choices[Math.floor(choices.length * fraction)]
            if (!next) return
            path += last ? bend(last, next) : `M${next.x} ${next.y}`
            last = next
          })
          return path
        })
  return { levels, wires, signals }
}

function Diagram({ rows, selected }: { rows: Layer[]; selected: string }) {
  const { levels, wires, signals } = useMemo(() => drawing(rows), [rows])
  return (
    <svg
      className="fit-diagram"
      preserveAspectRatio="none"
      viewBox={`0 0 228 ${rows.length * rowHeight}`}
      aria-hidden
    >
      {wires.map(
        (d, i) =>
          d && (
            <path
              key={rows[i].parameter}
              d={d}
              className={'fit-wires' + (rows[i].parameter === selected ? ' active' : '')}
            />
          ),
      )}
      {signals.map((d, i) => (
        <path key={i} className="fit-route" d={d} />
      ))}
      {levels.map((dots, i) => (
        <g
          key={rows[i].parameter}
          className={'fit-units ' + rows[i].shape + (selected === rows[i].parameter ? ' active' : '')}
        >
          {dots.map(({ x, y }, j) => (
            <g key={j} transform={`translate(${x} ${y})`}>
              <g className="fit-symbol">
                {rows[i].shape === 'vector' ? (
                  <rect x={-3.5} y={-7} width={7} height={14} rx={1.7} />
                ) : rows[i].shape === 'gate' ? (
                  <rect x={-4} y={-4} width={8} height={8} rx={1} transform="rotate(45)" />
                ) : rows[i].shape === 'rank' ? (
                  <rect x={-5} y={j * 2 - 10} width={10} height={19 - j * 2} rx={1.5} />
                ) : (
                  <circle r={dots.length === 1 ? 5 : 3.4} />
                )}
              </g>
            </g>
          ))}
        </g>
      ))}
      {signals.map((d, i) => (
        <path key={i} pathLength={100} className="fit-signal" d={d} />
      ))}
    </svg>
  )
}

export function Structure({
  rows,
  selected,
  edit,
  busy,
}: {
  rows: Layer[]
  selected: string
  edit: (key: Parameter) => void
  busy: boolean
}) {
  const [hovered, hover] = useState('')
  return (
    <div
      className="fit-structure nodrag nopan"
      role="group"
      aria-label="模型结构"
      aria-description="连接示意图，点数为抽样。选择任一层可编辑对应参数。"
      onPointerLeave={() => hover('')}
      onClick={(event) => event.stopPropagation()}
      onDoubleClick={(event) => event.stopPropagation()}
    >
      {rows.map(({ parameter, title, value }, i) => (
        <button
          type="button"
          key={parameter}
          className="fit-layer"
          aria-label={'设置' + title}
          aria-description={value}
          aria-pressed={selected === parameter}
          disabled={busy}
          onPointerEnter={(event) => {
            if (event.pointerType === 'mouse') hover(parameter)
          }}
          onClick={() => {
            hover('')
            edit(parameter)
          }}
          style={{ height: rowHeight }}
        >
          <span>
            <i aria-hidden>{String(i + 1).padStart(2, '0')}</i>
            {title}
          </span>
          <span key={value} className="fit-value">
            {value}
          </span>
          <ChevronRight aria-hidden />
        </button>
      ))}
      <Diagram rows={rows} selected={hovered || selected} />
    </div>
  )
}
