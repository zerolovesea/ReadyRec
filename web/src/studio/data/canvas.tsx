import { TableMark } from '../SourceMark'
import { CanvasFrame } from '../CanvasFrame'
import { useState } from 'react'
import {
  Background,
  ConnectionMode,
  Handle,
  Position,
  ReactFlow,
  useNodesState,
  useReactFlow,
  useViewport,
  type Node,
  type NodeProps,
  type Connection,
} from '@xyflow/react'

import { Clock, Ellipsis, Hash, Maximize, Minus, Plus, Type } from 'lucide-react'
import { IconButton } from '../ui'
import { remember, restore } from './common'
import type { Flow, Table, Snapshot } from './types'

type Port = { table: string; column: string }
type TableNode = Node<
  {
    table: Table
    base: boolean
    ports: string[]
    selected: string
    pending?: Port
    pick: (p: Port) => void
    inspect: () => void
  },
  'relation'
>
export function Kind({ column, type }: { column: string; type: string }) {
  const I = column === 'timestamp' || column.endsWith('_at') ? Clock : type === 'number' ? Hash : Type
  return <I size={14} />
}
function Relation({ data: { base, table, ports, selected, pending, pick, inspect } }: NodeProps<TableNode>) {
  return (
    <div className="ds-node">
      <div className="row ds-head">
        <TableMark table={table} />
        <b title={table.name}>{table.name}</b>
        <span className="spacer" />
        <IconButton className="nodrag" label={'查看 ' + table.name} onClick={inspect}>
          <Ellipsis />
        </IconButton>
      </div>
      {table.columns.map((col, i) => {
        const active = selected === col || (pending?.table === table.name && pending.column === col)
        return (
          <div
            className={'ds-column ' + (active ? 'chosen ' : '') + (ports.includes(col) ? 'linked' : '')}
            key={col}
          >
            <button
              className="nodrag row ds-column-btn"
              title={table.name + '.' + col}
              onClick={() => pick({ table: table.name, column: col })}
            >
              <Kind column={col} type={table.kinds[i]} />
              <span>{col}</span>
              <small>{table.kinds[i]}</small>
            </button>
            <Handle
              id={col}
              type={base ? 'target' : 'source'}
              position={base ? Position.Left : Position.Right}
              aria-label={'连接 ' + table.name + '.' + col}
            />
          </div>
        )
      })}
    </div>
  )
}
const types = { relation: Relation }
// Keep all ports above the floating zoom bar when the preview dock is open.
export const fit = { padding: { x: '20px', top: '16px', bottom: '56px' }, maxZoom: 1.1 } as const
export function Zoom() {
  const rf = useReactFlow()
  const { zoom } = useViewport()
  return (
    <div className="ds-zoom row">
      <IconButton label="适应画布" onClick={() => rf.fitView(fit)}>
        <Maximize />
      </IconButton>
      <IconButton label="缩小" onClick={() => rf.zoomOut()}>
        <Minus />
      </IconButton>
      <span>{Math.round(zoom * 100)}%</span>
      <IconButton label="放大" onClick={() => rf.zoomIn()}>
        <Plus />
      </IconButton>
    </div>
  )
}

type Props = {
  snap: Snapshot
  flow: Flow
  selection: number
  setSelection: (i: number) => void
  inspect: (name: string) => void
  link: (a: Port, b: Port) => void
}
export function RelationCanvas({ snap, flow, selection, setSelection, inspect, link }: Props) {
  const [pending, setPending] = useState<Port>()
  const [nodes, , onNodesChange] = useNodesState<TableNode>(initial(snap, flow))
  const selected = flow.joins[selection]
  function pick(port: Port) {
    if (!pending || pending.table === port.table) {
      setPending(pending?.column === port.column ? undefined : port)
      return
    }
    link(pending, port)
    setPending(undefined)
  }
  function connect(c: Connection) {
    if (c.sourceHandle && c.targetHandle)
      link({ table: c.source, column: c.sourceHandle }, { table: c.target, column: c.targetHandle })
    setPending(undefined)
  }
  const rendered = nodes.map((n) => {
    const name = n.id
    const data = {
      ...n.data,
      base: name === flow.base,
      pending,
      pick,
      inspect: () => inspect(name),
      selected: selected?.left === name ? selected.key : selected?.right === name ? selected.foreign : '',
      ports: flow.joins.flatMap((j) => (j.left === name ? [j.key] : j.right === name ? [j.foreign] : [])),
    }
    return { ...n, data }
  })
  const edges = flow.joins.map((j, i) => ({
    id: String(i),
    source: j.right,
    target: j.left,
    sourceHandle: j.foreign,
    targetHandle: j.key,
    type: 'smoothstep',
    style: {
      stroke: i === selection ? 'var(--blue)' : 'var(--muted)',
      strokeWidth: i === selection ? 2 : 1.5,
    },
    pathOptions: { borderRadius: 4 },
    ariaLabel: j.right + ' 关联 ' + j.left,
  }))
  return (
    <div
      className="ds-canvas"
      onKeyDown={(e) => {
        if (e.key === 'Escape') setPending(undefined)
      }}
    >
      <ReactFlow<TableNode>
        nodes={rendered}
        onNodesChange={onNodesChange}
        nodeTypes={types}
        edges={edges}
        onEdgeClick={(_, e) => setSelection(+e.id)}
        onConnect={connect}
        connectionMode={ConnectionMode.Loose}
        onNodeDragStop={(_, node) => remember('relation.' + snap.id + '.' + node.id, node.position)}
        onPaneClick={() => setPending(undefined)}
        deleteKeyCode={null}
        fitView
        fitViewOptions={fit}
        minZoom={0.25}
        maxZoom={2}
      >
        <CanvasFrame options={fit} />
        <Background gap={16} size={1} color="var(--line)" />
        <Zoom />
      </ReactFlow>
      {pending && (
        <button className="ds-tip" onClick={() => setPending(undefined)}>
          已选 {pending.table}.{pending.column} · 请选择另一张表的字段，或取消
        </button>
      )}
    </div>
  )
}
function initial(snap: Snapshot, flow: Flow): TableNode[] {
  let top = 0
  const dim = snap.tables.filter((t) => t.name !== flow.base)
  const total = dim.reduce((sum, t) => sum + t.columns.length * 29 + 80, 0)
  return snap.tables.map((t) => {
    const base = t.name === flow.base
    const position = restore(
      'relation.' + snap.id + '.' + t.name,
      base
        ? { x: dim.length ? 329 : 0, y: Math.max(0, (total - 80 - t.columns.length * 29) / 2) }
        : { x: 0, y: top },
    )
    if (!base) top += t.columns.length * 29 + 80
    return {
      id: t.name,
      type: 'relation',
      dragHandle: '.ds-head',
      position,
      data: { table: t, base, ports: [], selected: '', pick: () => {}, inspect: () => {} },
    }
  })
}
