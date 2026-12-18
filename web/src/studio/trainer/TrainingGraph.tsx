import { useMeasurements } from './useMeasurements'
import { architecture, isTorch } from './torch'
import { Structure, rowHeight } from './Structure'
import type { Layer, Parameter } from './architecture'
import { CanvasFrame } from '../CanvasFrame'
import { useMemo, useState, useEffect, useRef } from 'react'
import { Background, Controls, ReactFlow, type BuiltInEdge, type Node, type XYPosition } from '@xyflow/react'
import {
  Blend,
  Box,
  Database,
  Filter,
  ChartNoAxesCombined,
  ListOrdered,
  Layers,
  Check,
  ChevronDown,
  Plus,
  X,
  type LucideIcon,
} from 'lucide-react'
import type { FeatureVersion } from '../data/types'
import type { Config } from './types'
import { algorithm, routeKeys, branchChange, multiRoute } from './catalog'
import { Button } from '../ui'

export type Step = 'feature' | 'routes' | 'algorithm' | 'evaluate' | 'output'
type Props = {
  spark?: boolean
  config: Config
  feature: FeatureVersion
  rows: Layer[]
  prediction: boolean
  active: Step
  selected: string
  edit: (key: Parameter) => void
  project: string
  onStep: (step: Step) => void
  onChooseModel: (branch?: string) => void
  onDrop: (key: string) => void
  onRoutes: (routes: string[]) => void
  busy: boolean
}
type CanvasProps = Omit<Props, 'onDrop' | 'onRoutes'> & { remove: (key: string) => void; compact: boolean }
function graph({
  spark,
  compact,
  config,
  feature,
  rows,
  prediction,
  active,
  selected,
  edit,
  onChooseModel,
  busy,
  remove,
}: Omit<CanvasProps, 'project' | 'onStep'>) {
  const alg = algorithm(config.algorithm),
    p = config.params
  const layers = prediction ? [] : rows
  const nodes: Node[] = [],
    edges: BuiltInEdge[] = []
  let y = 0,
    inputs: string[] = []
  const add = (id: string, step: Step, x: number, Icon: LucideIcon, label: string, detail: string) => {
    const model = step === 'algorithm'
    const expanded = model && layers.length > 0
    const branch = step === 'routes' && routeKeys.includes(id)
    const width = expanded ? (compact ? 322 : 510) : branch && compact ? 98 : 184
    nodes.push({
      id,
      style: { width },
      position: { x: x - width / 2, y },
      className: (active === step ? 'rr-fit-focused ' : '') + (expanded ? 'rr-fit-structure' : ''),
      type: step === 'feature' ? 'input' : step === 'output' ? 'output' : 'default',
      deletable: false,
      draggable: true,
      ariaLabel: label,
      data: {
        step,
        label: (
          <>
            <div
              data-branch-key={branch ? id : undefined}
              className={'fit-node' + (branch || model ? ' fit-branch' : '')}
            >
              <Icon size={17} />
              <div>
                <strong>{label}</strong>
                {!expanded && <span>{detail}</span>}
              </div>
              {expanded && (
                <small title="点击各层可编辑对应参数">
                  {detail.startsWith('候选池') ? '模型结构' : detail}
                </small>
              )}
              {(model || branch) && (
                <button
                  className="nodrag nopan fit-change-model"
                  type="button"
                  title={model ? '选择节点模型' : '替换召回分支'}
                  aria-label={(model ? '选择节点模型 · ' : '替换召回分支 · ') + label}
                  aria-haspopup="dialog"
                  disabled={busy}
                  onDoubleClick={(e) => e.stopPropagation()}
                  onClick={(e) => {
                    e.stopPropagation()
                    onChooseModel(branch ? id : undefined)
                  }}
                >
                  <ChevronDown size={15} />
                </button>
              )}
              {branch && p.routes.length > 2 && (
                <button
                  className="nodrag nopan fit-remove"
                  type="button"
                  aria-label={'在节点移除' + label}
                  title={'移除' + label}
                  disabled={busy}
                  onDoubleClick={(event) => event.stopPropagation()}
                  onClick={(event) => {
                    event.stopPropagation()
                    remove(id)
                  }}
                >
                  <X size={15} />
                </button>
              )}
            </div>
            {expanded && <Structure rows={layers} selected={selected} edit={edit} busy={busy} />}
          </>
        ),
      },
    })
    for (const origin of inputs)
      edges.push({
        id: origin + '_' + id,
        source: origin,
        target: id,
        type: 'default',
        style: { stroke: 'color-mix(in srgb, var(--muted) 72%, var(--line))', strokeWidth: 1.1 },
      })
  }
  const step = (id: Step, Icon: LucideIcon, name: string, detail: string) => {
    add(id, id, 0, Icon, name, detail)
    inputs = [id]
    y += 87 + (id === 'algorithm' ? layers.length * rowHeight : 0)
  }
  const rec = alg.task === 'recommendation'
  step('feature', Database, feature.name, feature.rows.toLocaleString() + ' 行')
  if (isTorch(alg.key) && p.torch) {
    const m = architecture(alg.key)
    step('routes', Layers, 'Spark 特征处理', (feature.columns?.length || 0) + ' 列 · 数值投影')
    step(
      'algorithm',
      alg.icon,
      alg.name,
      prediction
        ? 'PyTorch · GPU 推理'
        : 'GPU · ' + p.epochs + ' 轮 · ' + { adamw: 'AdamW', adam: 'Adam', sgd: 'SGD' }[p.torch.optimizer],
    )
    if (!prediction)
      step(
        'evaluate',
        ChartNoAxesCombined,
        '验证与检查点',
        m.regression ? '损失 · RMSE · MAE' : m.secondary ? '主目标与次目标 AUC' : '损失 · AUC',
      )
    else if (rec)
      step(
        'evaluate',
        ListOrdered,
        '候选排序',
        'Top ' + p.top_k + (feature.recipe.group ? ' · 每类最多 ' + p.group_limit : ''),
      )
    step(
      'output',
      Box,
      prediction ? '输出契约' : config.name,
      prediction
        ? (rec ? '推荐名单' : m.regression ? '预测值' : '正类概率') + ' · Hive'
        : config.version_name,
    )
    return { nodes, edges }
  }
  if (p.selector) step('routes', Filter, algorithm(p.selector).name, '仅训练分区拟合')
  if (p.routes.length) {
    p.routes.forEach((route, i) => {
      const a = algorithm(route)
      add(
        route,
        'routes',
        (i - (p.routes.length - 1) / 2) * (compact ? 108 : 205),
        a.icon,
        a.name,
        '正向反馈',
      )
    })
    inputs = p.routes
    y += 87
    add(
      'merge',
      alg.key === 'hybrid' ? 'algorithm' : 'routes',
      0,
      Blend,
      '倒数排名融合',
      '候选池 · ' + p.pool,
    )
    inputs = ['merge']
    y += 87 + (alg.key === 'hybrid' ? layers.length * rowHeight : 0)
    if (alg.key === 'rank_lr' || alg.key === 'rank_fm' || alg.key === 'rank_mlp')
      step(
        'algorithm',
        alg.icon,
        alg.key === 'rank_lr' ? '逻辑回归精排' : alg.key === 'rank_mlp' ? 'DNN 精排' : 'FM 精排',
        p.hidden
          ? 'ReLU · ' + p.hidden.join(' → ')
          : spark
            ? (feature.columns?.length ?? 0) + ' 个版本特征'
            : '5 个时序特征',
      )
  } else
    step(
      'algorithm',
      alg.icon,
      alg.name,
      rec
        ? '候选池 · ' + p.pool
        : p.hidden
          ? 'ReLU · ' + p.hidden.join(' → ')
          : p.forest
            ? p.forest.trees + ' 棵树 · 深度 ' + p.forest.depth
            : p.epochs
              ? '最多 ' + p.epochs + ' 轮'
              : '训练分区',
    )
  const next = rec
    ? 'Top ' + p.top_k + (feature.recipe.group ? ' · 每类最多 ' + p.group_limit : ' · 不限分组')
    : alg.task === 'selection'
      ? '已选字段'
      : alg.task === 'classification'
        ? '正类概率'
        : alg.task === 'clustering'
          ? '簇编号'
          : alg.task === 'anomaly'
            ? '异常分 · 0 至 1'
            : '预测值'
  if (!prediction)
    step(
      'evaluate',
      ChartNoAxesCombined,
      alg.task === 'selection' ? '筛选报告' : '离线评估',
      rec
        ? '召回与覆盖'
        : alg.task === 'classification'
          ? 'AUC · F1 · LogLoss'
          : alg.task === 'regression'
            ? 'RMSE · MAE · R²'
            : alg.task === 'clustering'
              ? '轮廓系数 · 簇数'
              : alg.task === 'anomaly'
                ? '分位数 · 标记率'
                : '保留率',
    )
  else if (rec) step('evaluate', ListOrdered, '去重与分组限额', next)
  step('output', Box, prediction ? '输出契约' : config.name, prediction ? next : config.version_name)
  return { nodes, edges }
}

export function TrainingGraph({ onDrop, onRoutes, ...props }: Props) {
  const { config, feature, busy } = props
  const routes = config.params.routes
  const multi = multiRoute(config.algorithm)
  const network = isTorch(config.algorithm) ? architecture(config.algorithm) : undefined
  const controls = useRef<HTMLDivElement>(null)
  const host = useRef<HTMLDivElement>(null)
  const [compact, setCompact] = useState(() => window.innerWidth < 510)
  useEffect(() => {
    if (!host.current || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(
      ([entry]) => entry.contentRect.width && setCompact(entry.contentRect.width < 560),
    )
    observer.observe(host.current)
    return () => observer.disconnect()
  }, [])
  const [message, explain] = useState<{ scope: string; text: string }>()
  const scope = feature.id + '_' + routes.join('_')
  function edit(key: string, add: boolean) {
    if (busy) return
    const result = branchChange(feature, routes, key, add)
    if (!result.routes) {
      explain({ scope, text: result.reason })
      return
    }
    explain(undefined)
    onRoutes(result.routes)
  }
  const remove = (key: string) => {
    // The removed node unmounts. Return keyboard focus to its persistent branch control.
    controls.current
      ?.querySelector<HTMLButtonElement>('[data-route="' + key + '"]')
      ?.focus({ preventScroll: true })
    edit(key, false)
  }
  return (
    <div
      ref={host}
      className={compact ? 'fit-graph fit-compact' : 'fit-graph'}
      onDragOver={(event) => {
        event.preventDefault()
        event.dataTransfer.dropEffect = 'copy'
      }}
      onDrop={(event) => {
        event.preventDefault()
        const key = event.dataTransfer.getData('application/readyrec-algorithm')
        if (!key || busy) return
        const branch =
          event.target instanceof Element
            ? event.target.closest<HTMLElement>('[data-branch-key]')?.dataset.branchKey
            : undefined
        if (multi && branch && routes.includes(branch)) {
          if (branch === key) return
          if (!routeKeys.includes(key)) {
            explain({
              scope,
              text: '此分支仅支持热门、内容或 ItemCF 召回。若要更换完整方案，请将模型拖到画布空白处。',
            })
            return
          }
          const result = branchChange(
            feature,
            routes.filter((k) => k !== branch),
            key,
            true,
          )
          if (!result.routes) explain({ scope, text: result.reason })
          else {
            explain(undefined)
            onRoutes(routes.map((k) => (k === branch ? key : k)))
          }
        } else if (multi && routeKeys.includes(key)) edit(key, true)
        else if (key !== config.algorithm) onDrop(key)
      }}
    >
      {network?.recommendation && (
        <div className="fit-branches">
          <small>
            {network.group === 'generative'
              ? '分组码 → 组内物品 · 目录约束'
              : network.group === 'llm'
                ? 'SmolLM2-135M · 冻结骨干'
                : network.retrieval
                  ? '全目录召回'
                  : feature.recipe.group
                    ? '内置候选 · 热门 + 内容'
                    : '内置候选 · 热门'}
          </small>
          <small>候选池 {config.params.pool}</small>
          <small>Top {config.params.top_k}</small>
        </div>
      )}
      {multi && (
        <>
          <div className="fit-branches" ref={controls} role="group" aria-label="画布召回分支">
            <small>召回路径 · {routes.length}/3</small>
            {routeKeys.map((key) => {
              const selected = routes.includes(key)
              const label = algorithm(key).name
              const reason = branchChange(feature, routes, key, !selected).reason
              const action = (selected ? '移除' : '添加') + label + '分支'
              return (
                <Button
                  key={key}
                  data-route={key}
                  disabled={busy}
                  aria-pressed={selected}
                  aria-label={action}
                  aria-disabled={!!reason || busy}
                  title={reason || action}
                  onClick={() => edit(key, !selected)}
                >
                  {selected && reason ? <Check /> : <Plus className="fit-branch-mark" />}
                  {key === 'itemcf' ? 'ItemCF' : key === 'content' ? '内容' : '热门'}
                </Button>
              )
            })}
          </div>
          <div className={'fit-branch-info' + (message?.scope === scope ? ' note' : '')} role="status">
            {message?.scope === scope
              ? message.text
              : '已接入 ' + routes.map((k) => algorithm(k).name).join('、')}
          </div>
        </>
      )}
      <Canvas
        compact={compact}
        key={[routes.join('-'), config.params.hidden?.length, compact].join('/')}
        {...props}
        remove={remove}
      />
    </div>
  )
}
const viewportFit = { padding: { x: '15px', top: '16px', bottom: '26px' }, maxZoom: 1.2 } as const
function Canvas({
  spark,
  compact,
  config,
  feature,
  rows,
  project,
  prediction,
  active,
  selected,
  edit,
  onStep,
  onChooseModel,
  busy,
  remove,
}: CanvasProps) {
  const model = useMemo(
    () =>
      graph({
        spark,
        compact,
        config,
        feature,
        rows,
        prediction,
        active,
        selected,
        edit,
        onChooseModel,
        busy,
        remove,
      }),
    [spark, compact, config, feature, rows, prediction, active, selected, edit, onChooseModel, busy, remove],
  )
  function activate(node: Node) {
    if (node.data.step === 'algorithm') onChooseModel()
    else if (routeKeys.includes(node.id)) onChooseModel(node.id)
    else onStep(node.data.step as Step)
  }
  const shape =
    model.nodes.map((n) => n.id).join('-') +
    '/' +
    model.nodes.at(-1)?.position.y +
    (compact ? '-compact' : '')
  const storageKey = 'readyrec.model-layout.' + project + '.' + shape
  const [offsets, setOffsets] = useState<Record<string, XYPosition>>(() => {
    try {
      return JSON.parse(localStorage.getItem(storageKey) || '{}')
    } catch {
      return {}
    }
  })
  useEffect(() => {
    const timer = setTimeout(() => {
      try {
        localStorage.setItem(storageKey, JSON.stringify(offsets))
      } catch {
        /* Layout is optional. */
      }
    }, 250)
    return () => clearTimeout(timer)
  }, [storageKey, offsets])
  const { measured, measure } = useMeasurements()
  const nodes = useMemo(
    () => model.nodes.map((n) => ({ ...n, measured: measured[n.id], position: offsets[n.id] || n.position })),
    [model.nodes, measured, offsets],
  )
  return (
    <div className="fit-viewport">
      <ReactFlow
        key={shape}
        nodes={nodes}
        edges={model.edges}
        fitView
        fitViewOptions={viewportFit}
        minZoom={0.25}
        maxZoom={1.75}
        nodesConnectable={false}
        nodesFocusable
        deleteKeyCode={null}
        onNodesChange={(changes) => {
          measure(changes)
          for (const change of changes)
            if (change.type === 'position' && change.position) {
              const pos = change.position
              setOffsets((old) => ({ ...old, [change.id]: pos }))
            }
        }}
        onNodeClick={(_, node) => activate(node)}
        onNodeDoubleClick={(_, node) => activate(node)}
      >
        <CanvasFrame options={viewportFit} />
        <Background color="var(--line)" gap={16} size={1.2} />
        <Controls showInteractive={false} />
      </ReactFlow>
    </div>
  )
}
