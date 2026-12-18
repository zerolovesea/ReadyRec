import type { V2 } from '../../api/client'
import { Course } from '../../api/check-v2'
import type { Address } from '../../shared/hooks'
import sample from '../../../../docs/reference/examples/course_home/task.json'

/** 演示批次只改执行位置。有效期与证据等级保持原样。 */
export function fixture(): V2['Course'] {
  const task = {
    ...sample,
    source: { ...sample.source, driver: 'local' },
    execution: { ...sample.execution, features: 'go' },
  }
  if (!Course(task)) throw new Error('课程模板与接口契约不符')
  return task
}

type State = {
  revision: number
  step: number
  dirty: boolean
  template: V2['Course']
  bound: boolean
  dataset?: V2['Dataset']
  model?: V2['Model']
  build?: V2['Build']
  job?: Address
}
type Action =
  | { type: 'step'; step: number }
  | { type: 'template'; template: V2['Course'] }
  | { type: 'plan'; plan: V2['Plan'] }
  | { type: 'limit'; k: number }
  | { type: 'reset' }
  | {
      type: 'load'
      revision: number
      job: Address
      dataset?: V2['Dataset']
      model?: V2['Model']
      build?: V2['Build']
      restoring?: boolean
    }

/** 只保留相互兼容的引用。刷新无法从 GET 恢复计划，需显式载入模板。 */
export function reduce(state: State, action: Action): State {
  const revision = state.revision + 1
  switch (action.type) {
    case 'reset':
      return { ...start(), revision }
    case 'step':
      return { ...state, step: action.step }
    case 'template':
      return {
        ...state,
        template: action.template,
        revision,
        bound: true,
        dirty: true,
        dataset: undefined,
        model: undefined,
        build: undefined,
        job: undefined,
      }
    case 'plan':
      return {
        ...state,
        revision,
        dirty: true,
        template: { ...state.template, model_plan: action.plan },
        model: undefined,
        build: undefined,
        job: state.dataset ? { kind: 'datasets', id: state.dataset.dataset_id } : undefined,
      }
    case 'limit':
      return {
        ...state,
        revision,
        dirty: true,
        template: { ...state.template, top_k: action.k },
        build: undefined,
        job: state.model ? { kind: 'models', id: state.model.model_id } : state.job,
      }
    case 'load': {
      if (state.revision !== action.revision) return state
      const { dataset, model, build, job } = action
      if ((build?.build_id ?? model?.model_id ?? dataset?.dataset_id) !== job.id) return state
      const step = build
        ? build.status === 'ready'
          ? 7
          : 6
        : model
          ? 5
          : dataset?.status === 'ready'
            ? 4
            : 3
      return {
        ...state,
        step,
        revision,
        job,
        dataset,
        model,
        build,
        bound: action.restoring ? false : state.bound,
        dirty: false,
      }
    }
  }
}

/** 初始草稿只使用仓库内脱敏样例。 */
export function start(): State {
  return { revision: 0, step: 0, template: fixture(), bound: true, dirty: false }
}
