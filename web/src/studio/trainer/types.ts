import type { components } from './contracts'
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
export type Config = Omit<components['schemas']['Config'], 'params' | 'algorithm'> & {
  algorithm: string
  params: Params
}
export type Run = Omit<components['schemas']['Run'], 'params'> & {
  params: Params
  forest_report?: ForestReport
  trials?: Trial[]
}
export type RunPage = Omit<components['schemas']['RunPage'], 'items'> & { items: Run[] }
export type Plan = Config & {
  forest_budget?: { samples: number; columns: number; nodes: number; visits: number }
  plan_id: string
  plan_digest: string
  counts: Record<string, number>
  columns: number
  task: string
  feature_name: string
}
export type Replay = components['schemas']['Replay']
export type OutcomeEvaluation = components['schemas']['OutcomeEvaluation']
