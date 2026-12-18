import type { V1 } from '../api/client'
import type { Address } from '../shared/hooks'

/** 同一数据快照允许多次调策略。修改来源时一并失效策略、名单和审核确认。 */
export type Goal = 'related' | 'interest' | 'next' | 'people'
/** 一份策略包覆盖默认及命名场景。 */
export type Rules = { strategy: V1['Strategy']; scenes?: V1['Scenes'] }
/** 只保存内存草稿和当前绑定，查询键不进入任务。 */
export type Draft = {
  revision: number
  step: number
  goal: Goal
  dirty: boolean
  spec: V1['DatasetSpec']
  rules?: Rules
  dataset?: V1['Dataset']
  build?: V1['Build']
  job?: Address
  imports: V1['Import'][]
}

/** 新任务默认只处理单表。 */
export function fresh(): Draft {
  const time = Math.floor(Date.now() / 60000) * 60000
  return {
    step: 0,
    revision: 0,
    goal: 'related',
    dirty: false,
    imports: [],
    spec: {
      inputs: [],
      mode: 'materialize',
      observed_at: new Date(time).toISOString(),
      valid_until: new Date(time + 7 * 86400000).toISOString(),
    },
  }
}

type Action =
  | { type: 'edit'; spec: V1['DatasetSpec']; goal?: Goal; table?: V1['Import'] }
  | { type: 'strategy'; rules: Rules }
  | { type: 'step'; step: number }
  | { type: 'received'; revision: number; dataset: V1['Dataset']; build?: V1['Build']; job: Address }
  | { type: 'clear' }

/** 输入编辑递增序号。旧请求即使先于新请求终态到达，也不能污染新任务。 */
export function reducer(state: Draft, action: Action): Draft {
  const revision = state.revision + 1
  switch (action.type) {
    case 'clear':
      return { ...fresh(), revision }
    case 'step':
      return { ...state, step: action.step }
    case 'edit':
      return {
        ...state,
        revision,
        dirty: true,
        job: undefined,
        rules: undefined,
        dataset: undefined,
        build: undefined,
        goal: action.goal ?? state.goal,
        spec: action.spec,
        step: 0,
        imports: action.table
          ? [action.table, ...state.imports.filter((i) => i.import_id !== action.table?.import_id)]
          : state.imports,
      }
    case 'strategy':
      return {
        ...state,
        revision,
        dirty: true,
        rules: action.rules,
        build: undefined,
        job: state.dataset ? { kind: 'datasets', id: state.dataset.dataset_id } : undefined,
        step: 1,
      }
    case 'received': {
      if (action.revision !== state.revision) return state
      const { dataset, build, job } = action
      if (
        (build?.build_id ?? dataset.dataset_id) !== job.id ||
        (build && build.dataset_id !== dataset.dataset_id)
      )
        return state
      const spec = dataset.mode === 'materialize' || !state.spec.inputs.length ? dataset.spec : state.spec
      const ready =
        dataset.mode === 'materialize' && dataset.status === 'ready' && !!dataset.spec.outputs?.catalog
      const goal = spec.outputs?.events
        ? 'next'
        : spec.outputs?.subjects
          ? spec.outputs.catalog
            ? 'interest'
            : 'people'
          : 'related'
      return {
        ...state,
        goal,
        spec,
        revision,
        dataset,
        build,
        job,
        dirty: dataset.mode !== 'materialize',
        step: build?.status === 'ready' ? 2 : ready ? 1 : 0,
        rules: build ? { strategy: build.strategy, scenes: build.scenes } : undefined,
      }
    }
  }
}
