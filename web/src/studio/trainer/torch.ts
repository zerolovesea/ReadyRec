import {
  Blend,
  Boxes,
  ChartSpline,
  Combine,
  Layers,
  Network,
  Rows3,
  Split,
  Waypoints,
  BrainCircuit,
  Workflow,
  AudioLines,
  Orbit,
  GitFork,
  ListTree,
} from 'lucide-react'
import type { FeatureVersion } from '../data/types'
import type { components } from '../spark/contracts'
import type { Config, Params } from './types'

type TorchKey = Extract<components['schemas']['Config']['algorithm'], `torch_${string}`>
export type TorchParams = components['schemas']['TorchParams']

type Definition = {
  name: string
  detail: string
  group: 'retrieval' | 'sequence' | 'ranking' | 'multi' | 'scene' | 'joint' | 'tabular' | 'llm' | 'generative'
  focus?: string
  icon?: typeof Network
}
const models: Record<TorchKey, Definition> = {
  torch_wukong: {
    name: 'WuKong',
    group: 'ranking',
    focus: 'CTR 精排',
    icon: Orbit,
    detail: '逐层组合特征交互与线性压缩。以点击为标签时，预测候选的点击概率。',
  },
  torch_stem: {
    name: 'STEM',
    group: 'multi',
    focus: '多任务',
    icon: GitFork,
    detail: '共享嵌入和任务专属嵌入分别学习偏好。两个目标独立预测，按权重合并得分。',
  },
  torch_hinet: {
    name: 'HiNet',
    group: 'scene',
    focus: '多任务多场景',
    icon: Workflow,
    detail: '结合场景共享、专属和跨场景信息，同时预测两个目标。需要场景列和次目标标签。',
  },
  torch_hstu: {
    name: 'HSTU',
    group: 'sequence',
    focus: '序列召回',
    icon: AudioLines,
    detail: '利用交互顺序和时间间隔，通过因果聚合与门控残差预测下一项。',
  },
  torch_llm4rec: {
    name: 'LLM4Rec',
    group: 'llm',
    focus: '大模型召回',
    icon: BrainCircuit,
    detail: '用冻结的 SmolLM2-135M 编码行为序列，训练投影层进行召回。',
  },
  torch_generative: {
    name: '生成式召回',
    group: 'generative',
    focus: '两级解码',
    icon: ListTree,
    detail: '先预测分组码，再预测组内物品。解码限定在当前目录，结合排序损失与辅助交叉熵训练。',
  },
  torch_dot: {
    name: '点积召回',
    group: 'retrieval',
    detail: '用最近物品和主体历史特征编码兴趣，通过点积检索下一项。',
  },
  torch_two_tower: {
    name: '双塔召回',
    group: 'retrieval',
    detail: '用独立的主体塔与物品塔编码向量，在全目录中检索候选。',
  },
  torch_youtube_dnn: {
    name: 'YouTubeDNN',
    group: 'retrieval',
    detail: '结合历史交互表示与当前上下文，学习主体的候选偏好。',
  },
  torch_gru4rec: {
    name: 'GRU4Rec',
    group: 'sequence',
    detail: '用门控循环单元编码历史交互顺序，预测后续兴趣。',
  },
  torch_sasrec: {
    name: 'SASRec',
    group: 'sequence',
    detail: '使用因果自注意力编码前序物品，预测下一个交互。',
  },
  torch_bert4rec: {
    name: 'BERT4Rec',
    group: 'sequence',
    detail: '通过双向注意力学习序列中被遮蔽物品的表示。',
  },
  torch_hgru: {
    name: '分层会话 GRU',
    group: 'sequence',
    detail: '按交互时间间隔切分会话，分别学习会话内与跨会话兴趣。',
  },
  torch_dnn: { name: 'DNN 精排', group: 'ranking', detail: '通过多层网络对候选打分，学习反馈概率。' },
  torch_deepfm: { name: 'DeepFM', group: 'ranking', detail: '结合低阶特征交互与深层网络对候选打分。' },
  torch_wide_deep: {
    name: 'Wide & Deep',
    group: 'ranking',
    detail: '并行训练线性分支与深度网络，综合两路分数。',
  },
  torch_dcn: { name: 'DCN', group: 'ranking', detail: '使用交叉网络显式构造特征交互，结合深度分支排序。' },
  torch_din: { name: 'DIN', group: 'ranking', detail: '按候选物品与历史行为的相关性聚合兴趣。' },
  torch_dien: {
    name: 'DIEN',
    group: 'ranking',
    detail: '学习用户兴趣随行为序列的变化，按目标物品提取相关兴趣。',
  },
  torch_shared_bottom: {
    name: 'Shared-Bottom',
    group: 'multi',
    detail: '共享底层特征，使用两个预测头分别拟合主目标与次目标。',
  },
  torch_mmoe: {
    name: 'MMoE',
    group: 'multi',
    detail: '用不同任务的门控网络组合共享专家，学习两个相关目标。',
  },
  torch_ple: { name: 'PLE', group: 'multi', detail: '分层组合共享与任务专属专家，分离各目标的特征表示。' },
  torch_esmm: {
    name: 'ESMM',
    group: 'multi',
    detail: '学习存在前后关系的两个目标。次目标发生时，主目标也必须发生。',
  },
  torch_multiscene: {
    name: '多场景精排',
    group: 'scene',
    detail: '使用离散场景列区分不同上下文，共享基础表示。',
  },
  torch_joint: {
    name: '联合召回与精排',
    group: 'joint',
    detail: '联合训练候选检索与排序，在全目录中检索后精排。',
  },
  torch_mlp: {
    name: 'MLP 二分类',
    group: 'tabular',
    detail: '从已保存的数值特征学习二元标签，逐行输出正类概率。',
  },
  torch_regression: {
    name: 'MLP 回归',
    group: 'tabular',
    detail: '从数值特征学习连续标签，逐行输出预测值。',
  },
}
const icons = {
  retrieval: Waypoints,
  sequence: Rows3,
  ranking: Network,
  multi: Split,
  scene: Workflow,
  llm: BrainCircuit,
  generative: ListTree,
  joint: Blend,
  tabular: Layers,
}
export const torchKeys = Object.keys(models) as TorchKey[]
export const isTorch = (key: string): key is TorchKey => Object.hasOwn(models, key)
export const sceneOnlyAtOutput = (key: string) => isTorch(key) && models[key].group === 'scene'
export const torchCatalog = torchKeys.map((key) => ({
  key,
  ...models[key],
  task: key === 'torch_regression' ? 'regression' : key === 'torch_mlp' ? 'classification' : 'recommendation',
  icon:
    models[key].icon ??
    (key === 'torch_regression'
      ? ChartSpline
      : key === 'torch_two_tower'
        ? Boxes
        : key === 'torch_deepfm'
          ? Combine
          : icons[models[key].group]),
}))
export const defaultTorch = (feature: FeatureVersion) =>
  feature.recommendation
    ? 'torch_hstu'
    : feature.label_kind === 'regression'
      ? 'torch_regression'
      : 'torch_mlp'

export function architecture(key: TorchKey) {
  const { group } = models[key]
  const sequential = group === 'sequence' || group === 'llm' || group === 'generative'
  const retrieval = group === 'retrieval' || sequential || group === 'joint'
  return {
    group,
    recommendation: group !== 'tabular',
    retrieval,
    sequence: retrieval || ['torch_din', 'torch_dien', 'torch_dnn'].includes(key),
    hidden: key !== 'torch_dot' && !sequential,
    temperature: key === 'torch_two_tower' || key === 'torch_joint',
    attention: ['torch_sasrec', 'torch_bert4rec', 'torch_hstu', 'torch_generative'].includes(key),
    experts: ['torch_mmoe', 'torch_ple', 'torch_stem', 'torch_hinet'].includes(key),
    secondary: group === 'multi' || key === 'torch_hinet',
    scene: group === 'scene',
    regression: key === 'torch_regression',
  }
}

// Shared by the single-model plan and the per-node confirmation table.
export function networkSummary(config: Config, columns: string[]) {
  const t = config.params.torch
  if (!t) return ''
  const sequence = t.sequence_length + ' 步 · ' + t.layers + ' 层 · ' + t.heads + ' 头'
  const experts = t.experts + ' 专家 / 组 · 双目标'
  switch (config.algorithm) {
    case 'torch_wukong':
      return t.layers + ' 层交互块 · BCE'
    case 'torch_stem':
      return experts
    case 'torch_hinet':
      return experts + ' · 场景 ' + (columns[t.scene_index] ?? '待选择')
    case 'torch_hstu':
      return sequence + ' · 因果聚合'
    case 'torch_llm4rec':
      return 'SmolLM2-135M 冻结 · ' + t.sequence_length + ' 步 · 投影与检索头训练'
    case 'torch_generative':
      return sequence + ' · 两级解码 · BPR + CE'
    default:
      return ''
  }
}

export function torchDefaults(key: TorchKey): Params {
  const { recommendation, regression, retrieval } = architecture(key)
  return {
    hidden: [64, 32],
    timeout: 900,
    top_k: recommendation ? 10 : 0,
    group_limit: recommendation ? 3 : 0,
    pool: recommendation ? 50 : 0,
    epochs: 10,
    learning_rate: 0.001,
    l2: 0.001,
    tolerance: 0.0001,
    threshold: regression ? 0 : 0.5,
    loss: regression ? 'mse' : retrieval ? 'bpr' : 'bce',
    positive_weight: regression ? 0 : 1,
    negative_ratio: retrieval ? 2 : 0,
    seed: 42,
    intercept: true,
    routes: [],
    variance: 0,
    correlation: 0,
    selector: '',
    huber: 0,
    torch: {
      optimizer: 'adamw',
      scheduler: 'none',
      batch_size: 128,
      embedding_dim: 64,
      dropout: 0.1,
      clip: 1,
      patience: 2,
      sequence_length: 20,
      heads: 4,
      layers: 2,
      experts: 4,
      temperature: 0.1,
      amp: true,
      session_gap_minutes: 30,
      secondary_version: '',
      secondary_weight: 1,
      utility: 0.5,
      scene_index: -1,
      sampling: retrieval ? 'uniform' : 'observed',
    },
  }
}

export function secondaryEligible(primary: FeatureVersion, candidate: FeatureVersion) {
  const a = primary.recipe,
    b = candidate.recipe
  return (
    candidate.id !== primary.id &&
    candidate.snapshot_id === primary.snapshot_id &&
    candidate.label_kind === 'binary' &&
    (a.label !== b.label || (a.threshold ?? 0) !== (b.threshold ?? 0)) &&
    (a.train_percent || 80) === (b.train_percent || 80) &&
    (a.valid_percent || 10) === (b.valid_percent || 10)
  )
}

export function torchReason(config: Config, feature: FeatureVersion) {
  if (!isTorch(config.algorithm)) return ''
  if (feature.hive && feature.rows > 100000)
    return 'GPU 单次输入最多 10 万行，请缩小 Hive 分区范围后另存快照。'
  const m = architecture(config.algorithm)
  const t = config.params.torch
  if (!t || !config.params.hidden?.length) return '缺少 PyTorch 参数，请恢复默认参数。'
  if (m.attention && t.embedding_dim % t.heads !== 0) return '嵌入维度必须是注意力头数的整数倍。'
  if (m.secondary && (!t.secondary_version || t.secondary_version === feature.id))
    return '请为次目标选择同一快照和切分的另一个二元标签版本。'
  if (m.scene && !feature.columns?.[t.scene_index]) return '请选择一列离散特征作为场景标识。'
  if (m.recommendation && config.params.pool < config.params.top_k) return '候选池大小不能小于 Top K。'
  return ''
}
