import { useMeasurements } from './useMeasurements'
import { useRef, useState } from 'react'
import { Background, Controls, ReactFlow, type BuiltInEdge, type Node } from '@xyflow/react'
import { Box, ChevronDown, Database, Layers, Plus, Trash2, Unplug } from 'lucide-react'
import { CanvasFrame } from '../CanvasFrame'
import { Button } from '../ui'
import { algorithm } from './catalog'
import { before, editEdge, output, shortName, stages, title, type Stage, type Step } from './cascade'
import { isTorch } from './torch'

const fit = { padding: { x: '28px', top: '16px', bottom: '28px' }, maxZoom: 1.1 } as const
const sourceId = ':source',
  sinkId = ':sink'
type Props = {
  steps: Step[]
  feature: string
  selected?: Step
  busy: boolean
  inspect: (id: string) => void
  pick: (step: Step) => void
  add: (stage: Stage) => void
  drop: (model: string, step?: Step) => void
  change: (nodes: Step[], track?: boolean) => void
  remove: (step: Step) => void
  reset: () => void
  issue: (message: string) => void
}
export function CascadeCanvas({
  steps,
  feature,
  selected,
  busy,
  inspect,
  pick,
  add,
  drop,
  change,
  remove,
  reset,
  issue,
}: Props) {
  const { measured, measure } = useMeasurements()
  const [edgeId, highlight] = useState('')
  const dragging = useRef('')
  const last = output(steps)
  const nodes: Node[] = [],
    edges: BuiltInEdge[] = []
  const outline = (id: string, label: string, detail: string, x: number, y: number) => {
    const Icon = id === sourceId ? Database : Box
    nodes.push({
      id,
      measured: measured[id],
      position: { x, y },
      type: id === sourceId ? 'input' : 'output',
      ariaLabel: label + ' · ' + detail,
      draggable: false,
      connectable: false,
      selectable: false,
      className: 'fit-cap',
      data: {
        label: (
          <div className="fit-node">
            <Icon size={16} />
            <div>
              <strong>{label}</strong>
              <span title={detail}>{detail}</span>
            </div>
          </div>
        ),
      },
    })
  }
  const edge = (source: string, target: string, fixed = false) => {
    const id = source + '-' + target
    const focused = id === edgeId && !fixed
    const active = selected?.id === source || selected?.id === target
    edges.push({
      id,
      source,
      target,
      type: 'smoothstep',
      reconnectable: false,
      focusable: !fixed,
      selectable: false,
      pathOptions: { offset: 11, borderRadius: 8 },
      className: fixed ? 'fit-link-fixed' : 'fit-link',
      style: {
        stroke: focused ? 'var(--bad)' : active ? 'var(--blue)' : 'var(--muted)',
        strokeWidth: focused ? 2 : active ? 1.7 : 1.1,
        strokeDasharray: fixed ? '4 4' : undefined,
      },
    })
  }
  const starts = steps.filter((n) => n.stage === 'recall')
  const center = starts.length ? Math.round(starts.reduce((t, n) => t + n.x, 0) / starts.length) : 0
  outline(sourceId, '特征版本', feature, center, Math.min(...steps.map((n) => n.y), 92) - 92)
  if (last) {
    outline(
      sinkId,
      '审批后推理',
      'Top ' + last.limit + ' · 发布与 Hive',
      last.x,
      Math.max(...steps.map((n) => n.y)) + 108,
    )
    edge(last.id, sinkId, true)
  }
  for (const n of steps) {
    const alg = algorithm(n.config.algorithm)
    const Icon = alg.icon
    const gpu = isTorch(n.config.algorithm)
    const name = shortName(alg.key)
    const caption = title[n.stage] + ' · ' + name + ' · ' + n.id
    // The outer fixed ports show the shared snapshot and delivery. Only
    // inter-model wires can be edited, with the inspector as a keyboard path.
    nodes.push({
      id: n.id,
      measured: measured[n.id],
      position: { x: n.x, y: n.y },
      type: 'default',
      ariaLabel: caption,
      draggable: !busy,
      connectable: !busy,
      selectable: false,
      className: n === selected ? 'rr-fit-focused' : '',
      data: {
        label: (
          <div className="fit-step" data-step={n.id} title={n.config.name + ' · ' + n.config.version_name}>
            <div className="row">
              <small>
                {title[n.stage]} · {n.id}
              </small>
              <span className="spacer" />
              <small className={gpu ? 'flow-gpu' : ''}>{gpu ? 'GPU' : 'Spark'}</small>
              <button
                type="button"
                className="nodrag nopan flow-remove"
                title="移除节点"
                aria-label={'移除节点 · ' + caption}
                disabled={busy || steps.length <= 1}
                onClick={(e) => {
                  e.stopPropagation()
                  remove(n)
                }}
              >
                <Trash2 size={13} />
              </button>
            </div>
            <div className="row">
              <Icon size={16} />
              <strong>{name}</strong>
              <small>
                {last === n ? 'Top ' : '≤ '}
                {Number.isFinite(n.limit) ? n.limit : '—'}
              </small>
              <button
                type="button"
                className="nodrag nopan"
                aria-label={'选择模型 · ' + caption}
                title="选择节点模型"
                aria-haspopup="dialog"
                disabled={busy}
                onClick={(e) => {
                  e.stopPropagation()
                  pick(n)
                }}
              >
                <ChevronDown size={15} />
              </button>
            </div>
          </div>
        ),
      },
    })
    if (n.stage === 'recall') edge(sourceId, n.id, true)
    else n.inputs.forEach((id) => edge(id, n.id))
  }
  const wire = edges.find((e) => e.id === edgeId && e.className === 'fit-link')
  const shape = steps.map((n) => n.id + n.stage).join('-')
  return (
    <div
      className="fit-graph fit-cascade"
      onDragOver={(e) => {
        e.preventDefault()
        e.dataTransfer.dropEffect = 'copy'
      }}
      onDrop={(e) => {
        e.preventDefault()
        const key = e.dataTransfer.getData('application/readyrec-algorithm')
        if (!key || busy) return
        const target =
          e.target instanceof Element ? e.target.closest<HTMLElement>('[data-step]')?.dataset.step : undefined
        drop(
          key,
          steps.find((s) => s.id === target),
        )
      }}
    >
      <div className="fit-branches" role="group" aria-label="添加编排节点">
        {stages.map((stage) => (
          <Button
            key={stage}
            disabled={busy || steps.length >= 12}
            aria-label={'添加' + title[stage] + '节点'}
            onClick={() => add(stage)}
          >
            <Plus />
            {title[stage]}
          </Button>
        ))}
        <span className="spacer" />
        <Button disabled={busy} onClick={reset} title="自动排列节点">
          <Layers />
          整理画布
        </Button>
      </div>
      {wire && (
        <div className="row fit-wire">
          <small>
            {wire.source} → {wire.target}
          </small>
          <Button
            disabled={busy}
            onClick={() => {
              change(editEdge(steps, wire.source, wire.target, false))
              highlight('')
            }}
          >
            <Unplug />
            断开连线
          </Button>
          <Button onClick={() => highlight('')}>取消</Button>
        </div>
      )}
      <div className="fit-viewport">
        <ReactFlow
          key={shape}
          nodes={nodes}
          edges={edges}
          minZoom={0.2}
          maxZoom={1.8}
          fitView
          fitViewOptions={fit}
          nodesFocusable
          deleteKeyCode={null}
          nodesConnectable={!busy}
          zoomOnDoubleClick={false}
          onPaneClick={() => highlight('')}
          onEdgeClick={(_, e) => {
            if (e.className === 'fit-link') highlight(e.id)
          }}
          onConnect={({ source, target }) => {
            if (busy) return
            const src = steps.find((n) => n.id === source),
              dst = steps.find((n) => n.id === target)
            if (!src || !dst || !before(src.stage, dst.stage))
              return issue('只能连接到后续环节，请从召回、粗排或精排节点的下方端口开始。')
            if (dst.inputs.includes(src.id)) return issue('已连接这两个节点。')
            highlight('')
            change(editEdge(steps, src.id, dst.id, true))
          }}
          onNodesChange={(changes) => {
            measure(changes)
            if (busy) return
            for (const c of changes) {
              if (c.type !== 'position') continue
              const start = dragging.current !== c.id
              if (!c.dragging) dragging.current = ''
              const item = steps.find((n) => n.id === c.id)
              if (!c.position || !item) continue
              const x = Math.round(c.position.x),
                y = Math.round(c.position.y)
              if (x === item.x && y === item.y) continue
              if (c.dragging) dragging.current = c.id
              change(
                steps.map((n) => (n === item ? { ...n, x, y } : n)),
                start,
              )
            }
          }}
          onNodeClick={(_, n) => {
            highlight('')
            inspect(n.id === sinkId && last ? last.id : n.id === sourceId ? '' : n.id)
          }}
          onNodeDoubleClick={(_, n) => {
            const step = steps.find((s) => s.id === n.id)
            if (step && !busy) pick(step)
          }}
        >
          <CanvasFrame options={fit} />
          <Background color="var(--line)" gap={16} size={1.2} />
          <Controls showInteractive={false} />
        </ReactFlow>
      </div>
      <div className="fit-cascade-hint">
        <small>拖动端口连线，点线断开。双击节点换模型，拖至空白处添加。</small>
        <span className="spacer" />
        <small>{steps.length} / 12</small>
      </div>
    </div>
  )
}
