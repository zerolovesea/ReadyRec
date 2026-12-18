import { architecture, isTorch, type TorchParams } from './torch'
import type { Config, ForestOptions, Params } from './types'

export type Parameter = keyof Params | keyof TorchParams | keyof ForestOptions | `hidden-${number}`
export type Layer = {
  parameter: Parameter
  title: string
  value: string
  // Each group of dots is a separate path, e.g. the two independent towers.
  paths: number[]
  shape: 'unit' | 'vector' | 'tree' | 'gate' | 'rank'
  pending: boolean
}

// Counts on the right are exact. The drawing samples large layers to keep the
// connections legible, including while the user clears or types a number.
const show = (n?: number) => (Number.isFinite(n) ? String(n) : '—')
const sample = (n: number, max = 9) =>
  Number.isFinite(n) ? Math.min(max, Math.max(2, 1 + Math.round(Math.log2(Math.max(n, 1))))) : 2

export function structure({ algorithm: key, params: p }: Config, grouped = true) {
  const rows: Layer[] = []
  const add = (
    parameter: Parameter,
    title: string,
    value: string,
    paths: number[],
    shape: Layer['shape'] = 'unit',
    pending = false,
  ) => rows.push({ parameter, title, value, paths, shape, pending })
  const dense = (paths: 'single' | 'twin' | 'cross' | 'fm' | 'tasks' = 'single') => {
    p.hidden?.forEach((units, i) => {
      // Parallel branches have less width. Downsample before capping so a
      // taper such as 64 → 32 → 16 stays visible in both towers.
      const count = paths === 'single' ? sample(units) : sample(units / 4, paths === 'twin' ? 6 : 5)
      const groups =
        paths === 'twin'
          ? [count, count]
          : paths === 'tasks'
            ? [count, count, count]
            : paths === 'fm'
              ? [1, 1, count]
              : paths === 'cross'
                ? [1, count]
                : [count]
      add(
        `hidden-${i}`,
        (paths === 'twin' ? '双塔' : '隐藏层') + ' ' + (i + 1),
        show(units) + ' 单元',
        groups,
      )
    })
  }
  const t = p.torch
  const f = p.forest
  if (isTorch(key)) {
    if (!t) return rows
    const a = architecture(key)
    const twin = a.temperature || key === 'torch_esmm'
    const taskGroups = key === 'torch_stem' || key === 'torch_hinet'
    if (a.temperature)
      add(
        'sequence_length',
        '历史/目录',
        '历史 ' + show(t.sequence_length) + ' 步',
        [sample(t.sequence_length, 4), 3],
        'vector',
      )
    else if (a.sequence)
      add(
        'sequence_length',
        '历史序列',
        show(t.sequence_length) + ' 步',
        [sample(t.sequence_length)],
        'vector',
      )
    if (a.scene)
      add(
        'scene_index',
        '场景嵌入',
        t.scene_index < 0 ? '待选择' : '第 ' + (t.scene_index + 1) + ' 列',
        [3],
        'vector',
        t.scene_index < 0,
      )
    if (a.recommendation) {
      const n = sample(t.embedding_dim, 4)
      add(
        'embedding_dim',
        a.temperature
          ? '主体/物品塔'
          : key === 'torch_stem'
            ? '共享/专属嵌入'
            : key === 'torch_hinet'
              ? '三路场景融合'
              : key === 'torch_llm4rec'
                ? '行为投影'
                : '特征嵌入',
        show(t.embedding_dim) + ' 维',
        a.temperature ? [n, n] : taskGroups ? [n, n, n] : [sample(t.embedding_dim)],
        'vector',
      )
    }
    if (key === 'torch_llm4rec') add('dropout', '软提示投影', 'Drop ' + show(t.dropout), [4], 'gate')
    if (key === 'torch_gru4rec' || key === 'torch_hgru')
      add('dropout', '会话 GRU', 'Drop ' + show(t.dropout), [4], 'gate')
    if (key === 'torch_hgru')
      add('session_gap_minutes', '跨会话 GRU', show(t.session_gap_minutes) + ' 分钟', [3], 'gate')
    if (key === 'torch_din' || key === 'torch_dien')
      add(
        'dropout',
        key === 'torch_din' ? '目标注意力' : '兴趣演化 GRU',
        'Drop ' + show(t.dropout),
        [4],
        'gate',
      )
    if (a.attention) {
      add(
        'heads',
        key === 'torch_bert4rec' ? '双向注意力' : key === 'torch_hstu' ? '因果聚合' : '因果注意力',
        show(t.heads) + ' 头',
        [Math.max(1, Math.min(8, t.heads || 1))],
        'gate',
      )
      add(
        'layers',
        key === 'torch_hstu' ? '门控残差' : '编码器堆叠',
        show(t.layers) + ' 层',
        [Math.max(1, Math.min(4, t.layers || 1))],
        'vector',
      )
    }
    if (key === 'torch_wukong') {
      const blocks = Math.max(1, Math.min(4, t.layers || 1))
      add('layers', '交互 / 压缩', show(t.layers) + ' 层', [blocks, blocks], 'gate')
    }
    if (key === 'torch_dcn') add('layers', '交叉 / 深层', show(t.layers) + ' 次交叉', [1, 4], 'gate')
    if (key === 'torch_wide_deep') add('dropout', '线性 / 深层', 'Drop ' + show(t.dropout), [1, 4], 'gate')
    if (key === 'torch_deepfm') add('dropout', '线性/FM/深层', 'Drop ' + show(t.dropout), [1, 1, 3], 'gate')
    if (a.experts) {
      const count = Math.max(1, Math.min(taskGroups ? 5 : 8, t.experts || 1))
      add(
        'experts',
        key === 'torch_ple' ? '分层专家' : taskGroups ? '共享/专属专家' : '共享专家',
        show(t.experts) + (key === 'torch_mmoe' ? ' 个' : ' 个 / 组'),
        taskGroups ? [count, count, count] : [count],
        'gate',
      )
    }
    if (a.hidden)
      dense(
        twin
          ? 'twin'
          : taskGroups
            ? 'tasks'
            : key === 'torch_deepfm'
              ? 'fm'
              : ['torch_dcn', 'torch_wide_deep'].includes(key)
                ? 'cross'
                : 'single',
      )
    if (a.temperature) add('temperature', '向量点积', 'τ ' + show(t.temperature), [1], 'gate')
    if (key === 'torch_joint') add('dropout', '联合精排', 'Drop ' + show(t.dropout), [4])
    if (a.secondary) {
      add(
        'secondary_version',
        key === 'torch_esmm' ? '点击/联合事件' : '双目标预测',
        t.secondary_version ? '已绑定' : '待选次目标',
        [1, 1],
        'gate',
        !t.secondary_version,
      )
      add('utility', '目标融合', '权重 ' + show(t.utility), [1])
    } else if (a.retrieval) {
      add('negative_ratio', 'BPR 负采样', '1 ∶ ' + show(p.negative_ratio), [1])
      if (key === 'torch_generative')
        add('pool', '分组 → 物品', show(p.pool) + ' 候选', [sample(p.pool)], 'rank')
      if (key === 'torch_llm4rec') add('pool', '目录检索', show(p.pool) + ' 候选', [sample(p.pool)], 'rank')
    } else if (a.regression) add('loss', '回归输出', p.loss.toUpperCase(), [1])
    else add('threshold', '正类概率', '阈值 ' + show(p.threshold), [1])
  } else if (f) {
    if (key === 'forest_regressor')
      add('column_fraction', '特征采样', '抽列 ' + show(f.column_fraction), [6], 'vector')
    add('trees', '树集合', show(f.trees) + ' 棵', [3], 'tree')
    add('depth', '分裂深度', '≤ ' + show(f.depth), [6], 'tree')
    if (key === 'isolation_forest') {
      add('max_samples', '隔离路径', '≤ ' + show(f.max_samples) + ' 行', [12], 'tree')
      add('contamination', '异常判定', '比例 ' + show(f.contamination), [1])
    } else {
      add('min_leaf', '叶节点', '≥ ' + show(f.min_leaf) + ' 行', [12], 'tree')
      if (key === 'forest_classifier') add('threshold', '平均概率', '阈值 ' + show(p.threshold), [1])
    }
  } else if (key === 'kmeans') {
    add('seed', '初始化', '种子 ' + show(p.seed), [8], 'vector')
    add(
      'clusters',
      '聚类中心',
      'K = ' + show(p.clusters),
      [Math.max(1, Math.min(8, p.clusters || 1))],
      'gate',
    )
    add('tolerance', '收敛判断', 'ε ' + show(p.tolerance), [1])
  } else if (key === 'correlation' || key === 'variance') {
    add('variance', '方差筛选', '> ' + show(p.variance), [7], 'vector')
    if (key === 'correlation') add('correlation', '相关性筛选', '< ' + show(p.correlation), [4], 'gate')
  } else if (['popular', 'content', 'itemcf', 'hybrid'].includes(key)) {
    const source = { popular: '正反馈热度', content: '分组偏好', itemcf: '余弦近邻', hybrid: '倒数排名融合' }[
      key
    ]
    add(
      'pool',
      source || '候选池',
      show(p.pool) + ' 候选',
      [sample(p.pool)],
      key === 'popular' ? 'rank' : 'vector',
    )
    if (grouped) add('group_limit', '分组限额', '≤ ' + show(p.group_limit) + ' / 类', [3], 'gate')
    add('top_k', '推荐输出', 'Top ' + show(p.top_k), [1])
  } else {
    if (p.hidden?.length) dense()
    else if (key === 'fm' || key === 'rank_fm')
      add(
        'factors',
        '二阶交互',
        show(p.factors) + ' 维',
        [Math.max(1, Math.min(8, p.factors || 1))],
        'vector',
      )
    else add('intercept', '线性加权', p.intercept ? '含截距' : '无截距', [6], 'vector')
    add('epochs', '迭代优化', '≤ ' + show(p.epochs) + ' 轮', [3], 'gate')
    if (key === 'linear') add('loss', '回归输出', p.loss.toUpperCase(), [1])
    else if (key.startsWith('rank_')) add('top_k', '概率排序', 'Top ' + show(p.top_k), [1])
    else add('threshold', '正类概率', '阈值 ' + show(p.threshold), [1])
  }
  return rows
}
