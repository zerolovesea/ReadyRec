import { isTorch, torchKeys, torchReason } from '../trainer/torch'
import type { components } from './contracts'
import type { FeatureVersion } from '../data/types'
import type { Config, Run } from '../trainer/types'
import { algorithm, newConfig, requirements } from '../trainer/catalog'

type Schema = components['schemas']
export type Plan = Schema['Plan']
export type SparkDraft = Schema['SparkDraft']
export const draftRoute = (id: string) => 'graph-draft-' + id
export type Resources = Schema['Resources']
export type Job = Schema['Job']
export type Graph = Schema['Graph']
export type Target = Schema['Target']
export type Action = Schema['Action']
export type Change = Schema['Change']
// A saved draft doesn't contain device attestations yet. Derive the engine
// from every node so a CPU final ranker never masks upstream GPU models.
export const usesGPU = (p: Schema['Proposal']) =>
  p.cascade ? p.cascade.nodes.some((n) => isTorch(n.config.algorithm)) : isTorch(p.config.algorithm)
export const modelLabel = (p: Schema['Proposal']) =>
  p.cascade ? '混合编排 · ' + p.cascade.nodes.length + ' 个节点' : algorithm(p.config.algorithm).name
export function modelSearch(p: Plan) {
  const entries = p.cascade?.nodes.map((n) => n.config) ?? [p.config]
  return [
    modelLabel(p),
    usesGPU(p) ? 'PyTorch GPU' : 'Spark CPU',
    p.gpu?.device,
    ...Object.values(p.node_gpus ?? {}).map((g) => g.device),
    ...entries.flatMap((c) => [c.name, c.version_name, c.algorithm, algorithm(c.algorithm).name]),
  ].join(' ')
}
export const root = '/spark/graph'
export const runPath = (id: string) => root + '/runs/' + encodeURIComponent(id)
export const route = (id: string) => 'graph-' + id
export const initial: Resources = { rows: 1000000, executors: 2, cores: 1, memory_mb: 2048 }
export const supported: Schema['Config']['algorithm'][] = [
  'popular',
  'content',
  'itemcf',
  'hybrid',
  'rank_lr',
  'logistic',
  'linear',
  'mlp',
  'rank_mlp',
  'fm',
  'rank_fm',
  'kmeans',
  'forest_classifier',
  'forest_regressor',
  'isolation_forest',
  'variance',
  'correlation',
  ...torchKeys,
]
export const isSelection = (key?: string) => key === 'variance' || key === 'correlation'
export const stateText = (key: string | undefined, state: Job['state']) =>
  state === 'trained' && isSelection(key) ? '筛选完成' : status[state]
export const time = (stamp: string) =>
  stamp ? new Date(stamp).toLocaleString('zh-CN', { hour12: false }) : '—'
export const quantity = (n?: number) =>
  typeof n === 'number' && Number.isFinite(n) ? n.toLocaleString('zh-CN', { maximumFractionDigits: 6 }) : '—'
export const status: Record<Job['state'], string> = {
  training: '训练中',
  trained: '等待审批',
  approved: '已批准',
  predicting: '推理中',
  predicted: '等待发布',
  published: '已发布',
  writing: '正在写入 Hive',
  delivered: '已交付',
  checking: '正在回查',
  unknown: '结果待核实',
  rejected: '已驳回',
  failed: '失败',
  cancelled: '已取消',
  benchmarking: '容量验收中',
  benchmarked: '容量验收完成',
}
export function isBenchmark(job: Job) {
  return (
    job.phase === 'benchmark' ||
    job.state === 'benchmarking' ||
    job.state === 'benchmarked' ||
    !!job.benchmarks?.length
  )
}
export function active(job: Job) {
  return ['training', 'predicting', 'writing', 'checking', 'benchmarking'].includes(job.state)
}
export function sparkConfig(feature: FeatureVersion, runs: Run[], mode?: string) {
  const key =
    mode ??
    (feature.recommendation
      ? 'rank_lr'
      : feature.label_kind === 'regression'
        ? 'linear'
        : feature.label_kind === 'none'
          ? 'kmeans'
          : 'logistic')
  const cfg = newConfig(feature, runs, key)
  cfg.params.timeout = 900
  if (cfg.params.forest) cfg.params.forest.trees = 20
  if (cfg.params.epochs) cfg.params.epochs = 10
  if (cfg.params.routes.length) {
    cfg.params.routes = ['popular', feature.recipe.group ? 'content' : 'itemcf']
    cfg.params.pool = 30
  }
  return cfg
}
export function sparkReason(config: Config, feature: FeatureVersion) {
  const key = config.algorithm
  if (!supported.some((a) => a === key)) return '该算法仅供本机训练，请切换到 Spark 支持的算法。'
  if (feature.id !== config.feature_version) return '找不到所选特征版本。'
  if (!feature.snapshot_id || feature.recipe.snapshot_id !== feature.snapshot_id || !feature.signature)
    return '特征与快照不匹配，请重新选择已保存版本。'
  if ((feature.columns?.length ?? 0) > 32) return 'Spark 最多支持 32 列已保存特征。'
  if (['rank_lr', 'rank_fm', 'rank_mlp'].includes(key) && !feature.columns?.length)
    return '学习精排至少需要 1 列已保存特征。'
  if (config.params.timeout < 60) return 'Spark 训练至少需 60 秒，请预留足够的排队时间。'
  if (config.params.search || config.params.selector)
    return 'Spark 暂不支持搜索或组合筛选。请关闭对应设置，特征筛选可单独运行。'
  const forest = config.params.forest
  if (forest && (forest.trees > 100 || forest.depth > 10 || forest.patience || forest.permutation))
    return 'Spark 森林最多 100 棵树，深度最多 10，需关闭早停和置换评估。'
  if (key === 'isolation_forest' && forest && forest.max_samples > 1024)
    return 'Spark 孤立森林每棵树最多采样 1,024 条。'
  if (config.params.epochs > 200) return '请将迭代次数调整至 200 轮以内。'
  return requirements(key, feature) || torchReason(config, feature)
}
export function proposal(config: Config, resources: Resources): Schema['Proposal'] {
  const algorithm = supported.find((a) => a === config.algorithm)
  if (!algorithm) throw Error('未支持的 Spark 算法')
  return { ...resources, config: { ...config, algorithm } }
}

function sameOrder(actual: unknown, expected: (string | number)[]) {
  return (
    Array.isArray(actual) && actual.length === expected.length && actual.every((v, i) => v === expected[i])
  )
}
function sameParams(actual: Plan['config']['params'], expected: Plan['config']['params']) {
  if (!actual || !sameOrder(actual.routes, expected.routes)) return false
  // Go omits the two zero-valued optional integer fields. All other scalars
  // must be present on both sides with the same type and value.
  const expand = (p: typeof actual): Record<string, unknown> => ({ factors: 0, clusters: 0, ...p })
  const a = expand(actual),
    b = expand(expected)
  return [...new Set([...Object.keys(a), ...Object.keys(b)])].every((k) => {
    if (k === 'routes' || a[k] === b[k]) return true
    if (k === 'hidden' && expected.hidden) return sameOrder(actual.hidden, expected.hidden)
    if ((k === 'forest' || k === 'torch') && actual[k] && expected[k]) {
      const left: Record<string, unknown> = actual[k],
        right = expected[k]
      return (
        Object.keys(left).length === Object.keys(right).length &&
        Object.entries(right).every(([k, v]) => left[k] === v)
      )
    }
    return false
  })
}
function sameCascade(actual: Schema['Proposal'], expected: Schema['Proposal']) {
  const a = actual.cascade?.nodes,
    b = expected.cascade?.nodes
  if (!actual.cascade || !expected.cascade) return !actual.cascade && !expected.cascade
  if (
    !Array.isArray(a) ||
    !Array.isArray(b) ||
    a.length !== b.length ||
    new Set(a.map((n) => n.id)).size !== a.length
  )
    return false
  return b.every((n, i) => {
    const other = a[i]
    return (
      !!other?.config &&
      other.id === n.id &&
      other.stage === n.stage &&
      other.x === n.x &&
      other.y === n.y &&
      other.limit === n.limit &&
      other.weight === n.weight &&
      other.diversity === n.diversity &&
      other.cores === n.cores &&
      other.executors === n.executors &&
      other.memory_mb === n.memory_mb &&
      other.config.feature_version === n.config.feature_version &&
      other.config.algorithm === n.config.algorithm &&
      other.config.name === n.config.name &&
      other.config.version_name === n.config.version_name &&
      Array.isArray(other.inputs) &&
      sameOrder(other.inputs, n.inputs) &&
      sameParams(other.config.params, n.config.params)
    )
  })
}
export function matchesDraft(plan: Plan | SparkDraft, input: Schema['Proposal'], feature: FeatureVersion) {
  return (
    !!plan?.id &&
    !!plan.signature &&
    plan.signature === feature.signature &&
    plan.feature_name === feature.name &&
    plan.config?.feature_version === feature.id &&
    input.config.feature_version === feature.id &&
    plan.config.name === input.config.name &&
    plan.config.version_name === input.config.version_name &&
    plan.config.algorithm === input.config.algorithm &&
    sameCascade(plan, input) &&
    sameParams(plan.config.params, input.config.params) &&
    !!plan.hive === !!feature.hive &&
    (!feature.hive || plan.rows === feature.rows) &&
    plan.rows === input.rows &&
    plan.executors === input.executors &&
    plan.cores === input.cores &&
    plan.memory_mb === input.memory_mb
  )
}
function sameDevice(gpu: Plan['gpu'], expected?: Plan['gpu']) {
  if (!gpu?.device || !gpu.version || !(gpu.memory_mb > 0)) return false
  return (
    !expected ||
    (expected.device === gpu.device &&
      expected.version === gpu.version &&
      expected.memory_mb === gpu.memory_mb &&
      expected.code_digest === gpu.code_digest &&
      expected.site_digest === gpu.site_digest &&
      expected.secondary_digest === gpu.secondary_digest)
  )
}
function matchesDevice(plan: Plan, input: Schema['Proposal'] | Plan) {
  const gpu = plan.gpu
  if (plan.cascade) {
    const required = plan.cascade.nodes.filter((n) => isTorch(n.config.algorithm))
    if (gpu || Object.keys(plan.node_gpus ?? {}).length !== required.length) return false
    return required.every((n) =>
      sameDevice(plan.node_gpus?.[n.id], 'node_gpus' in input ? input.node_gpus?.[n.id] : undefined),
    )
  }
  if (!isTorch(plan.config.algorithm)) return !gpu
  return sameDevice(gpu, 'gpu' in input ? input.gpu : undefined)
}
export function matchesPlan(plan: Plan, input: Schema['Proposal'] | Plan, feature: FeatureVersion) {
  return (
    matchesDraft(plan, input, feature) &&
    !!plan.digest &&
    matchesDevice(plan, input) &&
    sameOrder(plan.columns, feature.columns ?? []) &&
    sameOrder(
      plan.operators,
      (feature.recipe.nodes ?? []).map((n) => n.op),
    )
  )
}
export const resourceText = (r: Resources) =>
  r.executors + ' 个执行器 × ' + r.cores + ' 核 · 每个 ' + r.memory_mb / 1024 + ' GiB'
