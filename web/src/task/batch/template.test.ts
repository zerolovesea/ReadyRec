import { expect, it } from 'vitest'
import { Course, Workspace } from '../../api/check-v2'
import task from '../../../../docs/reference/examples/course_home/warehouse-task.json'
import { createTask, readTask, importTask, suggestedName } from './template'
import { defaults } from './strategy'
import { changeDraft, startDraft } from './chain'

function profile() {
  const { source, features, samples, execution, model_plan: plan } = task
  const workspace = {
    spark: {
      name: '课程推荐',
      queue: 'offline',
      purpose: 'public_replay',
      plan,
      prepare: { source, features, samples, execution },
      sink_id: 'replay',
      business_date: '2026-12-01',
    },
    live: {
      active_id: null,
      catalog_id: null,
      previous_id: null,
      enabled: false,
      generation: 0,
      valid_until: null,
    },
    publishable_id: null,
    pending_delivery_ids: [],
    recent_deliveries: [],
    recent_jobs: [],
  }
  if (!Workspace(workspace) || !workspace.spark) throw new Error('工作区测试配置不符合契约')
  return workspace.spark
}

it.each(['hybrid', 'content', 'item_cf', 'popular'] as const)(
  '模板 %s 导出可回读，保留受管字段和占位符',
  (algorithm) => {
    const managed = profile()
    const settings = {
      ...defaults(managed),
      algorithm,
      top_k: 3,
      max_sessions: 2,
      pool_size: 10,
      max_per_group: 3,
      cf_limit: 7,
      content_limit: 16,
      fallback_limit: 7,
    }
    const name = 'course_home'
    const model = createTask(managed, { name, settings })
    expect(Course(model)).toBe(true)
    expect(model.output).toEqual({
      sink_id: 'replay',
      mode: 'append',
      by: 'subject',
      business_date: managed.business_date,
    })
    expect(model.schedule).toEqual(task.schedule)
    expect(model.model_plan.dataset_id).toEqual(task.model_plan.dataset_id)
    const reversed = Object.fromEntries(Object.entries(model).reverse())
    const restored = readTask(managed, JSON.stringify(reversed, null, 2))
    expect(Object.keys(restored).sort()).toEqual(['name', 'settings'])
    expect(restored.settings.algorithm).toBe(algorithm)
    expect(createTask(managed, restored)).toEqual(model)
    const draft = startDraft(managed)
    expect(suggestedName(managed)).toBe('course_home_20261201')
    const next = changeDraft(
      {
        ...draft,
        chain: { dataset: { dataset_id: 'actual', status: 'ready', stage: 'ready', progress: 100 } },
      },
      { type: 'adjust', ...restored },
    )
    expect(next.chain.dataset?.dataset_id).toBe('actual')
    expect(next.name).toBe(name)
    expect(next.settings.top_k).toBe(3)
  },
)

it('拒绝跨批次、错误召回、额外命令、非法名称、重复字段，保留原配置', () => {
  const managed = profile()
  const model = createTask(managed, { name: 'course_home', settings: defaults(managed) })
  const base = JSON.stringify(model)
  const sourceSnapshot = JSON.stringify(managed)
  const scene = model.model_plan.scenes.home
  const bad = [
    { ...model, name: '../../test' },
    { ...model, name: 'a'.repeat(129) },
    { ...model, extra: 'forbidden' },
    { ...model, source: { ...model.source, batch_id: 'other' } },
    { ...model, scene: 'other' },
    { ...model, execution: { ...model.execution, buckets: 1 } },
    { ...model, output: { ...model.output, mode: 'upsert' } },
    { ...model, output: { ...model.output, sink_id: 'other' } },
    { ...model, output: { ...model.output, business_date: '2026-12-02' } },
    { ...model, schedule: { ...model.schedule, refresh_at: '03:00' } },
    { ...model, model_plan: { ...model.model_plan, dataset_id: 'other' } },
    {
      ...model,
      model_plan: { ...model.model_plan, history: { ...model.model_plan.history, max_sessions: 6 } },
    },
    ...[
      { recall: ['semantic_id'] },
      { recall: ['popular'], recall_limits: [1] },
      { recall_limits: [12] },
      { recall: [{ name: 'item_cf', version: 1, params: { command: 'forbidden' } }, 'content'] },
      { pool_size: 1 },
      { fallback_limit: undefined },
    ].map((extra) => ({
      ...model,
      model_plan: { ...model.model_plan, scenes: { home: { ...scene, ...extra } } },
    })),
  ]
  for (const value of bad) expect(() => readTask(managed, JSON.stringify(value))).toThrow()
  expect(() => readTask(managed, base.replace('"top_k":20', String.raw`"top_\u006b":1,"top_k":20`))).toThrow(
    '重复字段',
  )
  expect(() => readTask(managed, '{"partial"')).toThrow('JSON')
  expect(JSON.stringify(managed)).toBe(sourceSnapshot)
})

it('读取前拒绝超出 1 MiB 的模板', async () => {
  await expect(
    importTask(profile(), new File(['x'.repeat(1024 * 1024 + 1)], 'too-big.json')),
  ).rejects.toThrow('1 MiB')
})
