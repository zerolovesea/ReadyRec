import type { V2 } from '../../api/client'

/** 只有业务允许修改的数值进入草稿，逻辑关系、授权和模型实现仍取自部署计划。 */
export type Strategy = NonNullable<V2['Model']['strategy']>
export type Algorithm = Strategy['algorithm']
export const algorithms = {
  hybrid: '混合推荐',
  item_cf: '协同过滤',
  content: '内容相似',
  popular: '热门推荐',
}
export const limits = {
  top_k: ['每人推荐上限', 20],
  max_per_group: ['每类最多', 20],
  pool_size: ['候选池大小', 100],
  max_sessions: ['最近会话数', 5],
  max_items: ['每个会话最多', 20],
  cf_limit: ['协同候选数', 100],
  content_limit: ['内容候选数', 50],
  fallback_limit: ['热门候选数', 30],
} as const
export type Field = keyof typeof limits

export function defaults(profile: V2['SparkWorkspace']): Strategy {
  const {
    history,
    scenes: { home },
  } = profile.plan
  return {
    algorithm: 'hybrid',
    top_k: 20,
    max_per_group: home.max_per_group ?? 20,
    pool_size: home.pool_size,
    max_sessions: history.max_sessions,
    max_items: history.max_items,
    cf_limit: home.recall_limits?.[0] ?? 100,
    content_limit: home.recall_limits?.[1] ?? 50,
    fallback_limit: home.fallback_limit ?? 30,
  }
}

export function included(strategy: Strategy, key: Field) {
  if (key === 'pool_size') return strategy.algorithm !== 'popular'
  if (key === 'cf_limit' || key === 'max_sessions' || key === 'max_items')
    return strategy.algorithm === 'hybrid' || strategy.algorithm === 'item_cf'
  if (key === 'content_limit') return strategy.algorithm === 'hybrid' || strategy.algorithm === 'content'
  return true
}
export function minimum(strategy: Strategy, key: Field) {
  return key === 'pool_size' ? Math.max(1, strategy.top_k) : 1
}
export function problem(strategy: Strategy) {
  for (const key of Object.keys(limits) as Field[]) {
    const [label, max] = limits[key],
      min = minimum(strategy, key)
    if (
      included(strategy, key) &&
      (!Number.isInteger(strategy[key]) || strategy[key] < min || strategy[key] > max)
    )
      return label + '应为 ' + min + ' 至 ' + max + ' 的整数。'
  }
}

/** 调整召回通道时同步裁剪限额，保留部署登记的 item_cf 参数。 */
export function configure(template: V2['Plan'], strategy: Strategy): V2['Plan'] {
  const issue = problem(strategy)
  if (issue) throw new Error(issue)
  const home = template.scenes.home
  const history = included(strategy, 'max_sessions')
    ? { ...template.history, max_sessions: strategy.max_sessions, max_items: strategy.max_items }
    : template.history
  const pool_size = included(strategy, 'pool_size') ? strategy.pool_size : home.pool_size
  const { algorithm, cf_limit, content_limit, max_per_group, fallback_limit } = strategy
  const recall: typeof home.recall =
    algorithm === 'hybrid' ? home.recall : algorithm === 'item_cf' ? [home.recall[0]] : [algorithm]
  const recall_limits =
    algorithm === 'hybrid'
      ? [cf_limit, content_limit]
      : [algorithm === 'item_cf' ? cf_limit : algorithm === 'content' ? content_limit : fallback_limit]
  return {
    ...template,
    history,
    scenes: {
      ...template.scenes,
      home: { ...home, recall, recall_limits, max_per_group, pool_size, fallback_limit },
    },
  }
}
