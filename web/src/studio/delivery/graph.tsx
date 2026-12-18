import { CanvasFrame } from '../CanvasFrame'
import { useCallback, useMemo, useState } from 'react'
import {
  Background,
  Handle,
  MiniMap,
  Panel as Tools,
  Position,
  ReactFlow,
  ReactFlowProvider,
  useReactFlow,
  useViewport,
  type Node,
  type NodeProps,
  type BuiltInEdge,
  type XYPosition,
} from '@xyflow/react'
import {
  File,
  Flame,
  Layers,
  Workflow,
  Shuffle,
  Combine,
  Cable,
  ChartNoAxesColumnIncreasing,
  Cpu,
  Maximize,
  Minus,
  Plus,
  type LucideIcon,
} from 'lucide-react'
import { IconButton } from '../ui'
import type { Run } from '../trainer/types'
import { useMeasurements } from '../trainer/useMeasurements'
import { algorithms, type Plan } from './types'
import '@xyflow/react/dist/style.css'

export const glyphs: Record<string, LucideIcon> = {
  popular: Flame,
  content: Layers,
  itemcf: Workflow,
  mmr: Shuffle,
  merge: Combine,
  rank_lr: ChartNoAxesColumnIncreasing,
  hybrid: Combine,
  file: File,
  api: Cable,
}
export type GraphProps = {
  plan: Plan
  runs: Run[]
  selected: string
  pick: (id: string) => void
  onAdd: (id: string) => void
  project: string
}
type Unit = Node<
  { title: string; subtitle: string; icon: string; active: boolean; source: boolean; sink: boolean },
  'unit'
>
function Card({ data }: NodeProps<Unit>) {
  const Icon = glyphs[data.icon] || Cpu
  return (
    <div className={'dlv-unit ' + (data.active ? 'picked' : '')}>
      {!data.source && <Handle type="target" position={Position.Top} />}
      <Icon size={20} />
      <div>
        <strong title={data.title}>{data.title}</strong>
        <small title={data.subtitle}>{data.subtitle}</small>
      </div>
      {!data.sink && <Handle type="source" position={Position.Bottom} />}
    </div>
  )
}
const nodeTypes = { unit: Card }
export function graph(plan: Plan, runs: Run[], active: string, layout: Record<string, XYPosition>) {
  const nodes: Unit[] = [],
    edges: BuiltInEdge[] = []
  let layer = 0
  const add = (
    id: string,
    title: string,
    subtitle: string,
    icon: string,
    inputs: string[],
    index = 0,
    n = 1,
    sink = false,
  ) => {
    const point = layout[id]
    const position =
      point && Number.isFinite(point.x) && Number.isFinite(point.y)
        ? point
        : { x: (index - (n - 1) / 2) * 226, y: layer * 112 }
    nodes.push({
      id,
      type: 'unit',
      position,
      data: { title, subtitle, icon, active: active === id, source: inputs.length === 0, sink },
      ariaLabel: title + ' ' + subtitle,
    })
    inputs.forEach((source) =>
      edges.push({
        id: source + '_' + id,
        source,
        target: id,
        type: 'smoothstep',
        pathOptions: { offset: 12, borderRadius: 6 },
        style: {
          stroke: source === active || id === active ? 'var(--blue)' : 'var(--muted)',
          strokeWidth: 1.2,
        },
      }),
    )
  }
  let parents: string[] = []
  const routes = runs.length === 1 ? runs[0].params.routes || [] : []
  if (routes.length > 1) {
    routes.forEach((k, i) => add('part-' + k, algorithms[k], runs[0].version_name, k, [], i, routes.length))
    layer++
    add(
      'parts',
      '候选合并',
      '去重',
      'merge',
      routes.map((k) => 'part-' + k),
    )
    parents = ['parts']
    layer++
  }
  runs.forEach((run, i) =>
    add(
      run.id,
      run.name,
      algorithms[run.algorithm] + ' · ' + run.version_name,
      run.algorithm,
      parents,
      i,
      runs.length,
    ),
  )
  layer++
  parents = runs.map((r) => r.id)
  if (parents.length > 1) {
    add('merge', '候选合并', '倒数排名融合 · 去重', 'merge', parents)
    parents = ['merge']
    layer++
  }
  if (runs[0]?.task === 'recommendation') {
    add('mmr', plan.diversity > 0 ? 'MMR 重排' : '分组重排', 'Top ' + plan.top_k, 'mmr', parents)
    parents = ['mmr']
    layer++
  }
  add(
    'file',
    '文件输出',
    plan.format.toUpperCase() + ' · 批量写入',
    'file',
    parents,
    0,
    plan.online ? 2 : 1,
    true,
  )
  if (plan.online) add('api', 'API 服务', '按键查询 · SSE', 'api', parents, 1, 2, true)
  return { nodes, edges }
}
function Zoom() {
  const flow = useReactFlow()
  const { zoom } = useViewport()
  return (
    <Tools position="bottom-left">
      <div className="dlv-tools">
        <IconButton label="适应画布" onClick={() => flow.fitView({ padding: 0.12, maxZoom: 1.12 })}>
          <Maximize />
        </IconButton>
        <IconButton label="缩小" onClick={() => flow.zoomOut()}>
          <Minus />
        </IconButton>
        <span>{Math.round(zoom * 100)}%</span>
        <IconButton label="放大" onClick={() => flow.zoomIn()}>
          <Plus />
        </IconButton>
      </div>
    </Tools>
  )
}
function Editor({ plan, runs, selected, pick, onAdd, project }: GraphProps) {
  const key = 'rr.pub.layout.' + project
  const [layout, set] = useState<Record<string, XYPosition>>(() => {
    try {
      return JSON.parse(localStorage.getItem(key) || '{}') ?? {}
    } catch {
      return {}
    }
  })
  const { nodes, edges } = useMemo(() => graph(plan, runs, selected, layout), [plan, runs, selected, layout])
  const { measured, measure } = useMeasurements()
  const displayed = useMemo(
    () => nodes.map((node) => ({ ...node, measured: measured[node.id] })),
    [nodes, measured],
  )
  const position = useCallback((id: string, point: XYPosition) => set((old) => ({ ...old, [id]: point })), [])
  const flow = useReactFlow()
  return (
    <div
      className="dlv-graph"
      onDragOver={(e) => {
        e.preventDefault()
        e.dataTransfer.dropEffect = 'copy'
      }}
      onDrop={(e) => {
        e.preventDefault()
        const id = e.dataTransfer.getData('application/readyrec-version')
        if (!id) return
        const p = flow.screenToFlowPosition({ x: e.clientX, y: e.clientY })
        position(id, { x: p.x - 88, y: p.y - 32 })
        onAdd(id)
      }}
    >
      <ReactFlow<Unit>
        fitView
        fitViewOptions={viewportFit}
        minZoom={0.2}
        maxZoom={2}
        nodes={displayed}
        edges={edges}
        nodeTypes={nodeTypes}
        nodesConnectable={false}
        deleteKeyCode={null}
        edgesFocusable={false}
        onNodeClick={(_, n) => pick(n.id)}
        onNodesChange={(changes) => {
          measure(changes)
          for (const c of changes) {
            if (c.type === 'position' && c.position) position(c.id, c.position)
            if (c.type === 'select' && c.selected) pick(c.id)
          }
        }}
        onNodeDragStop={(_, node) => {
          try {
            localStorage.setItem(key, JSON.stringify({ ...layout, [node.id]: node.position }))
          } catch {
            /* Browser may disable local preferences. */
          }
        }}
      >
        <CanvasFrame options={viewportFit} />
        <Background color="var(--line)" gap={16} size={1} />
        <MiniMap
          position="bottom-right"
          nodeStrokeWidth={3}
          maskColor="rgba(222,226,235,.30)"
          nodeColor="transparent"
          nodeStrokeColor={(n) => (n.id === selected ? '#facc15' : '#ababab')}
          pannable
          zoomable
        />
        <Zoom />
      </ReactFlow>
    </div>
  )
}
export function Graph(props: GraphProps) {
  return (
    <ReactFlowProvider key={props.plan.run_ids.join(',') + props.plan.online}>
      <Editor {...props} />
    </ReactFlowProvider>
  )
}

const viewportFit = { padding: 0.12, maxZoom: 1.12 } as const
