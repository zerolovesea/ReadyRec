export type SearchSpec = {
  method: 'grid' | 'random'
  metric: 'loss' | 'auc' | 'rmse'
  budget: number
  seed: number
  rates: number[]
  penalties: number[]
}
export type Trial = {
  id: string
  rate: number
  l2: number
  metric: string
  value: number | null
  state: string
}
export type ForestOptions = {
  trees: number
  depth: number
  min_leaf: number
  row_fraction: number
  max_samples: number
  column_fraction: number
  bootstrap: boolean
  patience: number
  permutation: boolean
  contamination: number
  review_budget: number
}
export type ForestReport = {
  built: number
  retained: number
  samples: number
  columns: number
  leaves: number
  importance?: { name: string; gain: number; permutation?: number }[]
  cutoff?: number
  pr?: { threshold: number; precision: number; recall: number }[]
}
export type Params = {
  torch?: import('./torch').TorchParams
  hidden?: number[]
  forest?: ForestOptions
  factors?: number
  clusters?: number
  search?: SearchSpec
  top_k: number
  group_limit: number
  pool: number
  timeout: number
  epochs: number
  learning_rate: number
  l2: number
  tolerance: number
  threshold: number
  loss: string
  positive_weight: number
  negative_ratio: number
  seed: number
  variance: number
  correlation: number
  selector: string
  huber: number
  intercept: boolean
  routes: string[]
}
export type Config = {
  name: string
  version_name: string
  algorithm: string
  feature_version: string
  params: Params
}
export type Run = Config & {
  forest_report?: ForestReport
  trials?: Trial[]
  best_trial?: string
  id: string
  task: string
  state: string
  feature_name: string
  snapshot_id: string
  signature: string
  digest: string
  created_at: string
  updated_at: string
  approval: string
  error: string
  approved: boolean
  top_k: number
  group_limit: number
  revision: number
  metrics: Record<string, number[]>
  elapsed_us?: Record<string, number[]>
  logs: string[]
  selected: string[]
  decisions: { decision: string; reason: string; at: string }[]
  counts: Record<string, number>
  cohort: string
}
export type Plan = Config & {
  forest_budget?: { samples: number; columns: number; nodes: number; visits: number }
  plan_id: string
  plan_digest: string
  counts: Record<string, number>
  columns: number
  task: string
  feature_name: string
}
export type Replay = {
  id: string
  run_id: string
  feature_version: string
  feature_name: string
  created_at: string
  rows: number
  metrics: Record<string, number>
}
