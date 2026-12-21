import { useState } from 'react'
import { Background, Position, ReactFlow, type BuiltInEdge, type Node, type XYPosition } from '@xyflow/react'
import { Boxes, Database, type LucideIcon } from 'lucide-react'
import { CanvasFrame } from '../CanvasFrame'
import { Zoom, fit } from './canvas'
import { remember, restore } from './common'
import { ops, isWindow } from './featureRecipe'
import type { Recipe, Operator } from './types'

export function FeatureGraph({
  recipe,
  active,
  focus,
  project,
  version,
  base,
  add,
}: {
  recipe: Recipe
  active: number
  focus: (n: number) => void
  project: string
  version?: string
  base: string
  add: (op: Operator) => void
}) {
  const key = project + '.' + recipe.snapshot_id + '.features' + (version ? '.' + version : '')
  const [layout, setLayout] = useState<Record<string, XYPosition>>(() => restore(key, {}))
  const nodes: Node[] = [],
    edges: BuiltInEdge[] = []
  const mid = Math.max(0, recipe.nodes.length - 1) * 47
  const make = (
    id: string,
    idx: number,
    x: number,
    y: number,
    title: string,
    detail: string,
    Icon: LucideIcon,
    type: string,
  ) => {
    nodes.push({
      id,
      position: layout[id] ?? { x, y },
      type,
      ariaLabel: title,
      sourcePosition: Position.Right,
      targetPosition: Position.Left,
      className: 'ds-op ' + (active === idx ? 'focused' : ''),
      data: {
        idx,
        label: (
          <button
            type="button"
            title={title}
            aria-pressed={active === idx}
            className="row"
            onClick={() => focus(idx)}
          >
            <Icon size={17} />
            <span>
              <b>{title}</b>
              <small>{detail}</small>
            </span>
            {idx >= 0 && <i aria-hidden="true">{String(idx + 1).padStart(2, '0')}</i>}
          </button>
        ),
      },
    })
  }
  make('source', -1, 0, mid, base, '标签与样本', Database, 'input')
  const depths: number[] = []
  recipe.nodes.forEach((n, i) => {
    const sourceId = (computed: boolean | undefined, column: string) => {
      if (!computed) return 'source'
      const index = recipe.nodes.slice(0, i).findIndex((prior) => prior.name === column)
      return index < 0 ? '' : 'node' + index
    }
    const parents = new Set([n.op === 'count' ? 'source' : sourceId(n.from_feature, n.column)])
    if (n.op === 'cross' || (n.op === 'sql' && n.other)) parents.add(sourceId(n.other_feature, n.other))
    parents.delete('')
    depths[i] = 1 + Math.max(0, ...[...parents].map((id) => (id === 'source' ? 0 : depths[+id.slice(4)])))
    const [name, I] = ops[n.op]
    const id = 'node' + i
    make(
      id,
      i,
      232 * depths[i],
      i * 94,
      n.name || '未命名',
      name + (isWindow(n.op) ? ' · ' + n.days + ' 天' : ''),
      I,
      'default',
    )
    for (const [source, target] of [...[...parents].map((p) => [p, id]), [id, 'result']]) {
      edges.push({
        id: source + target,
        source,
        target,
        type: 'default',
        className: i === active ? 'fx-path' : '',
        style: {
          stroke: i === active ? 'var(--blue)' : 'color-mix(in srgb, var(--muted) 55%, transparent)',
          strokeWidth: i === active ? 1.6 : 1.2,
        },
      })
    }
  })
  make(
    'result',
    -2,
    232 * (1 + Math.max(1, ...depths)),
    mid,
    '特征矩阵',
    recipe.nodes.length + ' 个输出',
    Boxes,
    'output',
  )
  return (
    <div
      className="ds-canvas"
      onDragOver={(e) => {
        e.preventDefault()
        e.dataTransfer.dropEffect = 'copy'
      }}
      onDrop={(e) => {
        e.preventDefault()
        const op = e.dataTransfer.getData('application/readyrec-feature') as Operator
        if (Object.hasOwn(ops, op)) add(op)
      }}
    >
      <ReactFlow
        key={depths.join('-')}
        nodes={nodes}
        edges={edges}
        fitView
        fitViewOptions={fit}
        minZoom={0.2}
        maxZoom={2}
        nodesConnectable={false}
        deleteKeyCode={null}
        onNodeClick={(_, n) => focus(n.data.idx as number)}
        onNodesChange={(changes) => {
          for (const change of changes)
            if (change.type === 'position' && change.position) {
              const pos = change.position
              setLayout((old) => ({ ...old, [change.id]: pos }))
            }
        }}
        onNodeDragStop={(_, n) => remember(key, { ...layout, [n.id]: n.position })}
      >
        <CanvasFrame options={fit} />
        <Background gap={16} size={1} color="var(--line)" />
        <Zoom />
      </ReactFlow>
    </div>
  )
}
