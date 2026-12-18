import type { Run } from '../trainer/types'
export type Plan = {
  name: string
  scene: string
  run_ids: string[]
  top_k: number
  group_limit: number
  diversity: number
  format: 'csv' | 'txt' | 'xlsx' | 'parquet'
  filename: string
  online: boolean
}
export const blank = (run?: Run): Plan => ({
  name: run ? run.name + ' · ' + run.version_name : '首页推荐',
  scene: 'home',
  run_ids: run ? [run.id] : [],
  top_k: run?.top_k || 1,
  group_limit: run?.group_limit || 1,
  diversity: 0,
  format: 'csv',
  filename: 'predictions',
  online: false,
})
export type Release = Plan & {
  id: string
  sources?: {
    id: string
    name: string
    task: string
    algorithm: string
    feature_version: string
    digest: string
  }[]
  state: string
  digest: string
  generation: number
  expected_generation: number
  decision?: string
  created_at: string
  valid_until: string
  subjects: number
  rows: number
  empty: number
  excluded: number
}
export type Receipt = {
  void?: { recipient: string; deadline: string; reference: string; evidence: string; confirmed_at?: string }
  id: string
  release_id: string
  generation: number
  filename: string
  digest: string
  state: string
  rows: number
  subjects: number
  bytes: number
  created_at: string
}
export type Entry = { item_id: string; rank: number; score: number; reason: string }
export type Row = Entry & { query_key: string; build_id: string; generation: number; valid_until: string }
export type Releases = { items: Release[]; generations: Record<string, number>; blocks: number }
export type Result = { items: Entry[]; request_id: string; short_reason?: string }
export const states: Record<string, string> = {
  draft: '草稿',
  validated: '预检通过',
  pending: '待审核',
  approved: '已批准',
  rejected: '已驳回',
  active: '已发布',
  paused: '已暂停',
  retired: '历史版本',
  invalidated: '已失效',
  committed: '已签收',
}
export function releaseState(x: Pick<Release, 'state' | 'online'>) {
  if (x.state === 'active') return x.online ? '已发布 · 文件与在线查询' : '已发布 · 离线'
  if (x.state === 'paused' && !x.online) return '交付已暂停'
  return states[x.state] || x.state
}
export const algorithms: Record<string, string> = {
  popular: '热门召回',
  content: '内容召回',
  itemcf: '协同过滤',
  hybrid: '多路融合',
  rank_lr: 'LR 精排',
  logistic: '逻辑回归',
  linear: '线性回归',
  fm: 'FM 二分类',
  rank_fm: 'FM 精排',
  kmeans: 'K-Means 聚类',
  forest_classifier: '森林分类',
  forest_regressor: '森林回归',
  isolation_forest: '孤立森林',
}
export const tasks: Record<string, string> = {
  recommendation: '推荐',
  classification: '二分类',
  regression: '回归',
  clustering: '聚类',
  anomaly: '异常检测',
}
export function time(value: string) {
  return new Date(value).toLocaleString('zh-CN', { hour12: false })
}
export function editable(x: Release): Plan {
  return {
    name: x.name,
    scene: x.scene,
    run_ids: x.run_ids,
    top_k: x.top_k,
    group_limit: x.group_limit,
    diversity: x.diversity,
    filename: x.filename,
    format: x.format,
    online: x.online,
  }
}
