import { suggestedName } from './template'
import { configure, defaults, type Strategy } from './strategy'
import { sparkRolledBack, projectionInvalidated } from '../availability'
import type { Client, V2 } from '../../api/client'
import * as guard from '../../api/check-v2'
import type { Address } from '../../shared/hooks'

/** 作业编号是唯一恢复凭据。只沿服务端返回的依赖链读取，禁止按创建时间拼凑。 */
export type Chain = { dataset?: V2['Dataset']; model?: V2['Model']; build?: V2['Build'] }

export function latest(workspace: V2['Workspace']): Address | undefined {
  if (projectionInvalidated(workspace)) return undefined
  const jobs = workspace.recent_jobs
  // 服务端按登记顺序倒排，新批次不应被已经上线的旧名单覆盖。
  if (sparkRolledBack(workspace)) {
    const active = jobs.find((j) => j.status === 'running')
    if (active) return active
    if (workspace.publishable_id) return { kind: 'builds', id: workspace.publishable_id }
    return jobs[0]?.kind === 'builds' && jobs[0].status === 'ready' ? undefined : jobs[0]
  }
  const build = workspace.publishable_id ?? workspace.live.active_id
  return (
    jobs.find((j) => j.status === 'running') ?? jobs[0] ?? (build ? { kind: 'builds', id: build } : undefined)
  )
}

export function addressOf({ build, model, dataset }: Chain): Address | undefined {
  if (build) return { kind: 'builds', id: build.build_id }
  if (model) return { kind: 'models', id: model.model_id }
  if (dataset) return { kind: 'datasets', id: dataset.dataset_id }
}

export async function restoreChain(client: Client, job: Address, signal: AbortSignal): Promise<Chain> {
  const mismatch = new Error('作业与关联版本不一致，请刷新并核对已登记批次。')
  const build =
    job.kind === 'builds'
      ? await client.request('/v2/builds/' + encodeURIComponent(job.id), guard.Build, { signal })
      : undefined
  const modelID = job.kind === 'models' ? job.id : build?.model_id
  const model = modelID
    ? await client.request('/v2/models/' + encodeURIComponent(modelID), guard.Model, { signal })
    : undefined
  const dataID = job.kind === 'datasets' ? job.id : (model?.dataset_id ?? build?.dataset_id)
  const dataset = dataID
    ? await client.request('/v2/datasets/' + encodeURIComponent(dataID), guard.Dataset, { signal })
    : undefined
  if (
    (build && build.build_id !== job.id) ||
    model?.model_id !== modelID ||
    dataset?.dataset_id !== dataID ||
    (build?.dataset_id && build.dataset_id !== dataID) ||
    (model?.strategy &&
      build?.strategy &&
      (Object.keys(model.strategy) as (keyof Strategy)[]).some(
        (key) => model.strategy?.[key] !== build.strategy?.[key],
      ))
  )
    throw mismatch
  return { dataset, model, build }
}

export function fit(
  profile: V2['SparkWorkspace'],
  dataset: V2['Dataset'],
  strategy: Strategy = defaults(profile),
): V2['Fit'] {
  return {
    kind: 'production',
    plan: { ...configure(profile.plan, strategy), dataset_id: dataset.dataset_id },
    training_cutoff: profile.prepare.source.as_of,
    evaluation_k: strategy.top_k,
  }
}
export function predict(
  profile: V2['SparkWorkspace'],
  dataset: V2['Dataset'],
  model: V2['Model'],
): V2['Predict'] {
  return {
    model_id: model.model_id,
    dataset_id: dataset.dataset_id,
    as_of: profile.prepare.source.as_of,
    scenes: ['home'],
    top_k: model.strategy?.top_k ?? 20,
  }
}

export function phase({ dataset, model, build }: Chain, live: V2['Live']) {
  const active = build ?? model ?? dataset
  if (active?.status === 'invalidated') return 'invalidated'
  if (active?.status === 'failed' || active?.status === 'cancelled') return active.status
  if (build)
    return build.status === 'running'
      ? 'predicting'
      : live.active_id === build.build_id
        ? 'published'
        : 'predicted'
  if (model) return model.status === 'running' ? 'fitting' : (model.approval ?? 'pending')
  if (dataset) return dataset.status === 'running' ? 'preparing' : 'prepared'
  return 'initial'
}

export function furthest({ dataset, model, build }: Chain) {
  if (build || model?.approval === 'approved') return 4
  if (model?.status === 'ready') return 3
  if (model || dataset?.status === 'ready') return 2
  return 1
}

type SparkDraft = {
  chain: Chain
  step: number
  revision: number
  settings: Strategy
  preset: Strategy
  presetName: string
  name: string
  dirty: boolean
}
type Change =
  | { type: 'reset' }
  | { type: 'saved'; chain: Chain }
  | { type: 'visit'; step: number }
  | { type: 'name'; name: string }
  | { type: 'adjust'; settings: Strategy; name?: string }

/** 初始策略来自当前工作区登记计划，个人查询和授权编号不进入任务状态。 */
export function startDraft(profile: V2['SparkWorkspace']): SparkDraft {
  const preset = defaults(profile)
  const presetName = suggestedName(profile)
  return {
    presetName,
    name: presetName,
    chain: {},
    step: 0,
    revision: 0,
    settings: preset,
    preset,
    dirty: false,
  }
}

/** 切换算法只保留上游数据，保存或恢复只采用服务端的关联链和策略快照。 */
export function changeDraft(state: SparkDraft, change: Change): SparkDraft {
  const revision = state.revision + 1
  switch (change.type) {
    case 'name':
      return { ...state, name: change.name, dirty: true }
    case 'reset':
      return {
        ...state,
        name: state.presetName,
        step: 0,
        chain: {},
        settings: state.preset,
        dirty: false,
        revision,
      }
    case 'saved': {
      const chain = change.chain
      const settings = chain.build?.strategy ?? chain.model?.strategy ?? state.preset
      const name =
        chain.dataset?.dataset_id === state.chain.dataset?.dataset_id ? state.name : state.presetName
      return { ...state, name, step: furthest(chain), chain, settings, dirty: false, revision }
    }
    case 'visit':
      return { ...state, step: change.step }
    case 'adjust':
      if (state.chain.dataset?.status !== 'ready') return state
      return {
        ...state,
        step: 2,
        chain: { dataset: state.chain.dataset },
        settings: change.settings,
        name: change.name ?? state.name,
        dirty: true,
        revision,
      }
  }
}
