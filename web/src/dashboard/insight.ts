import type { V1 } from '../api/client'

/** 仅在当前登录会话保留最近 60 次读取的耗时。 */
export type Observation = { time: number; ms: number }

/** 汇总相同工作区的所有已授权场景。分母为零时不展示百分比。 */
export function feedback(
  rows: Pick<V1['FeedbackSummary'], 'requests' | 'impressions' | 'clicked_impressions'>[],
) {
  const total = (key: 'requests' | 'impressions' | 'clicked_impressions') =>
    rows.reduce((sum, r) => sum + r[key], 0)
  const clicks = total('clicked_impressions')
  const views = total('impressions')
  return [total('requests'), views, clicks, ...(views ? [(100 * clicks) / views] : [])]
}

/** 响应时间包含浏览器、网络与契约校验。 */
export function sample(ms: number): Observation {
  return { time: Date.now(), ms }
}

export const statusLabels = {
  ready: '已就绪',
  running: '运行中',
  failed: '失败',
  cancelled: '已取消',
  invalidated: '已失效',
}
export const jobLabels = { datasets: '数据快照', builds: '推荐名单', models: '模型' }
export function short(id?: string | null) {
  return id && id.length > 18 ? id.slice(0, 6) + '…' + id.slice(-7) : id
}
