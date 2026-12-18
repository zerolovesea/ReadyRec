import type { components } from '../spark/contracts'
import type { FeatureVersion } from '../data/types'
import { initial, proposal, sparkConfig, sparkReason, type Resources } from '../spark/model'
import { algorithm, requirements } from './catalog'
import { modelGroups } from './ModelLibrary'
import { architecture, isTorch, sceneOnlyAtOutput } from './torch'

export type Stage = components['schemas']['CascadeNode']['stage']
export type Step = components['schemas']['CascadeNode']
export type Flow = {
  name: string
  version_name: string
  feature_version: string
  nodes: Step[]
  publicRows?: number
}
export type Transfer = { id?: string; flow: Flow; pickBranch?: boolean }
export const stages: Stage[] = ['recall', 'coarse', 'rank', 'rerank']
export const title: Record<Stage, string> = { recall: '召回', coarse: '粗排', rank: '精排', rerank: '重排' }
export const defaultModel: Record<Stage, string> = {
  recall: 'popular',
  coarse: 'rank_lr',
  rank: 'torch_wukong',
  rerank: 'rank_fm',
}
// In an editable graph the stage comes from the node, not the catalog entry.
export const shortName = (key: string) =>
  algorithm(key)
    .name.replace(/^多路 \+ /, '')
    .replace(/ 精排$|召回$/, '')
export const scope = modelGroups
  .map((group) => ({
    ...group,
    title: group.key === 'ranking' ? '推荐 · 排序' : group.title,
    items: group.items
      .filter((item) => item.task === 'recommendation' && item.key !== 'hybrid')
      .map((item) => ({ ...item, name: shortName(item.key) })),
  }))
  .filter((g) => g.items.length)
export const gpuCount = (nodes: Step[]) => nodes.filter((n) => isTorch(n.config.algorithm)).length
export const inputRows = (flow: Flow, feature: FeatureVersion) =>
  feature.hive ? feature.rows : gpuCount(flow.nodes) ? 100000 : (flow.publicRows ?? 100000)
export const before = (a: Stage, b: Stage) => stages.indexOf(a) < stages.indexOf(b)
export function allowed(key: string, feature: FeatureVersion) {
  if (!scope.some((g) => g.items.some((a) => a.key === key))) return '请选择支持名单输出的推荐模型。'
  if (key.startsWith('rank_') && !feature.columns.length) return '排序模型需要数值特征。'
  return requirements(key, feature)
}
export function makeNode(feature: FeatureVersion, stage: Stage, key: string, nodes: Step[]): Step {
  let i = 1
  while (nodes.some((n) => n.id === 'n' + i)) i++
  const config = proposal(sparkConfig(feature, [], key), initial).config
  const p = config.params
  config.name = title[stage] + ' · ' + shortName(key)
  while (nodes.some((n) => n.config.name === config.name && n.config.version_name === config.version_name))
    config.version_name = 'v' + (Number(config.version_name.slice(1)) + 1)
  if (p.epochs) p.epochs = 4
  if (p.torch) p.torch.batch_size = 256
  p.pool = Math.min(p.pool, stage === 'recall' ? 50 : 30)
  p.top_k = 10
  p.group_limit = 5
  return {
    id: 'n' + i,
    stage,
    weight: 1,
    diversity: 0,
    limit: { recall: 30, coarse: 24, rank: 16, rerank: 10 }[stage],
    x: 0,
    y: 0,
    config,
    inputs: [],
    executors: 2,
    cores: 1,
    memory_mb: 2048,
  }
}
export function replaceModel(n: Step, key: string, feature: FeatureVersion) {
  if (key === n.config.algorithm) return n
  const { config } = makeNode(feature, n.stage, key, [])
  if (n.config.name !== title[n.stage] + ' · ' + shortName(n.config.algorithm)) config.name = n.config.name
  config.version_name = n.config.version_name
  config.params.timeout = n.config.params.timeout
  config.params.top_k = n.config.params.top_k
  config.params.group_limit = n.config.params.group_limit
  const cap = key === 'popular' ? 30 : key === 'content' ? 50 : 100
  config.params.pool = Math.min(cap, n.config.params.pool)
  return { ...n, config, limit: Math.min(n.limit, config.params.pool) }
}
export function bindFeature(nodes: Step[], feature: FeatureVersion) {
  return nodes.map((n) => {
    const p = n.config.params
    const params = { ...p }
    if (p.torch) params.torch = { ...p.torch, secondary_version: '', scene_index: -1 }
    if (!feature.recipe.group && p.routes.includes('content')) params.routes = ['popular', 'itemcf']
    return {
      ...n,
      diversity: feature.recipe.group ? n.diversity : 0,
      config: { ...n.config, feature_version: feature.id, params },
    }
  })
}
export function output(nodes: Step[]) {
  const parents = new Set(nodes.flatMap((n) => n.inputs))
  const leaves = nodes.filter((n) => !parents.has(n.id))
  return leaves.length === 1 ? leaves[0] : undefined
}
export function layout(nodes: Step[]) {
  const columns = stages.map((stage) => nodes.filter((n) => n.stage === stage)).filter((col) => col.length)
  const width = Math.max(1, ...columns.map((c) => c.length))
  return columns.flatMap((col, row) =>
    col.map((n, i) => ({ ...n, x: Math.round((i + (width - col.length) / 2) * 224), y: row * 108 + 92 })),
  )
}
function relayout(previous: Step[], next: Step[]) {
  // Make space for the new rows and columns without erasing manual offsets.
  const previousGrid = layout(previous)
  return layout(next).map((n) => {
    const original = previous.find((p) => p.id === n.id)
    const grid = previousGrid.find((p) => p.id === n.id)
    if (!original || !grid) return n
    return { ...n, x: n.x + original.x - grid.x, y: n.y + original.y - grid.y }
  })
}
// Reconcile the one output contract after topology changes. Keep intermediate
// limits independent of the Top K used to evaluate each node in isolation.
export function reconcile(nodes: Step[]) {
  const end = output(nodes)
  if (!end) return nodes
  return nodes.map((n) => (n === end ? { ...n, limit: n.config.params.top_k } : { ...n, diversity: 0 }))
}
export function template(feature: FeatureVersion, mixed: boolean): Step[] {
  const nodes: Step[] = []
  for (const [stage, key] of [
    ['recall', 'popular'],
    ['recall', mixed ? 'torch_two_tower' : feature.recipe.group ? 'content' : 'itemcf'],
    ['coarse', 'rank_lr'],
    ['rank', mixed ? defaultModel.rank : 'rank_mlp'],
    ['rerank', 'rank_fm'],
  ] as const) {
    const step = makeNode(feature, stage, key, nodes)
    step.inputs = nodes.filter((n) => stages.indexOf(n.stage) === stages.indexOf(stage) - 1).map((n) => n.id)
    if (stage === 'rerank' && feature.recipe.group) step.diversity = 0.15
    nodes.push(step)
  }
  return layout(nodes)
}
// Carry the active GPU model into its matching stage, keeping its label
// bindings, optimizer, resource budget and feature version together.
export function fromTorch(feature: FeatureVersion, config: Step['config'], resources: Resources): Transfer {
  const nodes = template(feature, true)
  const stage = compatibleStage(config.algorithm)
  const target = nodes.find((n) => n.stage === stage && (stage !== 'recall' || isTorch(n.config.algorithm)))!
  const { executors, cores, memory_mb } = resources
  const custom = config.name !== algorithm(config.algorithm).name
  const name = custom ? config.name : title[stage] + ' · ' + shortName(config.algorithm)
  const limit = target === output(nodes) ? config.params.top_k : Math.min(target.limit, config.params.pool)
  const node = { ...target, config: { ...config, name }, limit, executors, cores, memory_mb }
  return {
    id: node.id,
    flow: {
      name: custom ? config.name : '多路推荐',
      feature_version: feature.id,
      version_name: config.version_name,
      publicRows: feature.hive ? undefined : resources.rows,
      nodes: nodes.map((n) => (n === target ? node : n)),
    },
  }
}
// Keep the ranker and its offline evaluation routes intact when the user
// promotes a single-model pipeline to independently trainable branches.
export function fromBranches(
  feature: FeatureVersion,
  config: Step['config'],
  resources: Resources,
  branch: string,
): Transfer {
  const { executors, cores, memory_mb } = resources
  const budget = { executors, cores, memory_mb }
  const nodes: Step[] = []
  for (const key of config.params.routes) {
    const n = makeNode(feature, 'recall', key, nodes)
    nodes.push({ ...n, ...budget, limit: Math.min(config.params.pool, n.config.params.pool) })
  }
  const rank = makeNode(feature, 'rank', config.algorithm, nodes)
  const custom = config.name !== algorithm(config.algorithm).name
  rank.config = { ...config, name: custom ? config.name : rank.config.name }
  rank.inputs = nodes.map((n) => n.id)
  rank.limit = config.params.top_k
  const id = nodes.find((n) => n.config.algorithm === branch)?.id
  nodes.push({ ...rank, ...budget })
  return {
    id,
    pickBranch: true,
    flow: {
      name: custom ? config.name : '多路推荐',
      publicRows: feature.hive ? undefined : resources.rows,
      version_name: config.version_name,
      feature_version: feature.id,
      nodes: layout(nodes),
    },
  }
}
export function insert(nodes: Step[], step: Step) {
  const index = stages.indexOf(step.stage)
  const occupied = stages.filter((s) => nodes.some((n) => n.stage === s))
  const prev = occupied.filter((s) => stages.indexOf(s) < index).at(-1)
  const next = occupied.find((s) => stages.indexOf(s) > index)
  const inputs = nodes.filter((n) => n.stage === prev).map((n) => n.id)
  const parallel = occupied.includes(step.stage)
  return relayout(
    nodes,
    reconcile([
      ...nodes.map((n) => {
        if (n.stage !== next) return n
        const keep = parallel ? n.inputs : n.inputs.filter((id) => !inputs.includes(id))
        return { ...n, inputs: [...keep, step.id] }
      }),
      { ...step, inputs },
    ]),
  )
}
export function remove(nodes: Step[], step: Step) {
  return relayout(
    nodes,
    reconcile(
      nodes
        .filter((n) => n !== step)
        .map((n) => {
          if (!n.inputs.includes(step.id)) return n
          return {
            ...n,
            inputs: [...new Set(n.inputs.flatMap((id) => (id === step.id ? step.inputs : [id])))],
          }
        }),
    ),
  )
}
export function changeStage(nodes: Step[], step: Step, stage: Stage) {
  if (stage === step.stage) return nodes
  const config = { ...step.config }
  const suffix = ' · ' + shortName(config.algorithm)
  if (config.name === title[step.stage] + suffix) config.name = title[stage] + suffix
  return insert(remove(nodes, step), { ...step, config, stage })
}
export function editEdge(nodes: Step[], from: string, to: string, add: boolean) {
  const src = nodes.find((n) => n.id === from),
    dst = nodes.find((n) => n.id === to)
  if (!src || !dst || !before(src.stage, dst.stage) || dst.inputs.includes(from) === add) return nodes
  return reconcile(
    nodes.map((n) =>
      n === dst ? { ...n, inputs: add ? [...n.inputs, from] : n.inputs.filter((id) => id !== from) } : n,
    ),
  )
}
// A numeric field can be cleared and its inspector unmounted before submit.
// JSON would turn NaN into null, silently changing some training parameters.
function missingNumber(value: unknown): boolean {
  if (typeof value === 'number') return !Number.isFinite(value)
  return !!value && typeof value === 'object' && Object.values(value).some(missingNumber)
}
export function validateFlow(flow: Flow, feature: FeatureVersion) {
  const { nodes } = flow
  if (!flow.name.trim() || !flow.version_name.trim()) return '请填写编排名称和版本名。'
  if (flow.feature_version !== feature.id) return '找不到编排绑定的特征版本。'
  if (nodes.length < 2 || nodes.length > 12) return '编排需要 2 至 12 个模型节点。'
  if (new Set(nodes.map((n) => n.id)).size !== nodes.length) return '节点编号重复。'
  if (!nodes.some((n) => n.stage === 'recall')) return '请添加至少一个召回节点。'
  const end = output(nodes)
  const versions = new Set<string>()
  for (const n of nodes) {
    const c = n.config
    const error = (msg: string) => n.id + ' · ' + (c.name || title[n.stage]) + '，' + msg
    if (!c.name.trim() || !c.version_name.trim()) return error('请填写节点名称和版本。')
    const key = JSON.stringify([c.name.trim(), c.version_name.trim()])
    if (versions.has(key)) return error('节点名称和版本组合重复。')
    versions.add(key)
    if (missingNumber(c.params)) return error('存在未填写的参数，请检查模型设置。')
    const { top_k, group_limit, pool } = c.params
    if (![top_k, group_limit].every((v) => Number.isInteger(v) && v >= 1 && v <= 20))
      return error('Top K 与每类上限应为 1–20。')
    const maxPool = c.algorithm === 'popular' ? 30 : c.algorithm === 'content' ? 50 : 100
    if (!Number.isInteger(pool) || pool < top_k || pool > maxPool)
      return error('候选池应不小于 Top K 且不大于 ' + maxPool + '。')
    if (n.stage !== 'recall' && !n.inputs.length) return error('请连接上游节点。')
    if (sceneOnlyAtOutput(c.algorithm) && n !== end) return error('多场景模型仅限最终节点。')
    if (
      new Set(n.inputs).size !== n.inputs.length ||
      n.inputs.some((id) => !nodes.some((s) => s.id === id && before(s.stage, n.stage)))
    )
      return error('请检查上游节点与环节顺序。')
    const why = allowed(c.algorithm, feature) || sparkReason(c, feature)
    if (why) return error(why)
    if (!Number.isInteger(n.limit) || n.limit < 1 || n.limit > c.params.pool || n.limit > 100)
      return error('输出上限不能超过候选池。')
    if (!Number.isFinite(n.weight) || n.weight < 0.01 || n.weight > 100)
      return error('融合权重应为 0.01–100。')
    if (!Number.isFinite(n.diversity) || n.diversity < 0 || n.diversity > 1)
      return error('多样性系数应为 0–1。')
    if (n.diversity && end && n !== end) return error('仅最终节点可配置多样性。')
  }
  if (!end) return '请将所有分支接入同一个最终节点。'
  if (end.limit !== end.config.params.top_k) return '最终节点限额须等于 Top K。'
  return ''
}
export function build(flow: Flow, feature: FeatureVersion): components['schemas']['Proposal'] {
  const why = validateFlow(flow, feature)
  const last = output(flow.nodes)
  if (why || !last) throw Error(why || '请确认输出节点。')
  const resources: Resources = {
    executors: last.executors,
    cores: last.cores,
    memory_mb: last.memory_mb,
    rows: inputRows(flow, feature),
  }
  const config = { ...last.config, name: flow.name.trim(), version_name: flow.version_name.trim() }
  const nodes = flow.nodes.map((n) => ({
    ...n,
    config: { ...n.config, name: n.config.name.trim(), version_name: n.config.version_name.trim() },
  }))
  return { ...resources, config, cascade: { nodes } }
}
export function compatibleStage(key: string): Stage {
  if (sceneOnlyAtOutput(key)) return 'rerank'
  if (isTorch(key)) return architecture(key).retrieval ? 'recall' : 'rank'
  return key.startsWith('rank_') ? 'rank' : 'recall'
}
