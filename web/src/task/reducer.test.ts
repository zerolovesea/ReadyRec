import { expect, it } from 'vitest'
import { fresh, reducer } from './reducer'
import { start, reduce } from './batch/state'
import type { V1, V2 } from '../api/client'

it('只接纳本次编辑序号及任务编号对应的回包', () => {
  const original = fresh()
  const next = reducer(original, { type: 'edit', spec: original.spec })
  const dataset: V1['Dataset'] = {
    dataset_id: 'd1',
    mode: 'materialize',
    status: 'running',
    spec: original.spec,
    progress: 20,
    error: null,
  }
  const job = { kind: 'datasets', id: 'd1' } as const
  expect(reducer(next, { type: 'received', dataset, job, revision: 0 })).toBe(next)
  expect(reducer(next, { type: 'received', dataset, job: { ...job, id: 'd2' }, revision: 1 })).toBe(next)
  expect(reducer(next, { type: 'received', dataset, job, revision: 1 }).dataset).toBe(dataset)
})

it('只改 K 保留模型，修改召回丢弃模型，修改来源失效全部下游', () => {
  const dataset: V2['Dataset'] = { dataset_id: 'ds', stage: 'done', status: 'ready', progress: 100 }
  const model: V2['Model'] = { model_id: 'm', stage: 'done', status: 'ready', progress: 100 }
  const build: V2['Build'] = { build_id: 'b', stage: 'done', status: 'ready', progress: 100 }
  const prior = { ...start(), dataset, model, build }
  const limit = reduce(prior, { type: 'limit', k: 5 })
  expect(limit.build).toBeUndefined()
  expect(limit.model).toBe(model)
  const plan = reduce(limit, { type: 'plan', plan: prior.template.model_plan })
  expect(plan.model).toBeUndefined()
  expect(plan.dataset).toBe(dataset)
  expect(reduce(prior, { type: 'template', template: prior.template }).dataset).toBeUndefined()
})
