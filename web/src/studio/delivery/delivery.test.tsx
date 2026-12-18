import { afterEach, it, expect, vi } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { graph } from './graph'
import { ConsumerPanel } from './consumer'
import { blank, type Release } from './types'
import { Deploy, Reports } from './index'
import type { Run } from '../trainer/types'
import type { API } from '../ui'
import type { ReactNode } from 'react'

vi.mock('@xyflow/react', () => ({
  ReactFlowProvider: ({ children }: { children: ReactNode }) => children,
  ReactFlow: () => null,
  Background: () => null,
  MiniMap: () => null,
  Panel: () => null,
  Position: { Top: 'top', Bottom: 'bottom' },
  useReactFlow: () => ({}),
  useViewport: () => ({ zoom: 1 }),
}))

// jsdom does not implement native dialogs. Leave React's dialog content and
// listeners untouched, emulating just the browser's visibility changes.
if (!HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true
  }
  HTMLDialogElement.prototype.close = function () {
    this.open = false
  }
}

afterEach(() => {
  cleanup()
  localStorage.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})
const run = {
  id: 'r1',
  state: 'succeeded',
  approved: true,
  algorithm: 'rank_lr',
  name: 'LR',
  version_name: 'v1',
  feature_version: 'f1',
  task: 'recommendation',
  top_k: 20,
  group_limit: 5,
  params: { routes: ['popular', 'content'] },
} as Run
const plan = blank(run)
const x: Release = {
  ...plan,
  id: 'x1',
  state: 'validated',
  digest: 'seal',
  expected_generation: 0,
  generation: 0,
  created_at: '2026-12-17T00:01:00Z',
  valid_until: '2026-12-24T00:02:00Z',
  subjects: 4,
  rows: 12,
  empty: 0,
  excluded: 3,
  sources: [
    {
      id: 'r1',
      name: 'LR v1',
      task: 'recommendation',
      algorithm: 'rank_lr',
      feature_version: 'f1',
      digest: 'd1',
    },
  ],
}

const clusterVersion = (id: string, algorithm: string, state = 'approved') => ({
  id,
  state,
  created_at: '2026-12-17T00:00:00Z',
  plan: {
    feature_name: '访问序列',
    config: { name: '推荐试验', version_name: id, algorithm },
  },
})
const spark = clusterVersion('g_cpu', 'rank_lr')
const gpu = clusterVersion('g_cuda', 'torch_deepfm', 'predicted')

it('集群待办包含未审批训练和缺回执的交付，不展示仅评估任务，也不访问本机发布', async () => {
  const user = userEvent.setup()
  const go = vi.fn()
  const calls: [string, unknown][] = []
  localStorage.setItem('rr.pub.draft.p', 'draft')
  const api: API = async <T,>(path: string, body?: unknown) => {
    calls.push([path, body])
    return {
      enabled: true,
      items: [
        { ...spark, state: 'trained', plan: { ...spark.plan, hive: true } },
        { ...gpu, state: 'delivered' },
        clusterVersion('g_running', 'rank_lr', 'training'),
        { ...clusterVersion('g_bench', 'rank_lr'), phase: 'benchmark' },
        { ...clusterVersion('g_snap', 'rank_lr'), plan: { ...gpu.plan, snapshot: {} } },
        clusterVersion('g_select', 'variance'),
      ],
    } as T
  }
  render(<Deploy api={api} project="p" go={go} notice={vi.fn()} id="cluster" />)
  await user.click(await screen.findByRole('button', { name: '全部 3' }))
  expect(screen.getByRole('button', { name: /g_running.*训练中/ })).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '待处理 2' }))
  expect(screen.queryByRole('button', { name: /g_running/ })).toBeNull()
  expect(screen.getByRole('button', { name: /g_cuda.*重新回查/ })).toBeTruthy()
  await user.click(screen.getByRole('button', { name: /g_cpu.*Hive.*等待审批.*审核模型/ }))
  expect(go).toHaveBeenCalledWith('spark', 'graph-g_cpu')
  expect(localStorage.getItem('rr.pub.draft.p')).toBe('draft')
  expect(calls).toEqual([['/spark/graph', undefined]])
})

it('选择 Hive 表时隐藏本机发布操作，原草稿不变', async () => {
  const user = userEvent.setup()
  const go = vi.fn()
  const writes: unknown[] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (body !== undefined) writes.push(body)
    return { items: path === '/runs' ? [run] : [], generations: {} } as T
  }
  render(<Deploy api={api} project="p" go={go} notice={vi.fn()} id={run.id} />)
  const hive = await screen.findByRole('button', { name: 'Hive 表' })
  const draft = localStorage.getItem('rr.pub.draft.p')
  await user.click(hive)
  expect(screen.queryByRole('button', { name: '发布预检' })).toBeNull()
  expect(screen.queryByRole('button', { name: '仅离线文件' })).toBeNull()
  await user.click(screen.getByRole('button', { name: '选择集群任务' }))
  expect(go).toHaveBeenCalledWith('deploy', 'cluster')
  expect(localStorage.getItem('rr.pub.draft.p')).toBe(draft)
  expect(writes).toEqual([])
})

it('统一选择已批准的本机、Spark 和 PyTorch 版本，集群点击只打开原任务且保持本机草稿', async () => {
  const user = userEvent.setup()
  const go = vi.fn()
  const submitted: unknown[] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (body !== undefined) submitted.push(body)
    if (path === '/runs')
      return {
        items: [run, { ...run, id: 'r2', approved: false }, { ...run, id: 'r3', task: 'selection' }],
      } as T
    if (path === '/spark/graph')
      return {
        enabled: true,
        items: [
          spark,
          gpu,
          { ...clusterVersion('g_bench', 'rank_lr'), phase: 'benchmark' },
          clusterVersion('g_select', 'variance'),
          clusterVersion('g_failed', 'mlp', 'failed'),
          clusterVersion('g_pending', 'torch_dnn', 'trained'),
          clusterVersion('g_reject', 'linear', 'rejected'),
        ],
      } as T
    if (path === '/releases') return { items: [], generations: {} } as T
    throw Error(path)
  }
  render(<Deploy api={api} project="p" go={go} notice={vi.fn()} id="" />)
  await user.click(await screen.findByRole('button', { name: '选择模型版本' }))
  const picker = within(screen.getByRole('dialog'))
  expect(await picker.findByRole('button', { name: /本机 CPU.*LR.*v1/ })).toBeTruthy()
  expect(picker.getAllByRole('button', { name: /CPU|GPU/ })).toHaveLength(3)
  expect(picker.getByRole('button', { name: /Spark CPU.*g_cpu.*已批准/ })).toBeTruthy()
  const search = picker.getByRole('searchbox', { name: '搜索已批准模型' })
  await user.type(search, 'deepfm')
  expect(picker.queryByRole('button', { name: /CPU/ })).toBeNull()
  await user.click(picker.getByRole('button', { name: /PyTorch GPU.*g_cuda.*等待发布/ }))
  expect(go).toHaveBeenCalledWith('spark', 'graph-g_cuda')
  expect(JSON.parse(localStorage.getItem('rr.pub.draft.p')!).run_ids).toEqual(['r1'])
  expect(submitted).toEqual([])
})

it('仅有集群版本时直接显示模型选择，保留推理后的重试和交付后回查入口', async () => {
  const user = userEvent.setup()
  const go = vi.fn()
  const api: API = async <T,>(path: string) => {
    if (path === '/spark/graph')
      return {
        enabled: true,
        items: [
          { ...spark, state: 'delivered' },
          { ...gpu, state: 'failed', phase: 'predict', approved_at: x.created_at },
        ],
      } as T
    return { items: [] } as T
  }
  render(<Deploy api={api} project="p" go={go} notice={vi.fn()} id="" />)
  expect(await screen.findByRole('button', { name: /PyTorch GPU.*失败/ })).toBeTruthy()
  await user.click(screen.getByRole('button', { name: /Spark CPU.*已交付/ }))
  expect(go).toHaveBeenCalledWith('spark', 'graph-g_cpu')
})

it('已有发布记录时仍可选其他任务的本机版本，集群读取失败不阻塞新草稿与撤销', async () => {
  const user = userEvent.setup()
  const api: API = async <T,>(path: string) => {
    if (path === '/spark/graph') throw Error('offline')
    if (path === '/runs')
      return {
        items: [
          run,
          { ...run, id: 'r4', name: '价值预测', task: 'regression', algorithm: 'linear', params: {} },
        ],
      } as T
    if (path === '/releases') return { items: [x], generations: {} } as T
    return { items: [] } as T
  }
  render(<Deploy api={api} project="p" go={vi.fn()} notice={vi.fn()} id={x.id} />)
  await user.click(await screen.findByRole('button', { name: '选择模型版本' }))
  expect(await screen.findByText('集群版本读取失败')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: /本机 CPU.*价值预测/ }))
  expect(JSON.parse(localStorage.getItem('rr.pub.draft.p')!).run_ids).toEqual(['r4'])
  await user.click(screen.getByRole('button', { name: '撤销' }))
  expect(JSON.parse(localStorage.getItem('rr.pub.draft.p')!).run_ids).toEqual(['r1'])
})

it('展示获批模型的召回分支，画布坐标不改变发布计划', () => {
  const v = { ...plan, online: true }
  const { nodes, edges } = graph(v, [run], 'mmr', { mmr: { x: 10, y: 20 } })
  expect(nodes.map((x) => x.id)).toEqual([
    'part-popular',
    'part-content',
    'parts',
    'r1',
    'mmr',
    'file',
    'api',
  ])
  expect(edges.map((e) => e.target)).toEqual(['parts', 'parts', 'r1', 'mmr', 'file', 'api'])
  expect(nodes.find((n) => n.id === 'mmr')?.position).toEqual({ x: 10, y: 20 })
  expect(v).toEqual({ ...plan, online: true })
})
it('保存策略、键盘撤销、显式预检与二次确认提交', async () => {
  const user = userEvent.setup()
  const releases: Release[] = []
  const calls: { path: string; body: unknown }[] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (body !== undefined) calls.push({ path, body })
    if (path === '/runs') return { items: [run] } as T
    if (path === '/releases' && body !== undefined) return { id: x.id } as T
    if (path === '/releases') return { items: [...releases], generations: {} } as T
    if (path === '/releases/x1/validate') {
      releases.push(x)
      return x as T
    }
    if (path === '/releases/x1/submit') {
      releases[0] = { ...x, state: 'pending' }
      return releases[0] as T
    }
    if (path.endsWith('/preview') || path === '/deliveries') return { items: [] } as T
    throw new Error(path)
  }
  render(<Deploy api={api} project="p" go={vi.fn()} notice={vi.fn()} id={run.id} />)
  const k = await screen.findByRole('spinbutton', { name: /Top K/ })
  await user.click(screen.getByRole('button', { name: '离线文件 + 在线查询' }))
  expect(screen.getByRole('button', { name: '仅离线文件' }).getAttribute('aria-pressed')).toBe('false')
  await user.clear(k)
  await user.type(k, '8')
  await user.click(screen.getByRole('button', { name: '检查配置' }))
  await user.keyboard('{Control>}z{/Control}')
  expect((k as HTMLInputElement).value).toBe('0')
  await user.keyboard('{Control>}{Shift>}z{/Shift}{/Control}')
  expect((k as HTMLInputElement).value).toBe('8')
  await user.click(screen.getByRole('button', { name: '发布预检' }))
  expect(await screen.findByText('核对与发布')).toBeTruthy()
  expect(calls.map((x) => x.path)).toEqual(['/releases', '/releases/x1/validate'])
  expect(calls[0].body).toMatchObject({ top_k: 8, run_ids: ['r1'], online: true })
  await user.click(screen.getByText('核对与发布'))
  await user.click(await screen.findByRole('button', { name: '提交审核' }))
  expect(calls.length).toBe(2)
  await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: '提交审核' }))
  expect(await screen.findByRole('button', { name: '批准发布' })).toBeTruthy()
  expect(calls.at(-1)).toMatchObject({
    path: '/releases/x1/submit',
    body: { digest: x.digest, expected_generation: 0 },
  })
})
it('失效模型链接不能静默打开其他项目版本或改写部署草稿', async () => {
  const api: API = async <T,>(path: string) =>
    ({ items: path === '/runs' ? [run, { ...run, id: 'r0', approved: false, name: '待审核' }] : [x] }) as T
  const go = vi.fn()
  render(<Deploy api={api} project="p" id="r0" go={go} notice={vi.fn()} />)
  expect((await screen.findByRole('alert')).textContent).toContain('没有发布授权')
  expect(screen.queryByRole('button', { name: '提交审核' })).toBeNull()
  expect(localStorage.getItem('rr.pub.draft.p')).toBeNull()
  await userEvent.setup().click(screen.getByRole('button', { name: /待审核/ }))
  expect(go).toHaveBeenCalledWith('versions', 'r0')
})

it.each([true, false])('激活版本关联原始模型与特征，只在启用在线查询时提供本机接口 %s', async (online) => {
  const user = userEvent.setup()
  const go = vi.fn()
  const version = { ...x, state: 'active', generation: 1, online }
  const api: API = async <T,>(path: string) => {
    if (path === '/runs') return { items: [{ ...run, feature_name: '电影特征' }] } as T
    if (path === '/releases') return { items: [version], generations: { home: 1 } } as T
    return { items: [] } as T
  }
  render(<Deploy api={api} project="p" id={x.id} go={go} notice={vi.fn()} />)
  await user.click(await screen.findByRole('button', { name: '电影特征' }))
  expect(go).toHaveBeenCalledWith('features', run.feature_version)
  await user.click(screen.getByRole('button', { name: 'LR v1' }))
  expect(go).toHaveBeenCalledWith('versions', run.id)
  expect(!!screen.queryByRole('button', { name: '生成或轮换密钥' })).toBe(online)
  await user.click(screen.getByRole('button', { name: online ? '试查结果' : '按主体核对' }))
  expect(document.activeElement).toBe(screen.getByRole('textbox', { name: '主体编号' }))
  await user.click(screen.getByRole('button', { name: '交付文件' }))
  expect(await screen.findByRole('dialog', { name: '确认交付' })).toBeTruthy()
})
it('离线只展示当前代次下载，暂停前解释影响，恢复后需重新交付', async () => {
  const user = userEvent.setup()
  let version = { ...x, state: 'active', generation: 2, online: false }
  const requests: unknown[] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (body !== undefined) requests.push(body)
    if (path === '/runs') return { items: [run] } as T
    if (path === '/releases') return { items: [version], generations: { [x.scene]: version.generation } } as T
    if (path === '/deliveries')
      return {
        items: [1, 2].map((generation) => ({
          id: 'd' + generation,
          state: 'committed',
          release_id: x.id,
          generation,
          bytes: 80,
          rows: 12,
        })),
      } as T
    if (path === '/releases/x1/routing') {
      version = {
        ...version,
        state: version.state === 'active' ? 'paused' : 'active',
        generation: version.generation + 1,
      }
      return version as T
    }
    return { items: [] } as T
  }
  render(<Deploy api={api} project="p" id={x.id} go={vi.fn()} notice={vi.fn()} />)
  const stage = within(await screen.findByRole('region', { name: '文件交付进度' }))
  expect((await stage.findByRole('link', { name: '下载文件' })).getAttribute('href')).toBe(
    '/v3/projects/p/deliveries/d2/download',
  )
  expect(screen.getByText('已发布 · 离线')).toBeTruthy()
  expect(screen.queryByText(/已上线|暂停服务|生成或轮换密钥/)).toBeNull()
  const pause = await screen.findByRole('button', { name: '暂停交付' })
  await user.click(pause)
  const dialog = within(screen.getByRole('dialog', { name: '暂停交付' }))
  expect(dialog.getByText(/已下载的副本不受影响/)).toBeTruthy()
  expect(requests).toHaveLength(0)
  await user.click(dialog.getByRole('button', { name: '暂停交付' }))
  const resume = await screen.findByRole('button', { name: '恢复交付' })
  expect(screen.queryByRole('link', { name: '下载文件' })).toBeNull()
  await user.click(resume)
  await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: '恢复交付' }))
  expect(await screen.findByRole('button', { name: '交付文件' })).toBeTruthy()
  expect(screen.queryByRole('link', { name: '下载文件' })).toBeNull()
  expect(requests).toMatchObject([
    { action: 'pause', expected_generation: 2 },
    { action: 'resume', expected_generation: 3 },
  ])
})

it('无真实曝光时不把点击率显示成 0，数据分析可切回服务指标', async () => {
  const user = userEvent.setup()
  const api: API = async <T,>(path: string) =>
    path === '/reports'
      ? ({
          items: [
            {
              name: 'A',
              release_id: 'x',
              state: 'active',
              scene: 'home',
              generation: 1,
              subjects: 3,
              requests: 0,
              impressions: 0,
              clicked: 0,
              ctr: null,
              pending: 0,
            },
          ],
          layouts: [],
          as_of: x.created_at,
        } as T)
      : ({ items: [] } as T)
  render(<Reports api={api} project="p" go={vi.fn()} notice={vi.fn()} id="" />)
  expect(await screen.findByText('无曝光')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '数据表分析' }))
  expect(await screen.findByText('请先接入数据')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '服务指标' }))
  expect(await screen.findByText('无曝光')).toBeTruthy()
})
it('创建规则时将百分比转成比例，刷新评估并确认后可看处置历史', async () => {
  const user = userEvent.setup()
  const actions: { path: string; body: unknown; method?: string }[] = []
  let active = false,
    ack = false
  const reading = {
    from: '2026-12-16T23:56:00Z',
    until: x.created_at,
    samples: 100,
    value: 0.01,
    state: 'breach',
  }
  const api: API = async <T,>(path: string, body?: unknown, method?: string) => {
    if (body !== undefined) actions.push({ path, body, method })
    if (path === '/reports')
      return { items: [], layouts: [], as_of: x.created_at, alert_rules: active ? 1 : 0 } as T
    if (path === '/alerts') {
      active = true
      return { id: 'rule-1' } as T
    }
    if (path === '/alerts/evaluate')
      return {
        items: [
          {
            id: 'rule-1',
            name: '首页点击',
            metric: 'ctr',
            threshold: 0.02,
            compare: 'lt',
            owner: '分析组',
            minimum: 100,
            window_minutes: 5,
            consecutive: 1,
            streak: 1,
            cooldown_minutes: 30,
            metric_version: 'delivery.v1',
            state: 'firing',
            enabled: true,
            changed_at: x.created_at,
            readings: [reading],
            history: [
              {
                id: 'e1',
                opened_at: x.created_at,
                evidence: [reading],
                ...(ack ? { acknowledged_at: x.created_at, note: '核查流量' } : {}),
              },
            ],
          },
        ],
        as_of: x.created_at,
      } as T
    if (path === '/alerts/rule-1/ack') {
      ack = true
      return {} as T
    }
    throw Error(path)
  }
  render(<Reports api={api} project="p" go={vi.fn()} notice={vi.fn()} id="" />)
  await user.click(await screen.findByRole('button', { name: '效果告警' }))
  await user.click(await screen.findByRole('button', { name: '新建规则' }))
  await user.type(screen.getByLabelText('规则名称'), '首页点击')
  await user.type(screen.getByLabelText('负责人'), '分析组')
  await user.type(screen.getByLabelText('阈值（%）'), '2')
  await user.click(screen.getByRole('button', { name: '保存并评估' }))
  await user.click(await screen.findByRole('button', { name: '确认告警' }))
  expect(actions[0]).toMatchObject({
    path: '/alerts',
    body: { threshold: 0.02, minimum: 100, compare: 'lt', metric: 'ctr', consecutive: 1 },
  })
  expect(actions[1].path).toBe('/alerts/evaluate')
  await user.type(screen.getByLabelText('处置记录'), '核查流量')
  await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: '确认告警' }))
  expect(await screen.findByText('处理中')).toBeTruthy()
  expect(actions[2]).toMatchObject({
    path: '/alerts/rule-1/ack',
    method: 'PUT',
    body: { incident_id: 'e1', note: '核查流量' },
  })
  await user.click(screen.getByRole('button', { name: '事件历史' }))
  expect(await screen.findByText('核查流量')).toBeTruthy()
  expect(screen.queryByRole('button', { name: '确认告警' })).toBeNull()
  await user.click(screen.getByRole('button', { name: '刷新告警' }))
  expect(actions.filter((a) => a.path === '/alerts/evaluate')).toHaveLength(3)
})
it('本机事件队列沿用授权，提交后从检查点查看结果，游标不含密钥', async () => {
  const user = userEvent.setup()
  const sent: unknown[] = []
  const urls: string[] = []
  const token = 'local-only-secret'
  const fetchLocal = vi.fn(async (url: string, init: RequestInit) => {
    urls.push(url)
    expect(url.startsWith('/v3/endpoints/p~x1/')).toBe(true)
    expect(url).not.toContain(token)
    expect(init.headers).toMatchObject({ Authorization: 'Bearer ' + token })
    expect(init.credentials).toBe('omit')
    const json = (value: unknown) => ({ ok: true, json: async () => value })
    if (url.endsWith('/inputs')) {
      sent.push(JSON.parse(String(init.body)))
      return json({ items: [] })
    }
    return json({
      consumer: {
        consumer_id: 'c1',
        revision: 0,
        generation: 1,
        settings: { max_backlog: 20, lateness_seconds: 30 },
        last_seq: sent.length,
        committed_seq: sent.length,
        backlog: 0,
        delivered: sent.length,
        late: 0,
        isolated: 0,
        paused: false,
      },
      items: sent.length
        ? [
            {
              seq: 1,
              state: 'committed',
              event_time: x.created_at,
              accepted_at: x.created_at,
              request_id: 'decision1',
              result: { items: [{ item_id: 'movie-1', rank: 1, score: 0.32, reason: 'popular' }] },
            },
          ]
        : [],
      next_seq: sent.length,
    })
  })
  vi.stubGlobal('fetch', fetchLocal)
  render(
    <ConsumerPanel x={{ ...x, state: 'active', generation: 1, online: true }} project="p" token={token} />,
  )
  await user.click(screen.getByRole('button', { name: '连接事件队列' }))
  await user.type(await screen.findByRole('textbox', { name: /提交本机事件/ }), 'row01')
  await user.click(screen.getByRole('button', { name: '提交事件' }))
  expect(await screen.findByText('movie-1')).toBeTruthy()
  expect(sent[0]).toMatchObject({
    events: [{ subject_ref: 'row01', schema_version: 1, scene: x.scene, top_k: x.top_k }],
  })
  await user.click(screen.getByRole('button', { name: '从此续读' }))
  expect(urls.some((url) => url.endsWith('/inputs/replay?after_seq=0'))).toBe(true)
  expect(JSON.stringify(localStorage)).not.toContain(token)
})
it('从封存样本带入查询编号，保留前导零，仅显式查询才读取结果', async () => {
  const user = userEvent.setup()
  const version = { ...x, state: 'active', generation: 1, online: false }
  const calls: [string, unknown][] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    calls.push([path, body])
    if (path === '/runs') return { items: [run] } as T
    if (path === '/releases') return { items: [version], generations: { home: 1 } } as T
    if (path === '/releases/x1/preview')
      return {
        items: [
          {
            query_key: '00017',
            as_of: 'snapshot:snap_one',
            target: 'label',
            value: 0.687546812,
            score_kind: 'probability',
            model_version: 'run_abc',
          },
        ],
      } as T
    if (path.endsWith('/predict')) return { request_id: 'decision', items: [] } as T
    return { items: [] } as T
  }
  render(<Deploy api={api} project="p" id="x1" go={vi.fn()} notice={vi.fn()} />)
  const inspect = await screen.findByRole('button', { name: '用编号 00017 核对' })
  expect(screen.queryByText('snapshot:snap_one')).toBeNull()
  await user.click(screen.getByRole('button', { name: '查看完整字段' }))
  expect(screen.getByText('snapshot:snap_one')).toBeTruthy()
  expect(screen.getByText('0.687546812')).toBeTruthy()
  await user.click(inspect)
  const field = screen.getByRole<HTMLInputElement>('textbox', { name: '主体编号' })
  expect(field.value).toBe('00017')
  expect(document.activeElement).toBe(field)
  expect(calls.some(([path]) => path.endsWith('/predict'))).toBe(false)
  await user.click(screen.getByRole('button', { name: '查结果' }))
  expect(calls).toContainEqual(['/releases/x1/predict', { subject_ref: '00017', scene: 'home', top_k: 20 }])
})
