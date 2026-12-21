import { quantity } from './model'

const names: Record<string, string> = {
  rows: '输入样本',
  epoch: '训练轮次',
  best_epoch: '最佳轮次',
  primary_loss: '主目标损失',
  parameters: '参数总量',
  lr: '学习率',
  elapsed_ms: '累计耗时',
  grad_norm: '梯度范数',
  gpu_memory_mb: 'GPU 显存',
  rows_per_second: '吞吐量',
  recall_at_k: '召回率@K',
  ndcg_at_k: '归一化折损增益@K',
  hit_at_k: '命中率@K',
  hr_at_k: '命中率@K',
  precision_at_k: '精确率@K',
  'model/threshold': '模型 · 异常阈值',
  trees: '树数',
  samples: '采样数',
  flag_rate: '异常标记率',
  mean_score: '平均异常分',
  p50: '异常分中位数',
  p95: '异常分 P95',
  min_score: '最低异常分',
  max_score: '最高异常分',
  review_count: '复核数',
  average_precision: '平均精确率',
  selected: '保留列数',
  retention: '保留率',
  subjects: '主体数',
  train_rows: '训练样本',
  valid_rows: '验证样本',
  test_rows: '测试样本',
  result_rows: '结果明细',
  short: '短名单',
  empty: '空名单',
  features_ms: '特征耗时',
  fit_ms: '训练耗时',
  predict_ms: '推理耗时',
  total_ms: '总耗时',
  executor_cpu_ms: '执行器 CPU 时间',
  max_task_ms: '最慢任务',
  mean_task_ms: '平均任务耗时',
  tasks: '任务数',
  retries: '重试次数',
  spill_bytes: '磁盘溢写',
  peak_execution_memory_bytes: '执行内存峰值',
  peak_heap_bytes: '堆内存峰值',
  shuffle_read_bytes: '混洗读取',
  shuffle_write_bytes: '混洗写入',
  'index/items': '索引物品数',
  'index/users': '索引主体数',
  'index/subjects': '索引主体数',
  dimensions: '输入维度',
  input_width: '输入宽度',
  epochs: '迭代次数',
  positives: '正样本',
  negatives: '负样本',
  actual_ratio: '负正样本比',
  brier: '布里尔分数 Brier',
  ece: '期望校准误差 ECE',
  labeled: '有效标签数',
  maturity: '标签成熟率',
  excluded: '排除主体',
  weight: '样本权重和',
  loss: '损失',
  logloss: '对数损失',
  ks: 'KS',
  inertia: '簇内平方和',
  shift: '中心位移',
  observed_clusters: '观测簇数',
  silhouette_rows: '轮廓评估样本',
  silhouette: '轮廓系数',
  'model/trees': '保留树数',
  'model/valid_loss': '最佳验证损失',
  auc: '曲线下面积 AUC',
  aupr: 'PR AUC',
  ranked: '进入排名',
  training_rows: '训练样本',
  gauc: '分组 AUC',
  f1: 'F1 分数',
  accuracy: '准确率',
  tp: '真正例',
  tn: '真负例',
  fp: '假正例',
  fn: '假负例',
  precision: '精确率',
  recall: '召回率',
  coverage: '物品覆盖率',
  hr: '命中率',
  map: '平均精度均值',
  mrr: '平均倒数排名',
  ndcg: '归一化折损增益',
  mae: '平均绝对误差',
  mse: '均方误差',
  rmse: '均方根误差',
  r2: '决定系数',
}
const stages: Record<string, string> = {
  train: '训练',
  valid: '验证',
  test: '测试',
  deliver: '交付',
  check: '回查',
}
export function caption(key: string): string {
  const [, part = '', name = key, n = ''] =
    key.match(/^(?:(train|valid|test)\/|(?!.*\/))([^@]+)(@\d+)?$/) || []
  if (part && name.startsWith('secondary/')) return stages[part] + ' · 次目标 · ' + caption(name.slice(10))
  const selected = name.match(/^selected_(\d+)$/)
  if (selected) return '训练 · 第 ' + (Number(selected[1]) + 1) + ' 列保留标记'
  const step = key.match(/^(deliver|check)_(.*)$/)
  if (step) return stages[step[1]] + ' · ' + (names[step[2]] ?? step[2])
  return (part ? stages[part] + ' · ' : '') + (name === 'rows' && part ? '样本数' : (names[name] ?? name)) + n
}
const rounded = (n: number, places = 3) => Number(n.toFixed(places)).toString()
export function display(key: string, value?: number) {
  if (value == null || !Number.isFinite(value)) return '—'
  if (key.endsWith('gpu_memory_mb')) return quantity(Number(value.toFixed(2))) + ' MiB'
  if (key.endsWith('rows_per_second')) return quantity(Math.round(value)) + ' 行/秒'
  if (key.endsWith('_bytes')) return rounded(value / 1e6, 2) + ' MB'
  if (key.endsWith('_ms')) {
    const ms = Math.round(value)
    const h = Math.floor(ms / 3600000),
      m = Math.floor(ms / 60000) % 60
    return (h ? h + ' 时 ' : '') + (m || h ? m + ' 分 ' : '') + rounded((ms % 60000) / 1000) + ' 秒'
  }
  if (
    /\/(hr|precision|accuracy|recall|coverage|retention|flag_rate|average_precision|maturity)(@\d+)?$/.test(
      key,
    )
  )
    return rounded(value * 100, 2) + '%'
  if (Number.isInteger(value)) return quantity(value)
  return Number(value.toPrecision(5)).toString()
}
export function raw(key: string, v: number) {
  return String(v) + (key.endsWith('_bytes') ? ' B' : key.endsWith('_ms') ? ' ms' : '')
}

export function priority(keys: string[]) {
  const order = [
    'flag_rate',
    'average_precision',
    'ndcg_at_k',
    'recall_at_k',
    'ndcg',
    'recall',
    'hr',
    'coverage',
    'auc',
    'accuracy',
    'precision',
    'f1',
    'rmse',
    'mae',
    'r2',
    'mse',
    'map',
    'mrr',
    'loss',
  ]
  const rank = (key: string) => {
    const [part, name] = key.split('/')
    const n = order.indexOf(name?.split('@')[0])
    if (n !== -1 && (part === 'test' || part === 'valid')) return n + (part === 'test' ? 0 : 100)
    const fixed = [
      'train/selected',
      'train/retention',
      'train/loss',
      'fit_ms',
      'features_ms',
      'predict_ms',
      'total_ms',
      'subjects',
      'result_rows',
      'short',
      'empty',
      'rows',
      'train_rows',
      'valid_rows',
      'test_rows',
      'peak_heap_bytes',
      'spill_bytes',
    ].indexOf(key)
    return fixed < 0 ? 1000 : 200 + fixed
  }
  return [...keys].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
}
export function overview(keys: string[]) {
  const main = priority(keys.filter((k) => !k.startsWith('train/selected_')))
  const quality = main.filter((k) => k.startsWith('test/') || k.startsWith('valid/')).slice(0, 4)
  const cost = ['features_ms', 'fit_ms', 'predict_ms', 'total_ms', 'train/loss']
    .filter((k) => keys.includes(k))
    .slice(0, 4)
  const sizes = ['subjects', 'result_rows', 'short', 'empty'].filter((k) => keys.includes(k))
  return [...new Set([...quality, ...cost, ...sizes, ...main])].slice(0, sizes.length ? 12 : 8)
}

const abbreviations: Record<string, string> = {
  auc: 'AUC',
  gauc: '分组 AUC',
  f1: 'F1',
  ks: 'KS',
  ndcg: 'NDCG',
  map: 'MAP',
  mrr: 'MRR',
  rmse: 'RMSE',
  mae: 'MAE',
  mse: 'MSE',
  r2: 'R²',
  logloss: 'Log Loss',
}
export function metricLabel(key: string): string {
  const name = key.replace(/^(train|valid|test)\//, '')
  if (name.startsWith('secondary/')) return '次目标 · ' + metricLabel(name.slice(10))
  const [base, k] = name.split('@')
  if (abbreviations[base]) return abbreviations[base] + (k ? '@' + k : '')
  return caption(key).replace(/^(训练|验证|测试|模型) · /, '')
}
