import { chooseOption } from '../../shared/choice.test-utils'
import { configure, defaults, limits } from './strategy'
import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import template from '../../../../docs/reference/examples/course_home/warehouse-task.json'
import { Client, type V2 } from '../../api/client'
import * as guard from '../../api/check-v2'
import { sparkRolledBack } from '../availability'
import { ConfirmProvider } from '../../shared/Confirm'
import { Spark } from './Spark'
import { latest, restoreChain } from './chain'

const { features, samples, source, execution, model_plan: plan } = template
const digest = 'a'.repeat(64)
const ready = { status: 'ready', stage: 'ready', progress: 100 }
const dataset = {
  ...ready,
  dataset_id: 'snapshot',
  digest,
  feature_digest: digest,
  counts: { targets: 11 },
  source,
}
const model = {
  ...ready,
  dataset_id: dataset.dataset_id,
  model_id: 'fit',
  kind: 'production',
  approval: 'approved',
  digest,
  feature_digest: digest,
  training_digest: digest,
  training_cutoff: source.as_of,
  artifact_counts: { neighbors: 4 },
  report: {},
}
const build = {
  ...ready,
  build_id: 'deployed',
  dataset_id: dataset.dataset_id,
  model_id: model.model_id,
  catalog_digest: digest,
  catalog_complete: true,
  coverage: [{ scene: 'home', processed: 11, nonempty: 11, empty: 0, short: 0, cold: 3, rows: 220 }],
}

function fixture(recent: V2['Workspace']['recent_jobs']) {
  const ws = {
    spark: {
      name: 'course',
      queue: 'offline',
      purpose: 'public_replay',
      prepare: { source, features, samples, execution },
      plan,
      sink_id: 'replay',
      business_date: '2026-11-30',
    },
    recent_jobs: recent,
    publishable_id: null,
    pending_delivery_ids: [],
    recent_deliveries: [],
    live: {
      generation: 2,
      active_id: 'deployed',
      enabled: true,
      previous_id: null,
      catalog_id: 'deployed',
      valid_until: source.valid_until,
    },
  }
  if (!guard.Workspace(ws) || !ws.spark) throw new Error('测试工作区不符合接口')
  return ws
}

function backend(extra: Record<string, object> = {}) {
  const resources: Record<string, object> = {
    '/v2/builds/deployed': build,
    '/v2/models/fit': model,
    '/v2/datasets/snapshot': dataset,
    ...extra,
  }
  const changes: unknown[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (path: string, opts: RequestInit) => {
      if (typeof opts.body === 'string') changes.push(JSON.parse(opts.body))
      const item = resources[path]
      if (!item) throw new Error('意料之外的请求')
      return Response.json(item)
    }),
  )
  return { client: new Client('local', () => {}), changes }
}
const ongoing = { status: 'running', progress: 25 }
function open(ws: ReturnType<typeof fixture>, client: Client) {
  history.replaceState(
    null,
    '',
    '/?protocol=v2&job=' + ws.recent_jobs[0].kind + '&id=' + ws.recent_jobs[0].id,
  )
  render(
    <Spark
      workspace={ws}
      profile={ws.spark}
      client={client}
      refresh={() => {}}
      discovery={{ sinks: [], models: [], sources: [] }}
      samples={[]}
    />,
  )
  return userEvent.setup()
}
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  history.replaceState(null, '', '/')
})

it('恢复旧版后可以用登记配置重新开始，保留已发布名单且不自动提交', async () => {
  const ws = fixture([{ kind: 'builds', id: 'deployed', status: 'ready' }])
  const { client, changes } = backend({
    '/v2/datasets': { ...ongoing, stage: 'prepare', dataset_id: 'next' },
  })
  const user = open(ws, client)
  await screen.findByText('名单覆盖')
  await user.click(screen.getByRole('button', { name: '新建任务' }))
  expect(location.search).toBe('')
  expect(changes).toEqual([])
  await user.click(screen.getByRole('button', { name: '核对特征' }))
  await user.click(screen.getByRole('button', { name: '提交数据准备' }))
  await screen.findByRole('progressbar', { name: '作业阶段进度' })
  expect(changes).toEqual([ws.spark.prepare])
  expect(ws.live.active_id).toBe('deployed')
  expect(screen.getByText(/YARN 实时进度/)).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '运维' }))
  expect(screen.queryByText('停荐与撤回')).toBeNull()
})

it.each(['failed', 'cancelled'] as const)(
  '刷新后恢复 %s 推理关联的获批模型，手动重试只重新预测',
  async (status) => {
    const ws = fixture([
      { kind: 'builds', id: 'new', status },
      { kind: 'builds', id: 'deployed', status: 'ready' },
    ])
    const { client, changes } = backend({
      '/v2/builds/new': {
        status,
        stage: 'predict',
        progress: 55,
        dataset_id: 'snapshot',
        model_id: 'fit',
        build_id: 'new',
        ...(status === 'failed' ? { error: { code: 'SPARK_FAILED', message: '检查作业', issues: [] } } : {}),
      },
      '/v2/predictions': {
        ...ongoing,
        stage: 'predict',
        build_id: 'retry',
        dataset_id: 'snapshot',
        model_id: 'fit',
      },
    })
    expect(latest(ws)?.id).toBe('new')
    const user = open(ws, client)
    const retry = await screen.findByRole('button', { name: '重试批量推理' })
    expect(changes).toEqual([])
    await user.click(retry)
    await screen.findByRole('progressbar')
    expect(changes).toEqual([
      { dataset_id: 'snapshot', model_id: 'fit', top_k: 20, scenes: ['home'], as_of: source.as_of },
    ])
    expect(screen.getByText('批量推理 · 25%')).toBeTruthy()
  },
)

it('作业快照与获批模型引用不一致时拒绝自动拼接', async () => {
  const { client, changes } = backend({ '/v2/builds/deployed': { ...build, dataset_id: 'other' } })
  await expect(
    restoreChain(client, { kind: 'builds', id: 'deployed' }, new AbortController().signal),
  ).rejects.toThrow('关联版本不一致')
  expect(changes).toEqual([])
})

it('取消运行中的训练，等服务端终态后才能重试原快照', async () => {
  const ws = fixture([{ kind: 'models', id: 'training', status: 'running' }])
  const client = new Client('test', () => {})
  const progress = { ...ongoing, stage: 'fit', model_id: 'training', dataset_id: 'snapshot' }
  let cancelled = false
  const body: unknown[] = []
  vi.stubGlobal('fetch', async (path: string, opts: RequestInit) => {
    if (path === '/v2/datasets/snapshot') return Response.json(dataset)
    if (path === '/v2/models/training/cancel' && opts.method === 'POST') {
      cancelled = true
      return Response.json(progress)
    }
    if (path === '/v2/models' && opts.method === 'POST') {
      body.push(JSON.parse(String(opts.body)))
      return Response.json({ ...progress, model_id: 'retry' })
    }
    if (path !== '/v2/models/training') throw new Error('未知请求')
    return Response.json(cancelled ? { ...progress, status: 'cancelled' } : progress)
  })
  const user = open(ws, client)
  await user.click(await screen.findByRole('button', { name: '取消任务' }))
  const pending = await screen.findByRole('button', { name: '等待取消' })
  expect(pending.hasAttribute('disabled')).toBe(true)
  const retry = await screen.findByRole('button', { name: '重试模型训练' }, { timeout: 4500 })
  expect(body).toEqual([])
  await user.click(retry)
  await screen.findByRole('button', { name: '取消任务' })
  expect(body).toEqual([
    {
      kind: 'production',
      plan: { ...plan, dataset_id: 'snapshot' },
      training_cutoff: source.as_of,
      evaluation_k: 20,
    },
  ])
}, 8000)

function rollbackFixture(candidate = false) {
  const current = fixture([{ kind: 'builds', id: 'deployed', status: 'ready' }])
  const workspace: V2['Workspace'] = {
    ...current,
    publishable_id: candidate ? 'replacement' : null,
    live: { ...current.live, active_id: 'previous', catalog_id: 'deployed', enabled: false, generation: 3 },
    recent_jobs: [...current.recent_jobs, { kind: 'builds', id: 'previous', status: 'ready' }],
  }
  if (candidate) workspace.recent_jobs.unshift({ kind: 'builds', id: 'replacement', status: 'ready' })
  return { ...workspace, spark: current.spark }
}

it('回退后只保留最新目录和历史说明，旧地址不可预览、恢复或交付', async () => {
  const ws = rollbackFixture()
  expect(latest(ws)).toBeUndefined()
  expect(sparkRolledBack({ ...ws, spark: undefined })).toBe(false)
  const { client, changes } = backend({ '/v2/builds/previous': { ...build, build_id: 'previous' } })
  const user = userEvent.setup()
  history.replaceState(null, '', '/?protocol=v2&job=builds&id=previous')
  render(
    <Spark
      workspace={ws}
      profile={ws.spark}
      client={client}
      refresh={() => {}}
      discovery={{
        sinks: [
          {
            sink_id: 'replay',
            by: ['subject'],
            modes: ['append'],
            scenes: ['home'],
            driver: 'local',
            max_k: 20,
          },
        ],
        models: [],
        sources: [],
      }}
      samples={[]}
    />,
  )
  await screen.findByText('历史名单 · 已停用')
  expect(screen.queryByRole('button', { name: '查结果' })).toBeNull()
  expect(screen.queryByRole('button', { name: '确认发布' })).toBeNull()
  expect(screen.queryByRole('button', { name: '前往交付与回执' })).toBeNull()
  await user.click(screen.getByRole('button', { name: '运维' }))
  expect(screen.queryByRole('button', { name: '恢复' })).toBeNull()
  expect(screen.queryByRole('button', { name: '回退' })).toBeNull()
  expect(screen.queryByText('交付到授权目标')).toBeNull()
  expect(screen.getByText('最新目录 · 第 3 代')).toBeTruthy()
  expect(screen.getByText('deployed')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '总览' }))
  expect(screen.getByText('已回退 · 停用')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /线上版本/ })).toBeNull()
  await user.click(screen.getByRole('button', { name: '版本' }))
  expect(screen.getByRole('button', { name: /previous/ }).hasAttribute('disabled')).toBe(true)
  expect(screen.getByRole('button', { name: /deployed/ }).hasAttribute('disabled')).toBe(true)
  await user.click(screen.getByRole('button', { name: '准备新名单' }))
  expect(screen.getByRole('button', { name: '核对特征' })).toBeTruthy()
  expect(changes).toEqual([])
})

it('回退后仅预览新名单，发布仍保持暂停，单独确认恢复才能开始交付', async () => {
  const ws = rollbackFixture(true)
  const replacement = { ...build, build_id: 'replacement' }
  const paused = {
    ...ws.live,
    active_id: 'replacement',
    catalog_id: 'replacement',
    enabled: false,
    generation: 4,
  }
  const resumed = { ...paused, enabled: true, generation: 5 }
  const { client, changes } = backend({
    '/v2/builds/replacement': replacement,
    '/v2/previews': {
      build_id: 'replacement',
      items: [{ rank: 1, item_id: 'item', reason: 'ITEM_CF' }],
      reasons: [],
    },
    '/v2/live': paused,
  })
  const prevShow = HTMLDialogElement.prototype.showModal
  const prevClose = HTMLDialogElement.prototype.close
  HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close = function () {
    this.removeAttribute('open')
  }
  try {
    const user = userEvent.setup()
    const app = (workspace: V2['Workspace']) => (
      <ConfirmProvider>
        <Spark
          workspace={workspace}
          profile={ws.spark}
          client={client}
          refresh={() => {}}
          discovery={{
            sinks: [
              {
                sink_id: 'replay',
                by: ['subject'],
                modes: ['append'],
                scenes: ['home'],
                driver: 'local',
                max_k: 20,
              },
            ],
            models: [],
            sources: [],
          }}
          samples={[]}
        />
      </ConfirmProvider>
    )
    const { rerender } = render(app(ws))
    await user.click(await screen.findByRole('button', { name: '核对新名单' }))
    await user.type(await screen.findByLabelText('查询内容'), 'test')
    await user.click(screen.getByRole('button', { name: '查结果' }))
    await screen.findByText('相似学习记录')
    expect(changes).toEqual([{ scene: 'home', subject_id: 'test', build_id: 'replacement', top_k: 3 }])
    expect(vi.mocked(fetch).mock.calls.map((call) => call[0])).not.toContain('/v2/builds/previous')
    expect(screen.getByText(/发布新名单后仍将保持暂停/)).toBeTruthy()
    await user.click(screen.getByLabelText(/这是完整目录/))
    await user.click(screen.getByRole('button', { name: '确认发布' }))
    expect(changes[1]).toEqual({
      action: 'publish',
      build_id: 'replacement',
      confirmed_catalog_digest: digest,
      expected_generation: 3,
    })
    rerender(app({ ...ws, publishable_id: null, live: paused }))
    expect(await screen.findByText(/版本已切换，仍暂停/)).toBeTruthy()
    await user.click(screen.getByRole('button', { name: '前往运维恢复' }))
    expect(screen.queryByText('交付到授权目标')).toBeNull()
    await user.click(screen.getByRole('button', { name: '恢复' }))
    expect(changes).toHaveLength(2)
    await user.click(screen.getByRole('button', { name: '确认恢复' }))
    await waitFor(() => expect(changes[2]).toEqual({ action: 'resume', expected_generation: 4 }))
    rerender(app({ ...ws, publishable_id: null, live: resumed }))
    expect(await screen.findByText('交付到授权目标')).toBeTruthy()
    expect(changes).toHaveLength(3)
  } finally {
    HTMLDialogElement.prototype.showModal = prevShow
    HTMLDialogElement.prototype.close = prevClose
  }
})

it('新名单上线后仍可查阅历史覆盖，旧主体名单不重新开放单人预览', async () => {
  const ws = fixture([
    { kind: 'builds', id: 'previous', status: 'ready' },
    { kind: 'builds', id: 'deployed', status: 'ready' },
  ])
  const { client, changes } = backend({ '/v2/builds/previous': { ...build, build_id: 'previous' } })
  open(ws, client)
  await screen.findByText('历史覆盖统计')
  expect(screen.queryByRole('button', { name: '查结果' })).toBeNull()
  expect(screen.queryByRole('button', { name: '前往交付与回执' })).toBeNull()
  expect(screen.queryByRole('button', { name: '确认发布' })).toBeNull()
  expect(changes).toEqual([])
})

it('算法切换仅开放有效参数，校验整数和池下限，按当前策略提交训练', async () => {
  const ws = fixture([{ kind: 'datasets', id: 'snapshot', status: 'ready' }])
  const { client, changes } = backend({ '/v2/models': { ...model, approval: 'pending' } })
  const user = open(ws, client)
  const submit = await screen.findByRole('button', { name: '提交模型训练' })
  async function fill(label: string, value: string) {
    const field = screen.getByLabelText(label)
    await user.clear(field)
    await user.type(field, value)
  }
  await user.click(screen.getByRole('button', { name: '调整会话与候选数' }))
  await fill('最近会话数', '2')
  await fill('每个会话最多', '6')
  await fill('协同候选数', '99')
  await user.click(screen.getByRole('button', { name: '协同过滤' }))
  expect(screen.queryByLabelText('内容候选数')).toBeNull()
  await fill('候选池大小', '4')
  expect(submit.hasAttribute('disabled')).toBe(true)
  expect(screen.getByRole('alert').textContent).toContain('20 至 100')
  await user.click(screen.getByRole('button', { name: '热门推荐' }))
  expect(screen.queryByLabelText('最近会话数')).toBeNull()
  expect(screen.queryByLabelText('候选池大小')).toBeNull()
  expect(submit.hasAttribute('disabled')).toBe(false)
  await user.click(screen.getByRole('button', { name: '内容相似' }))
  expect(screen.queryByLabelText('协同候选数')).toBeNull()
  expect(screen.queryByLabelText('每个会话最多')).toBeNull()
  await fill('每人推荐上限', '10')
  await fill('候选池大小', '10')
  await fill('每类最多', '4')
  await fill('内容候选数', '44')
  await fill('热门候选数', '31')
  expect(submit.hasAttribute('disabled')).toBe(true)
  await fill('热门候选数', '26')
  await user.click(submit)
  expect(changes).toEqual([
    {
      kind: 'production',
      evaluation_k: 10,
      training_cutoff: source.as_of,
      plan: {
        ...plan,
        dataset_id: 'snapshot',
        scenes: {
          home: {
            ...plan.scenes.home,
            recall: ['content'],
            recall_limits: [44],
            max_per_group: 4,
            pool_size: 10,
            fallback_limit: 26,
          },
        },
      },
    },
  ])
})

it('四种算法只覆盖允许参数，不修改登记模板，热门召回和补位共用上限', () => {
  const ws = fixture([])
  const profile = ws.spark
  const pristine = JSON.stringify(profile)
  const params = {
    ...defaults(profile),
    top_k: 12,
    max_per_group: 4,
    pool_size: 16,
    max_sessions: 3,
    max_items: 6,
    cf_limit: 42,
    content_limit: 19,
    fallback_limit: 17,
  }
  const hybrid = configure(profile.plan, params)
  expect(hybrid.scenes.home.recall).toEqual(plan.scenes.home.recall)
  expect(hybrid.history).toEqual({ ...plan.history, max_sessions: 3, max_items: 6 })
  expect(hybrid.scenes.home.recall_limits).toEqual([42, 19])
  const cf = configure(profile.plan, { ...params, algorithm: 'item_cf' })
  expect(cf.scenes.home.recall).toEqual([plan.scenes.home.recall[0]])
  expect(cf.scenes.home.recall_limits).toEqual([42])
  const hot = configure(profile.plan, { ...params, algorithm: 'popular' })
  expect(hot.scenes.home.recall).toEqual(['popular'])
  expect(hot.scenes.home.recall_limits).toEqual([17])
  expect(hot.scenes.home.pool_size).toEqual(plan.scenes.home.pool_size)
  expect(hot.history).toEqual(plan.history)
  for (const [field, [name, max]] of Object.entries(limits)) {
    for (const value of [0, 1.5, max + 1]) {
      expect(() => configure(profile.plan, { ...params, [field]: value })).toThrow(name)
    }
  }
  expect(JSON.stringify(profile)).toBe(pristine)
})

it('恢复获批模型后，批推沿用模型 K，若返回名单策略不匹配则拒绝使用', async () => {
  const ws = fixture([{ kind: 'models', id: 'fit', status: 'ready' }])
  const strategy = { ...defaults(ws.spark), algorithm: 'content', top_k: 10, cf_limit: 0 }
  const { client, changes } = backend({
    '/v2/models/fit': { ...model, strategy },
    '/v2/predictions': { ...build, strategy },
    '/v2/builds/deployed': { ...build, strategy: { ...strategy, top_k: 20 } },
  })
  const user = open(ws, client)
  await user.click(await screen.findByRole('button', { name: '提交批量推理' }))
  expect(changes).toEqual([
    { model_id: 'fit', dataset_id: 'snapshot', top_k: 10, as_of: source.as_of, scenes: ['home'] },
  ])
  expect((await screen.findByLabelText('最多返回')).getAttribute('max')).toBe('10')
  await user.click(screen.getByRole('button', { name: '更多参数' }))
  expect(screen.getByText('内容候选数')).toBeTruthy()
  expect(screen.queryByText('最近会话数')).toBeNull()
  await expect(
    restoreChain(client, { kind: 'builds', id: 'deployed' }, new AbortController().signal),
  ).rejects.toThrow('关联版本不一致')
})

const sink = {
  sink_id: 'replay',
  by: ['subject'],
  modes: ['append'],
  scenes: ['home'],
  driver: 'local',
  max_k: 20,
} as const
function simulateDialog() {
  const initialShow = HTMLDialogElement.prototype.showModal
  const initialClose = HTMLDialogElement.prototype.close
  HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close = function () {
    this.removeAttribute('open')
  }
  return () => {
    HTMLDialogElement.prototype.showModal = initialShow
    HTMLDialogElement.prototype.close = initialClose
  }
}
function testOperations(ws: ReturnType<typeof fixture>, client: Client, cap = 20) {
  const user = userEvent.setup()
  const app = (workspace: V2['Workspace']) => (
    <ConfirmProvider>
      <Spark
        workspace={workspace}
        profile={ws.spark}
        refresh={() => {}}
        samples={[]}
        discovery={{
          models: [],
          sources: [],
          sinks: [{ ...sink, modes: ['append'], by: ['subject'], scenes: ['home'], max_k: cap }],
        }}
        client={client}
      />
    </ConfirmProvider>
  )
  const { rerender } = render(app(ws))
  return { user, refresh: (w: V2['Workspace']) => rerender(app(w)) }
}
const delivered = {
  delivery_id: 'receipt',
  status: 'committed',
  receipt: 'test-receipt',
  digest,
  row_count: 110,
  spec: {
    mode: 'append',
    sink_id: 'replay',
    by: 'subject',
    scene: 'home',
    business_date: '2026-11-30',
    build_id: 'deployed',
    expected_generation: 2,
    top_k: 10,
  },
} as const

it.each([20, 8])('Spark 交付在构建 K=10 和接收上限 %i 内缩小，确认提交前不写入', async (cap) => {
  const ws = fixture([{ kind: 'builds', id: 'deployed', status: 'ready' }])
  const strategy = { ...defaults(ws.spark), top_k: 10 }
  const { client, changes } = backend({
    '/v2/models/fit': { ...model, strategy },
    '/v2/builds/deployed': { ...build, strategy },
    '/v2/deliveries': { ...delivered, spec: { ...delivered.spec, top_k: 6 } },
  })
  const restore = simulateDialog()
  try {
    const { user, refresh } = testOperations(ws, client, cap)
    await user.click(screen.getByRole('button', { name: '运维' }))
    await user.click(await screen.findByText('交付到授权目标'))
    const field = screen.getByLabelText('每人交付上限') as HTMLInputElement
    expect(field.value).toBe(String(Math.min(cap, 10)))
    const button = screen.getByRole('button', { name: '确认交付' })
    refresh({ ...ws, recent_deliveries: [delivered] })
    expect(button.hasAttribute('disabled')).toBe(cap >= 10)
    await user.clear(field)
    await user.type(field, '11')
    expect(button.hasAttribute('disabled')).toBe(true)
    await user.clear(field)
    await user.type(field, '6')
    await user.click(button)
    expect(screen.getByRole('dialog').textContent).toContain('每人最多 6 条')
    expect(changes).toEqual([])
    await user.click(screen.getByRole('button', { name: '确认发送' }))
    expect(changes).toEqual([{ ...delivered.spec, top_k: 6 }])
    refresh({ ...ws, recent_deliveries: [{ ...delivered, status: 'unknown' }] })
    expect(button.hasAttribute('disabled')).toBe(true)
  } finally {
    restore()
  }
})

it('单人撤回二次确认，旧投影整体停用，回执保留，重新授权不能复活旧版本', async () => {
  const ws = fixture([{ kind: 'builds', id: 'deployed', status: 'ready' }])
  const revoked: V2['Workspace'] = {
    ...ws,
    live: {
      ...ws.live,
      active_id: null,
      catalog_id: null,
      enabled: false,
      generation: 3,
      projection_invalidated: true,
    },
    recent_jobs: [{ kind: 'builds', id: 'deployed', status: 'invalidated' }],
    recent_deliveries: [{ ...delivered, status: 'invalidated' }],
  }
  expect(guard.Workspace(revoked)).toBe(true)
  expect(latest(revoked)).toBeUndefined()
  const { client, changes } = backend({ '/v2/blocks': revoked.live })
  const restore = simulateDialog()
  try {
    const { user, refresh } = testOperations(ws, client)
    await user.click(screen.getByRole('button', { name: '运维' }))
    await user.click(screen.getByText('人员授权'))
    const field = screen.getByLabelText('授权人员编号') as HTMLInputElement
    await user.type(field, 'single-key ')
    expect(screen.getByRole('button', { name: '撤回授权' }).hasAttribute('disabled')).toBe(true)
    await user.keyboard('{Backspace}')
    await user.click(screen.getByRole('button', { name: '撤回授权' }))
    expect(screen.getByRole('dialog').textContent).not.toContain('single-key')
    await user.click(screen.getByRole('button', { name: '取消' }))
    expect(changes).toEqual([])
    await user.click(screen.getByRole('button', { name: '撤回授权' }))
    await user.click(screen.getByRole('button', { name: '确认撤回' }))
    await waitFor(() => expect(field.value).toBe(''))
    refresh(revoked)
    expect(changes).toEqual([
      { scope: 'subject', subject_id: 'single-key', blocked: true, expected_generation: 2 },
    ])
    expect(screen.queryByText('交付到授权目标')).toBeNull()
    expect(screen.queryByText('恢复')).toBeNull()
    expect(screen.getByRole('button', { name: '推理' }).hasAttribute('disabled')).toBe(true)
    expect(screen.getByRole('button', { name: '训练' }).hasAttribute('disabled')).toBe(true)
    await user.click(await screen.findByText(/已失效，请通知接收方作废/))
    expect(screen.getByText('test-receipt')).toBeTruthy()
    await user.type(field, 'single-key')
    await user.click(screen.getByRole('button', { name: '重新授权' }))
    await user.click(screen.getByRole('button', { name: '确认重新授权' }))
    expect(changes[1]).toEqual({
      scope: 'subject',
      subject_id: 'single-key',
      blocked: false,
      expected_generation: 3,
    })
    await user.click(screen.getByRole('button', { name: '总览' }))
    expect(screen.getByText('主体投影已失效')).toBeTruthy()
    expect(screen.queryByText('Spark 任务')).toBeNull()
    expect(location.search).toBe('')
  } finally {
    restore()
  }
})

const standard: V2['HiveTarget'] = {
  sink_id: 'approved',
  database: 'demo',
  table: 'rec_detail',
  columns: ['seed_id', 'item_id', 'pos', 'reason', 'build_id', 'generation', 'valid_until'],
  partitions: ['dt', 'scene', 'delivery_id'],
  date_formats: ['yyyyMMdd'],
  max_k: 20,
}
const mapped: V2['HiveTarget'] = {
  ...standard,
  sink_id: 'movies',
  table: 'movie_recs',
  columns: ['user_id', 'movie_id', 'position', 'why', 'model_build', 'gen', 'expires'],
  partitions: ['event_day', 'channel', 'batch_no'],
  date_formats: ['yyyyMMdd', 'yyyy-MM-dd'],
  max_k: 8,
}
const hiveReceipt: V2['Delivery'] = {
  ...delivered,
  delivery_id: 'delivered',
  receipt: 'hive-' + digest,
  row_count: 88,
  spec: { ...delivered.spec, sink_id: 'movies', top_k: 8, hive_date_format: 'yyyy-MM-dd' },
}
const row = ['001', '012', '1', 'POPULAR', 'deployed', '2', '2030-01-01T00:00:00Z']
const preview = {
  delivery_id: 'delivered',
  row_count: 88,
  sql: 'SELECT user_id, movie_id, position, why, model_build, gen, expires FROM demo.movie_recs LIMIT 10',
  rows: [row],
}
function hiveWorkspace() {
  const ws = fixture([{ kind: 'builds', id: 'deployed', status: 'ready' }])
  const spark = {
    ...ws.spark,
    hive_targets: [standard, mapped, { ...standard, sink_id: 'second', database: 'archive', table: 'other' }],
  }
  const session = { ...ws, spark }
  expect(guard.Workspace(session)).toBe(true)
  return session
}

it('从发布页选 Hive 库表，字段与分区切换后仅发送逻辑目标，按签收号回查并在停用时清空', async () => {
  history.replaceState(null, '', '/?protocol=v2&job=builds&id=deployed')
  const ws = hiveWorkspace()
  const { client, changes } = backend({
    '/v2/deliveries': hiveReceipt,
    '/v2/deliveries/delivered/preview': preview,
  })
  const restore = simulateDialog()
  try {
    const { user, refresh } = testOperations(ws, client)
    const button = (name: string) => screen.getByRole('button', { name })
    await user.click(await screen.findByRole('button', { name: 'Hive 落表' }))
    const db = await screen.findByLabelText('数据库')
    const table = screen.getByLabelText('目标表') as HTMLButtonElement
    const mapping = screen.getByLabelText('字段映射方案') as HTMLButtonElement
    await chooseOption(user, db, 'archive')
    expect(table.value).toBe('other')
    expect(mapping.value).toBe('second')
    await chooseOption(user, db, 'demo')
    await chooseOption(user, table, 'movie_recs')
    expect(mapping.value).toBe('movies')
    await chooseOption(user, mapping, 'approved')
    expect(table.value).toBe('rec_detail')
    await chooseOption(user, mapping, 'movies')
    expect(screen.getByText('position')).toBeTruthy()
    expect(screen.getByText('batch_no')).toBeTruthy()
    expect(screen.getByText('20261130')).toBeTruthy()
    const k = screen.getByLabelText('每人交付上限') as HTMLInputElement
    expect(k.value).toBe('8')
    await user.clear(k)
    await user.type(k, '9')
    expect(button('提交落表').hasAttribute('disabled')).toBe(true)
    await user.clear(k)
    await user.type(k, '8')
    const format = screen.getByLabelText('日期格式')
    await chooseOption(user, format, 'yyyy-MM-dd')
    await user.click(button('提交落表'))
    const prompt = screen.getByRole('dialog').textContent
    expect(prompt).toContain('event_day=2026-11-30')
    expect(prompt).toContain('demo.movie_recs')
    expect(changes).toEqual([])
    await user.click(button('取消'))
    expect(changes).toEqual([])
    await user.click(button('提交落表'))
    await user.click(button('确认写入'))
    expect(changes).toEqual([hiveReceipt.spec])
    expect(button('提交落表').hasAttribute('disabled')).toBe(true)
    await chooseOption(user, format, 'yyyyMMdd')
    expect(button('提交落表').hasAttribute('disabled')).toBe(false)
    await user.click(button('查询预览'))
    expect(await screen.findByText(preview.sql)).toBeTruthy()
    await user.click(button('复制 SQL'))
    expect(await navigator.clipboard.readText()).toBe(preview.sql)
    expect(screen.getByText('001')).toBeTruthy()
    expect(changes).toHaveLength(1)
    refresh({ ...ws, live: { ...ws.live, enabled: false }, recent_deliveries: [hiveReceipt] })
    expect(screen.queryByText(preview.sql)).toBeNull()
    expect(screen.queryByRole('button', { name: '查询预览' })).toBeNull()
  } finally {
    restore()
  }
})

it('运维页未授权时只显示登记说明，不展示可提交的表单', async () => {
  const ws = fixture([{ kind: 'builds', id: 'deployed', status: 'ready' }])
  const { client, changes } = backend()
  const { user } = testOperations(ws, client)
  await user.click(screen.getByRole('button', { name: '运维' }))
  await user.click(screen.getByRole('button', { name: 'Hive 落表' }))
  expect(screen.getByText(/当前工作区未登记 Hive 目标/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: '提交落表' })).toBeNull()
  await user.click(screen.getByRole('button', { name: '交付与回执' }))
  expect(await screen.findByText('交付到授权目标')).toBeTruthy()
  expect(changes).toEqual([])
})

it.each([
  { ...preview, delivery_id: 'another' },
  { ...preview, row_count: 89 },
  { ...preview, rows: Array(11).fill(row) },
])('拒绝错批、错行数和超量 SQL 结果 %#', async (data) => {
  const ws = hiveWorkspace()
  const { client, changes } = backend({ '/v2/deliveries/delivered/preview': data })
  const { user, refresh } = testOperations(ws, client)
  await user.click(screen.getByRole('button', { name: '运维' }))
  await user.click(screen.getByRole('button', { name: 'Hive 落表' }))
  refresh({
    ...ws,
    recent_deliveries: [{ ...hiveReceipt, spec: { ...hiveReceipt.spec, expected_generation: 1 } }],
  })
  expect(screen.queryByRole('button', { name: '查询预览' })).toBeNull()
  refresh({ ...ws, recent_deliveries: [hiveReceipt] })
  await user.click(screen.getByRole('button', { name: '查询预览' }))
  await screen.findByRole('alert')
  expect(screen.queryByText(preview.sql)).toBeNull()
  expect(changes).toHaveLength(0)
})

it('未决交付只锁原目标，切换其他映射不复用前一批回执', async () => {
  const ws = hiveWorkspace()
  const { client, changes } = backend()
  const { user, refresh } = testOperations(ws, client)
  await user.click(screen.getByRole('button', { name: '运维' }))
  await user.click(screen.getByRole('button', { name: 'Hive 落表' }))
  const mapping = await screen.findByLabelText('字段映射方案')
  refresh({
    ...ws,
    recent_deliveries: [{ ...hiveReceipt, status: 'unknown' }],
    pending_delivery_ids: [hiveReceipt.delivery_id],
  })
  const disabled = () => screen.getByRole('button', { name: '提交落表' }).hasAttribute('disabled')
  expect(disabled()).toBe(false)
  await chooseOption(user, mapping, 'movies')
  expect(disabled()).toBe(true)
  expect(screen.queryByRole('button', { name: '查询预览' })).toBeNull()
  await chooseOption(user, mapping, 'approved')
  expect(disabled()).toBe(false)
  expect(changes).toEqual([])
})

it('离开预览页中止只读查询，不重复发起落表', async () => {
  const ws = hiveWorkspace()
  const { client, changes } = backend()
  const { user, refresh } = testOperations(ws, client)
  await user.click(screen.getByRole('button', { name: '运维' }))
  await user.click(screen.getByRole('button', { name: 'Hive 落表' }))
  refresh({ ...ws, recent_deliveries: [hiveReceipt] })
  await screen.findByLabelText('字段映射方案')
  let signal: AbortSignal | null | undefined
  vi.stubGlobal(
    'fetch',
    vi.fn(
      (_path: string, options: RequestInit) =>
        new Promise((_resolve, reject) => {
          signal = options.signal
          signal?.addEventListener('abort', () => reject(new Error('aborted')))
        }),
    ),
  )
  await user.click(screen.getByRole('button', { name: '查询预览' }))
  expect(signal?.aborted).toBe(false)
  await user.click(screen.getByRole('button', { name: '交付与回执' }))
  expect(signal?.aborted).toBe(true)
  expect(changes).toEqual([])
})
