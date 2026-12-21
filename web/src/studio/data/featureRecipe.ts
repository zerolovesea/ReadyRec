import {
  Blend,
  ChartNoAxesColumn,
  Clock,
  CodeXml,
  FileDigit,
  Hash,
  Sigma,
  Split,
  SquareDashed,
  Workflow,
} from 'lucide-react'
import type { FeatureNode, Operator, Preview, Recipe, Snapshot } from './types'

export const ops = {
  count: ['窗口计数', Clock],
  mean: ['窗口均值', ChartNoAxesColumn],
  sum: ['窗口求和', Sigma],
  number: ['数值转换', FileDigit],
  hash: ['哈希编码', Hash],
  log: ['对数变换', Workflow],
  bucket: ['分桶', Split],
  missing: ['缺失标记', SquareDashed],
  cross: ['交叉编码', Blend],
  sql: ['SQL 表达式', CodeXml],
} as const
export const isWindow = (op: Operator) => ['count', 'mean', 'sum'].includes(op)
export const numericInput = (op: Operator) => ['number', 'log', 'bucket', 'sum', 'mean', 'sql'].includes(op)
export const isID = (name: string) => /(^|[._])id$/i.test(name)
const usesOther = (n: FeatureNode) => n.op === 'cross' || n.op === 'sql'
export function depends(n: FeatureNode, name: string) {
  return (
    (n.op !== 'count' && n.from_feature && n.column === name) ||
    (usesOther(n) && n.other_feature && n.other === name)
  )
}
// A new target can be one of the suggested inputs. Keep edits reversible
// and require an explicit decision before removing the affected outputs.
export function conflicts({ nodes, label, label_ready }: Recipe) {
  const blocked = new Set<string>()
  for (const n of nodes) {
    if (n.op === 'count') continue
    const invalid = (field: string, computed?: boolean) =>
      computed ? blocked.has(field) : field && (field === label_ready || (field === label && !isWindow(n.op)))
    if (invalid(n.column, n.from_feature) || (usesOther(n) && invalid(n.other, n.other_feature)))
      blocked.add(n.name)
  }
  return blocked
}
export function node(op: Operator, column: string, name: string): FeatureNode {
  return { name, op, column, days: 7, width: 10, other: '' }
}
export function defaults(snap: Snapshot, source: Preview, name: string): Recipe {
  const choose = (...keys: string[]) => keys.find((k) => source.columns.includes(k)) ?? ''
  const user = choose(
    'user_id',
    'subject_id',
    'uid',
    'buyer_id',
    'customer_id',
    'member_id',
    'id',
    '用户编号',
  )
  const item = choose('movie_id', 'item_id', 'course_id', 'sku_id', 'product_id', '商品编号')
  const time = choose('timestamp', 'event_time', 'time', '发生时间')
  const label = choose('rating', 'label', 'y', 'target', '标签')
  const group = choose('genre', 'category', 'department', 'group', '类别')
  const available = time ? choose('arrived_at', 'available_at') : ''
  const labelReady = label && time ? choose('label_ready_at') : ''
  const nodes: FeatureNode[] = []
  if (user && time) {
    nodes.push(node('count', '', 'actions_7d'))
    if (label && source.stats.find((s) => s.name === label)?.numeric)
      nodes.push(node('mean', label, label + '_mean_7d'))
  }
  if (group) nodes.push(node('hash', group, 'group_hash'))
  if (source.columns.includes('interest_a') && (group || source.columns.includes('interest_b')))
    nodes.push({ ...node('cross', 'interest_a', 'interest_genre'), other: group || 'interest_b' })
  if (!nodes.length)
    for (const s of source.stats
      .filter(
        (s) =>
          ![label, time, user, item, available, labelReady].includes(s.name) &&
          !isID(s.name) &&
          s.distinct > 1,
      )
      .slice(0, 6))
      nodes.push(node(s.numeric && s.missing === 0 ? 'number' : 'hash', s.name, s.name))
  return {
    name,
    snapshot_id: snap.id,
    user,
    item,
    group,
    time,
    available,
    label_ready: labelReady,
    weight: '',
    label,
    label_kind: label ? 'binary' : 'none',
    threshold: label === 'rating' ? 4 : 1,
    nodes,
  }
}

// This is guidance for the editor only. The server independently verifies
// grant provenance, the pinned archive and the exact saved recipe.
export function sparkIssue(snap: Snapshot, recipe: Recipe) {
  if (snap.tables.length && snap.tables.every((t) => t.source === 'hive')) return ''
  if (
    snap.base !== 'ratings' ||
    snap.joins.some(
      (j) =>
        j.left !== 'ratings' ||
        j.key !== j.foreign ||
        !((j.right === 'users' && j.key === 'user_id') || (j.right === 'movies' && j.key === 'movie_id')),
    )
  )
    return '请以 ratings 为主表，按 user_id 和 movie_id 关联维表。'
  if (recipe.user !== 'user_id' || recipe.item !== 'movie_id' || recipe.time !== 'timestamp')
    return '请使用 user_id、movie_id 和 timestamp 作为主体、物品和事件时间。'
  if ([recipe.available, recipe.label_ready].some((c) => c && c !== 'timestamp'))
    return '可知时间与标签完整时间只能选用 timestamp 或留空。'
  if (recipe.label_kind === 'none' || recipe.label !== 'rating') return '请用 rating 定义二元或回归标签。'
  if (!['', 'movie_id', 'genre', 'tags', 'title'].includes(recipe.group))
    return '请选择电影属性作为分组，或清空分组。'
  if (recipe.weight && recipe.weight !== 'timestamp')
    return '请选择目标以外的原始数值列作为权重，或清空权重。'
  return ''
}
