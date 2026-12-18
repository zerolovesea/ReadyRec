import { isTorch, torchCatalog, torchDefaults } from './torch'
import type { FeatureVersion } from '../data/types'
import type { Config, Params, Run } from './types'
import {
  Activity,
  Trees,
  ScanSearch,
  ScatterChart,
  Combine,
  ChartNoAxesColumn,
  Filter,
  Flame,
  Layers,
  Network,
  Blend,
  Spline,
  Split,
} from 'lucide-react'

export const catalog = [
  {
    key: 'popular',
    name: '热门召回',
    task: 'recommendation',
    icon: Flame,
    detail: '按去重正反馈人数排序，排除已见物品，最多返回 30 个候选。',
  },
  {
    key: 'content',
    name: '内容召回',
    task: 'recommendation',
    icon: Layers,
    detail: '按用户的历史分组偏好与物品热度排序，每人最多 50 个候选。',
  },
  {
    key: 'itemcf',
    name: 'ItemCF 协同',
    task: 'recommendation',
    icon: Network,
    detail: '按最近 50 个正反馈的物品共现计算余弦近邻，排除已见物品。',
  },
  {
    key: 'hybrid',
    name: '多路融合',
    task: 'recommendation',
    icon: Blend,
    detail: '合并召回结果，按倒数排名累计分数，再截取候选池。',
  },
  {
    key: 'rank_lr',
    name: '多路 + LR 精排',
    task: 'recommendation',
    icon: ChartNoAxesColumn,
    detail: '用评分前可见的用户、物品和分组正反馈比例及计数估计偏好。仅从已观测评分采样。',
  },
  {
    key: 'rank_fm',
    name: '多路 + FM 精排',
    task: 'recommendation',
    icon: Combine,
    detail: '在历史正反馈率和次数间学习二阶交互，候选来自多路排名融合。',
  },
  {
    key: 'rank_mlp',
    name: '多路 + DNN 精排',
    task: 'recommendation',
    icon: Network,
    detail: 'Scala · Spark CPU。融合多路候选，使用带 ReLU 隐层的神经网络按预测概率精排。',
  },
  {
    key: 'logistic',
    name: '逻辑回归',
    task: 'classification',
    icon: Activity,
    detail: '从训练分区拟合标准化参数和权重，输出每行属于正类的概率。',
  },
  {
    key: 'fm',
    name: '因子分解机 FM',
    task: 'classification',
    icon: Combine,
    detail: '训练带二阶交互的二分类模型，至少保留两个有效特征。',
  },
  {
    key: 'mlp',
    name: '多层感知机 MLP',
    task: 'classification',
    icon: Network,
    detail: 'Scala · Spark CPU。使用一至三层 ReLU 隐层和带权二元交叉熵，预测正类概率。',
  },
  {
    key: 'forest_classifier',
    name: '随机森林分类',
    task: 'classification',
    icon: Trees,
    detail: '多棵带权分类树按基尼不纯度分裂，取各叶正类概率的均值。支持验证集早停与置换重要性。',
  },
  {
    key: 'linear',
    name: '线性回归',
    task: 'regression',
    icon: Spline,
    detail: '预测连续数值，验证和测试指标使用原始目标单位。',
  },
  {
    key: 'forest_regressor',
    name: '随机森林回归',
    task: 'regression',
    icon: Trees,
    detail: '多棵回归树最小化带权平方误差，输出各树的平均预测。支持验证集早停与置换重要性。',
  },
  {
    key: 'isolation_forest',
    name: '孤立森林',
    task: 'anomaly',
    icon: ScanSearch,
    detail: '随机切分输入，按隔离路径长度计算异常分。二元标签仅用于评估，异常阈值仅从训练分区估计。',
  },
  {
    key: 'kmeans',
    name: 'K-Means',
    task: 'clustering',
    icon: ScatterChart,
    detail: '采用带权 K-Means++ 初始化，对标准化输入进行聚类，输出从 1 开始的簇号。',
  },
  {
    key: 'variance',
    name: '方差筛选',
    task: 'selection',
    icon: Filter,
    detail: '保留训练分区中方差高于设定阈值的字段。',
  },
  {
    key: 'correlation',
    name: '相关性筛选',
    task: 'selection',
    icon: Split,
    detail: '先过滤低方差特征。绝对相关系数达到阈值的列按字段名保留首列。',
  },
  ...torchCatalog,
]
export const taskNames: Record<string, string> = {
  recommendation: '推荐排序',
  classification: '二分类',
  regression: '数值回归',
  selection: '特征筛选',
  clustering: '无监督聚类',
  anomaly: '异常检测',
}
export const stateNames: Record<string, string> = {
  queued: '排队中',
  preparing: '准备数据',
  running: '训练中',
  validating: '核验中',
  succeeded: '已完成',
  cancelling: '正在取消',
  cancelled: '已取消',
  failed: '训练失败',
  pending: '待审核',
  approved: '已批准',
  rejected: '已驳回',
  revoked: '已撤销',
}
export const routeKeys = ['popular', 'content', 'itemcf']
export const neural = (key: string) => key === 'rank_mlp' || key === 'mlp'
export const multiRoute = (key: string) => ['hybrid', 'rank_lr', 'rank_fm', 'rank_mlp'].includes(key)
export const algorithm = (key: string) => catalog.find((item) => item.key === key) ?? catalog[0]

export function requirements(key: string, feature: FeatureVersion) {
  if (isTorch(key) && !feature.columns?.length) return 'PyTorch 至少需要一列已保存特征'
  if (key === 'fm' && (feature.columns?.length ?? 0) < 2) return 'FM 至少需要两列特征'
  switch (algorithm(key).task) {
    case 'recommendation':
      if (!feature.recommendation) return '需要主体、物品、时间与二元标签'
      if (key === 'content' && !feature.recipe.group) return '需要物品分组字段'
      break
    case 'anomaly':
      if (!['binary', 'none'].includes(feature.label_kind)) return '需要无标签或二元标签'
      break
    case 'classification':
      if (feature.label_kind !== 'binary') return '需要二元标签'
      break
    case 'regression':
      if (feature.label_kind !== 'regression') return '需要连续标签'
      break
  }
  if (algorithm(key).task !== 'recommendation' && !feature.columns?.length) return '需要数值特征列'
  return ''
}

// The inspector and the canvas both operate on the same ordered candidate routes.
export function branchChange(feature: FeatureVersion, routes: string[], key: string, add: boolean) {
  const name = algorithm(key).name
  if (!routeKeys.includes(key)) return { reason: '请选择热门、内容或 ItemCF 召回。' }
  if (add) {
    const reason = requirements(key, feature)
    if (reason) return { reason: name + '需要兼容的特征版本。' + reason + '。' }
    if (routes.includes(key)) return { reason: name + '已在画布中。' }
    if (routes.length >= 3) return { reason: '最多可同时使用三条召回路径。' }
    return { routes: [...routes, key] }
  }
  if (routes.length <= 2) return { reason: '至少保留两条召回路径。可先添加第三条，或从左侧选择单路算法。' }
  return { routes: routes.filter((r) => r !== key) }
}

export function defaults(key: string, feature: FeatureVersion): Params {
  if (isTorch(key)) return torchDefaults(key)
  const kind = algorithm(key).task
  const rec = kind === 'recommendation',
    bin = kind === 'classification' || ['rank_lr', 'rank_fm', 'rank_mlp'].includes(key),
    isolate = kind === 'anomaly',
    forest = isolate || key === 'forest_classifier' || key === 'forest_regressor',
    iterative = !forest && (bin || kind === 'regression'),
    cluster = key === 'kmeans',
    reg = kind === 'regression'
  const channels = routeKeys.filter((k) => !requirements(k, feature))
  return {
    forest: forest
      ? {
          trees: 200,
          depth: isolate ? 8 : 6,
          min_leaf: isolate ? 1 : 2,
          row_fraction: 1,
          max_samples: isolate ? 256 : 4096,
          column_fraction: isolate ? 1 : 0.7,
          bootstrap: !isolate,
          patience: 0,
          permutation: false,
          contamination: isolate ? 0.05 : 0,
          review_budget: isolate && feature.label_kind === 'binary' ? 20 : 0,
        }
      : undefined,
    timeout: 300,
    top_k: rec ? 20 : 0,
    group_limit: rec ? 5 : 0,
    pool: rec ? (key === 'popular' ? 30 : key === 'content' ? 50 : 100) : 0,
    routes: multiRoute(key) ? channels : [],
    epochs: iterative ? 100 : cluster ? 30 : 0,
    clusters: cluster ? 3 : 0,
    factors: key === 'fm' || key === 'rank_fm' ? 4 : 0,
    hidden: neural(key) ? [32, 16] : undefined,
    learning_rate: neural(key) ? 0.05 : iterative ? 0.1 : 0,
    tolerance: iterative || cluster ? 0.0001 : 0,
    l2: iterative ? 0.001 : 0,
    loss: bin ? 'bce' : reg ? 'mse' : '',
    positive_weight: bin ? 1 : 0,
    negative_ratio: 0,
    seed: bin || cluster || forest ? 42 : 0,
    threshold: bin ? 0.5 : 0,
    intercept: iterative,
    huber: 0,
    selector: '',
    variance: 0,
    correlation: key === 'correlation' ? 0.95 : 0,
  }
}

export function nextVersion(name: string, runs: Run[]) {
  const used = new Set(runs.filter((r) => r.name === name).map((r) => r.version_name))
  let i = 1
  while (used.has('v' + i)) i++
  return 'v' + i
}

export function newConfig(feature: FeatureVersion, runs: Run[], key?: string): Config {
  const a =
    key ||
    catalog.find(({ key }) => !neural(key) && !isTorch(key) && !requirements(key, feature))?.key ||
    'variance'
  const name = algorithm(a).name
  return {
    algorithm: a,
    name,
    version_name: nextVersion(name, runs),
    params: defaults(a, feature),
    feature_version: feature.id,
  }
}
