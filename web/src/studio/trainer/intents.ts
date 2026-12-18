export const intents = [
  {
    key: 'strategy',
    title: '常规策略',
    outcome: '候选名单',
    fields: '主体、物品、时间与二元标签，内容召回还需物品分组。',
    metric: '召回率 · 覆盖率',
    start: 'popular',
  },
  {
    key: 'recommendation',
    title: '推荐模型',
    outcome: '个性化排序',
    fields: '主体、物品、时间与二元标签。多任务需同一快照的次标签，多场景需场景列。',
    metric: '召回率 · NDCG',
    start: 'rank_lr',
  },
  {
    key: 'classification',
    title: '二分类',
    outcome: '正类概率',
    fields: '一个二元标签和数值特征，可用阈值定义正类。',
    metric: 'AUC · F1',
    start: 'logistic',
  },
  {
    key: 'regression',
    title: '回归',
    outcome: '数值预测',
    fields: '一个连续数值标签和数值特征。',
    metric: 'MAE · RMSE',
    start: 'linear',
  },
  {
    key: 'clustering',
    title: '聚类',
    outcome: '样本分群',
    fields: '至少一列数值特征，无需标签。',
    metric: '轮廓系数 · 簇数',
    start: 'kmeans',
  },
  {
    key: 'anomaly',
    title: '异常检测',
    outcome: '异常分与标记',
    fields: '数值特征，可选二元标签用于评估。',
    metric: '异常标记率',
    start: 'isolation_forest',
  },
  {
    key: 'selection',
    title: '特征筛选',
    outcome: '保留字段清单',
    fields: '待筛选的数值列，无需标签。筛选报告不进入部署流程。',
    metric: '字段保留率',
    start: 'variance',
  },
] as const

export type ModelIntent = (typeof intents)[number]['key']

export function modelIntentRoute(intent: ModelIntent, featureId?: string) {
  return 'intent-' + intent + (featureId ? ':' + featureId : '')
}

export function readModelIntent(id: string) {
  const match = /^intent-([a-z]+)(?::([A-Za-z0-9_-]+))?$/.exec(id)
  if (!match) return
  const intent = intents.find(({ key }) => key === match[1])?.key
  if (intent) return { intent, featureId: match[2] || '' }
}
