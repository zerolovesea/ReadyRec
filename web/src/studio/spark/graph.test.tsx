import { chooseOption, optionValues } from '../../shared/choice.test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import Spark from '../Spark'
import { Models } from '../trainer'
import { architecture, torchKeys } from '../trainer/torch'
import type { PlotLine } from '../MetricPlot'
import type { API } from '../ui'
import type { FeatureVersion } from '../data/types'
import {
  initial,
  matchesPlan,
  sparkReason,
  proposal,
  root,
  route,
  runPath,
  sparkConfig,
  type Action,
  type Change,
  type Graph,
  type Job,
  type Plan,
  type SparkDraft,
} from './model'
import { Capacity } from './Capacity'
import { Compare } from './Metrics'

vi.mock('../MetricPlot', () => ({
  MetricPlot: ({ metric, lines, expand }: { metric: string; lines: PlotLine[]; expand?: () => void }) => (
    <button type="button" onClick={expand} aria-label={'曲线 ' + metric}>
      {JSON.stringify(lines.map((line) => line.epochs))}
    </button>
  ),
}))
vi.mock('@xyflow/react', () => ({ Background: () => null, Controls: () => null, ReactFlow: () => null }))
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
  vi.useRealTimers()
  vi.restoreAllMocks()
})
const feature: FeatureVersion = {
  id: 'fv1',
  name: '电影时序特征',
  snapshot_id: 'snap1',
  label_kind: 'binary',
  recommendation: true,
  signature: 'abc',
  columns: ['count', 'sum', 'ratio', 'day'],
  rows: 100000,
  recipe: {
    name: '电影时序特征',
    snapshot_id: 'snap1',
    label: 'rating',
    label_kind: 'binary',
    threshold: 4,
    user: 'user',
    item: 'item',
    group: 'genre',
    weight: '',
    time: 'timestamp',
    available: '',
    nodes: [],
  },
}
const config = sparkConfig(feature, [])
const plan: Plan = {
  ...proposal(config, initial),
  feature_name: feature.name,
  columns: feature.columns,
  id: 'p_test',
  digest: 'plan',
  signature: feature.signature,
  operators: [],
  expires: '2099-01-01T00:00:00Z',
}
const sample: Job = {
  id: 'g_sample',
  plan,
  digest: 'model',
  state: 'trained',
  revision: 4,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:01:00Z',
  error: '',
  metrics: { result_rows: 123, train_rows: 100, subjects: 12, empty: 0 },
  applications: ['application_123_456'],
  logs: ['模型工件已封存'],
  targets: [
    {
      sink: 'user',
      database: 'demo',
      table: 'user_test',
      columns: ['user_id', 'course_id', 'ranking', 'score', 'reason', 'model_id', 'build_id', 'generation'],
      partitions: ['biz_date', 'scene', 'delivery_id'],
    },
    {
      sink: 'detail',
      database: 'demo',
      table: 'detail_test',
      columns: ['seed_id', 'item_id', 'pos', 'score', 'reason', 'model_id', 'build_id', 'generation'],
      partitions: ['dt', 'scene', 'delivery_id'],
    },
  ],
}
const graph: Graph = {
  enabled: true,
  queue: 'default',
  reason: '',
  database: 'demo',
  prefix: 'spark',
  items: [],
}
const preview = Array.from({ length: 10 }, (_, i) => ['u1', 'm' + (i + 1), String(i + 1), '.8', 'popular'])
const checkedSQL =
  "SELECT `seed_id`, `item_id`, `pos`, `score`, `reason`, `model_id`, `build_id`, `generation` FROM `demo`.`detail_test` WHERE `dt`='19980423' AND `scene`='course_feed' AND `delivery_id`='delivery_1' ORDER BY `seed_id`, `pos` LIMIT 10"
const receipt: NonNullable<Job['receipt']> = {
  sink: 'detail',
  delivery_id: 'delivery_1',
  date: '1998-04-23',
  scene: 'course_feed',
  format: 'yyyyMMdd',
  sql: checkedSQL,
  subjects: 12,
  row_count: 123,
  rows: preview.map((row) => [...row, 'model1', 'build1', '1']),
  verified_at: '2026-12-17T12:00:00Z',
}
function create(initial: Job = sample, existing = false) {
  let job = initial
  const writes: { path: string; body: unknown }[] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (body !== undefined) writes.push({ path, body })
    if (path === '/feature-versions') return { items: [feature] } as T
    if (path === '/runs' || path === '/model-drafts') return { items: [] } as T
    if (path === root) return { ...graph, items: existing ? [job] : [] } as T
    if (path === root + '/plans') {
      job = { ...job, plan: { ...plan, ...body! } }
      return job.plan as T
    }
    if (path === root + '/runs' || path === runPath(job.id)) return job as T
    const what = path.split('/').at(-1) as Action
    const states: Partial<Record<Action, Job['state']>> = {
      approve: 'approved',
      predict: 'predicted',
      publish: 'published',
      deliver: 'delivered',
      check: 'delivered',
      benchmark: 'benchmarking',
    }
    const state = states[what]
    if (!state) throw Error(path)
    const old = job
    job = { ...job, state, revision: job.revision + 1, digest: 'rev' + (job.revision + 1) }
    if (what === 'predict') job.preview = preview
    if (what === 'publish') job.generation = 1
    if (what === 'benchmark') return { ...job, id: 'g_benchmark' } as T
    if (what === 'deliver' || what === 'check') job.receipt = receipt
    expect(body as Change).toMatchObject({ revision: old.revision, digest: old.digest })
    return job as T
  }
  return { props: { api, id: route(job.id), project: 'p', go: vi.fn(), notice: vi.fn() }, writes }
}
it('从 Spark 入口锁定已保存的特征、推荐路径与资源，仅凭预检摘要提交', async () => {
  const user = userEvent.setup(),
    { props, writes } = create()
  render(<Spark {...props} id="graph" />)
  expect(((await screen.findByLabelText('运行环境')) as HTMLButtonElement).value).toBe('spark')
  await chooseOption(user, screen.getByLabelText(/公开输入规模/), '1800000')
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  const box = await screen.findByRole('dialog')
  expect(writes).toHaveLength(1)
  expect(writes[0]).toMatchObject({
    path: root + '/plans',
    body: {
      rows: 1800000,
      executors: 2,
      cores: 1,
      memory_mb: 2048,
      config: {
        feature_version: 'fv1',
        algorithm: 'rank_lr',
        params: {
          timeout: 900,
          epochs: 10,
          top_k: 20,
          group_limit: 5,
          pool: 30,
          routes: ['popular', 'content'],
        },
      },
    },
  })
  await user.click(within(box).getByRole('button', { name: '提交训练' }))
  expect(writes[1]).toEqual({ path: root + '/runs', body: { plan_id: 'p_test', digest: 'plan' } })
  expect(props.go).toHaveBeenCalledWith('spark', route('g_sample'))
})
it('模型开发可切换到 Spark，保留用户指定的合法参数', async () => {
  const user = userEvent.setup(),
    { props, writes } = create()
  render(<Models {...props} id={feature.id} />)
  const top = await screen.findByLabelText('返回数量 Top K')
  await user.clear(top)
  await user.type(top, '8')
  await chooseOption(user, screen.getByLabelText('运行环境'), 'spark')
  await user.click(await screen.findByRole('button', { name: 'Spark 预检' }))
  expect(await screen.findByRole('dialog')).toBeTruthy()
  expect(writes[0]).toMatchObject({
    path: root + '/plans',
    body: { config: { algorithm: 'popular', params: { top_k: 8 } } },
  })
})
it('任务详情分别确认审批、推理、发布、字段分区交付、回查和独立容量验收', async () => {
  const user = userEvent.setup(),
    { props, writes } = create()
  render(<Spark {...props} />)
  async function click(label: string) {
    const button = await screen.findByRole('button', { name: label })
    await waitFor(() => expect(button.hasAttribute('disabled')).toBe(false))
    await user.click(button)
  }
  await click('批准模型')
  expect(screen.getByRole('button', { name: '确认批准模型' }).hasAttribute('disabled')).toBe(true)
  await user.type(screen.getByLabelText('审批意见'), '特征和样本已复核')
  await click('确认批准模型')
  await click('批量推理')
  await click('确认批量推理')
  expect(await screen.findByText('m1')).toBeTruthy()
  await click('发布结果')
  await click('确认发布结果')
  await chooseOption(user, await screen.findByLabelText('目标表'), 'detail')
  expect(screen.getByText('seed_id')).toBeTruthy()
  await chooseOption(user, screen.getByLabelText('日期格式'), 'yyyyMMdd')
  await user.clear(screen.getByLabelText('场景'))
  await user.type(screen.getByLabelText('场景'), 'course_feed')
  await click('运行日志')
  expect(screen.queryByRole('textbox', { name: '场景' })).toBeNull()
  await click('查看交付配置')
  expect((screen.getByLabelText('场景') as HTMLInputElement).value).toBe('course_feed')
  expect((screen.getByLabelText('目标表') as HTMLButtonElement).value).toBe('detail')
  await click('核对落表配置')
  expect(writes).toHaveLength(3)
  expect(within(screen.getByRole('dialog')).getByText(/dt=19980423/)).toBeTruthy()
  await click('写入 Hive')
  expect(writes[3]).toMatchObject({
    path: runPath(sample.id) + '/deliver',
    body: { revision: 7, sink: 'detail', format: 'yyyyMMdd', scene: 'course_feed', date: '1998-04-23' },
  })
  expect(await screen.findByText(checkedSQL)).toBeTruthy()
  expect(screen.getByText('查看回执')).toBeTruthy()
  expect(screen.getByRole('region', { name: '任务进度' }).querySelector('[aria-current]')).toBeNull()
  await click('SQL 回查')
  await click('确认SQL 回查')
  await click('容量验收')
  expect(within(screen.getByRole('dialog')).getByText(/27 轮/)).toBeTruthy()
  await click('启动容量验收')
  expect(props.go).toHaveBeenCalledWith('spark', 'graph-g_benchmark')
  expect(writes.map((w) => w.path.split('/').at(-1))).toEqual([
    'approve',
    'predict',
    'publish',
    'deliver',
    'check',
    'benchmark',
  ])
})
it('交付失败在写表阶段停留，查看日志或返回集群列表不会自动重试', async () => {
  const user = userEvent.setup()
  const { props, writes } = create({ ...sample, state: 'failed', phase: 'deliver' })
  render(<Spark {...props} />)
  const progress = await screen.findByRole('region', { name: '任务进度' })
  expect(progress.querySelector('[aria-current="step"]')?.textContent).toContain('写入 Hive')
  await user.click(screen.getByRole('button', { name: '查看运行日志' }))
  expect(screen.getByText('模型工件已封存')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '集群与 Hive' }))
  expect(props.go).toHaveBeenCalledWith('deploy', 'cluster')
  expect(writes).toHaveLength(0)
})
it('写入期间禁止取消和重复提交，指标只按真实输入展示', async () => {
  const { props } = create({ ...sample, state: 'writing' })
  render(<Spark {...props} />)
  expect(await screen.findByText('正在写入 Hive')).toBeTruthy()
  expect(screen.queryByText('取消任务')).toBeNull()
  expect(screen.queryByText('核对落表配置')).toBeNull()
})
it('容量矩阵按输入量和算法独立汇总三轮中位数与最慢耗时', () => {
  const benchmarks = [340, 123, 200].map((total_ms, i) => ({
    rows: 100000,
    algorithm: 2,
    round: i + 1,
    total_ms,
  }))
  render(<Capacity job={{ ...sample, benchmarks }} />)
  const summary = screen.getAllByRole('table')[0]
  expect(within(summary).getByText('0.2 秒')).toBeTruthy()
  expect(within(summary).getByText('0.34 秒')).toBeTruthy()
})

it('概览优先测试集业务指标和实际耗时，保留精确的原始数值并支持按指标对比', async () => {
  const user = userEvent.setup()
  const { props } = create({
    ...sample,
    metrics: {
      'train/loss': 0.6418,
      'test/recall@20': 0.11977061395745883,
      'test/hr@20': 0.72,
      'test/ndcg@20': 0.202,
      'test/coverage': 0.18,
      'valid/hr@20': 0.7,
      peak_heap_bytes: 870003376,
      features_ms: 36909,
      fit_ms: 24218,
      total_ms: 62477,
      deliver_total_ms: 3600000,
    },
  })
  render(<Spark {...props} />)
  expect(await screen.findByText('测试 · 召回率@20')).toBeTruthy()
  expect(screen.getByText('11.98%')).toBeTruthy()
  expect(screen.getByText('1 分 2.477 秒')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '全部指标' }))
  expect(screen.getByText('870 MB')).toBeTruthy()
  expect(screen.getByText('870003376 B')).toBeTruthy()
  expect(screen.getByText('0.11977061395745883')).toBeTruthy()
  expect(screen.getByText('1 时 0 分 0 秒')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '指标对比' }))
  await chooseOption(user, screen.getByLabelText('对比指标'), 'valid/hr@20')
  expect(within(screen.getByRole('figure')).getByText('70%')).toBeTruthy()
})
it('容量图随统计方式切换，缺轮时不伪造统计量', async () => {
  const user = userEvent.setup()
  const benchmarks = [340, 123, 200].map((total_ms, i) => ({
    rows: 100000,
    algorithm: 2,
    round: i + 1,
    total_ms,
    spill_bytes: i * 1000000,
  }))
  render(
    <Capacity
      job={{ ...sample, benchmarks: [...benchmarks, { ...benchmarks[0], algorithm: 0, total_ms: 790 }] }}
    />,
  )
  const plot = within(screen.getByRole('figure'))
  expect(plot.getByText('0.2 秒')).toBeTruthy()
  expect(plot.queryByText('0.79 秒')).toBeNull()
  await chooseOption(user, screen.getByLabelText('容量统计方式'), '2')
  expect(plot.getByText('0.34 秒')).toBeTruthy()
  await chooseOption(user, screen.getByLabelText('容量指标'), 'spill_bytes')
  expect(plot.getByText('2 MB')).toBeTruthy()
})
it('版本已移除时阻止换用其他特征提交', async () => {
  const { props, writes } = create()
  render(<Spark {...props} id="graph-feature-unknown" />)
  expect(await screen.findByText('找不到所选特征版本')).toBeTruthy()
  expect(screen.queryByText('Spark 预检')).toBeNull()
  expect(writes).toHaveLength(0)
})
it('直接使用已保存特征版本时，提示并避开集群里重复的版本名', async () => {
  const user = userEvent.setup()
  const { props, writes } = create(sample, true)
  render(<Spark {...props} id={'graph-feature-' + feature.id} />)
  await user.click(await screen.findByRole('button', { name: '改用 v2' }))
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  expect(await screen.findByRole('dialog')).toBeTruthy()
  expect(writes[0]).toMatchObject({
    path: root + '/plans',
    body: { config: { feature_version: feature.id, version_name: 'v2' } },
  })
})

it('预检核对参数、召回顺序、签名、算子和输入列顺序，兼容 Go 省略未使用的零值参数', () => {
  const input = proposal(config, initial)
  const params = { ...plan.config.params }
  delete params.factors
  delete params.clusters
  const normalized = { ...plan, config: { ...plan.config, params } }
  expect(matchesPlan(normalized, input, feature)).toBe(true)
  for (const altered of [
    { ...plan, columns: plan.columns.slice().reverse() },
    { ...plan, operators: ['sql'] },
    { ...plan, signature: 'old' },
    { ...plan, config: { ...plan.config, params: { ...params, epochs: 2 } } },
    { ...plan, config: { ...plan.config, params: { ...params, routes: params.routes.slice().reverse() } } },
    { ...plan, config: { ...plan.config, params: { ...params, top_k: 1 } } },
    { ...plan, config: { ...plan.config, params: { ...params, factors: 2 } } },
  ])
    expect(matchesPlan(altered, input, feature)).toBe(false)
  expect(sparkReason(config, { ...feature, snapshot_id: 'old' })).toMatch(/快照不匹配/)
})
it('服务端改变参数后不能提交该预检', async () => {
  const { props, writes } = create()
  const user = userEvent.setup()
  const api: API = async <T,>(path: string, body?: unknown) => {
    const result = await props.api<T>(path, body)
    if (path === root + '/plans')
      return { ...plan, config: { ...plan.config, params: { ...plan.config.params, pool: 40 } } } as T
    return result
  }
  render(<Spark {...props} api={api} id="graph" />)
  await user.click(await screen.findByRole('button', { name: 'Spark 预检' }))
  expect(await screen.findByText(/返回的计划与当前配置不符/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: '提交训练' })).toBeNull()
  expect(writes).toHaveLength(1)
})
it.each([
  { rows: receipt.rows.slice(1) },
  { rows: [...receipt.rows.slice(1), ['missing']] },
  { row_count: 10 },
  { subjects: 11 },
  { sql: receipt.sql.replace('course_feed', 'other') },
  { scene: '' },
  { date: '' },
  { verified_at: 'not-a-date' },
])('Hive 回执不完整或与样本不一致，只允许重新回查 %#', async (invalid) => {
  const { props } = create({
    ...sample,
    state: 'delivered',
    generation: 1,
    preview,
    receipt: { ...receipt, ...invalid },
  })
  render(<Spark {...props} />)
  expect(await screen.findByText(/Hive 回执缺失/)).toBeTruthy()
  expect(screen.queryByText('复制 SQL')).toBeNull()
  expect(screen.queryByText('核验 SQL')).toBeNull()
  expect(screen.getByRole('button', { name: 'SQL 回查' }).hasAttribute('disabled')).toBe(false)
})
it('缺少完整推理抽样时禁用发布', async () => {
  const { props } = create({ ...sample, state: 'predicted', preview: preview.slice(1) })
  render(<Spark {...props} />)
  expect(await screen.findByText(/推理抽样缺失/)).toBeTruthy()
  expect(screen.getByRole('button', { name: '发布结果' }).hasAttribute('disabled')).toBe(true)
})
it('Hive 授权变化但修订号未变时，轮询也会收起回执并阻止继续回查', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const job = {
    ...sample,
    plan: { ...sample.plan, hive: true },
    state: 'delivered' as const,
    generation: 1,
    preview,
    receipt,
  }
  const { props, writes } = create(job)
  let visible = true
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (path !== root) return props.api<T>(path, body)
    const item = visible
      ? job
      : { ...job, error: 'Hive 来源授权已变化，已隐藏预览和回执', preview: undefined, receipt: undefined }
    return { ...graph, items: [item] } as T
  }
  await act(async () => {
    render(<Spark {...props} api={api} />)
  })
  expect(screen.getByText(checkedSQL)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'SQL 回查' }))
  const confirm = screen.getByRole('button', { name: '确认SQL 回查' })
  visible = false
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10000)
  })
  expect(screen.queryByText(checkedSQL)).toBeNull()
  expect(screen.getByText('检查 Hive 来源')).toBeTruthy()
  expect(confirm.hasAttribute('disabled')).toBe(true)
  fireEvent.click(confirm)
  expect(writes).toHaveLength(0)
})
it.each(['offline', 'stale'])(
  '审批确认区保持开启时，轮询发现失联或另一会话已推进任务后阻止过时提交 %s',
  async (mode) => {
    // Only advance the request poll. Leave animation frames and input timestamps on the browser clock.
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const { props, writes } = create()
    let first = true
    const api: API = async <T,>(path: string, body?: unknown) => {
      if (path === root) {
        if (first) {
          first = false
          return { ...graph, items: [sample] } as T
        }
        if (mode === 'offline') throw Error('网关断开')
        return { ...graph, items: [{ ...sample, state: 'approved', revision: sample.revision + 1 }] } as T
      }
      return props.api<T>(path, body)
    }
    await act(async () => {
      render(<Spark {...props} api={api} />)
    })
    fireEvent.click(screen.getByRole('button', { name: '批准模型' }))
    fireEvent.change(screen.getByLabelText('审批意见'), { target: { value: '核验完成' } })
    const confirm = screen.getByRole('button', { name: '确认批准模型' })
    expect(confirm.hasAttribute('disabled')).toBe(false)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10000)
    })
    expect(confirm.hasAttribute('disabled')).toBe(true)
    expect(within(screen.getByRole('dialog')).getByRole('alert').textContent).toMatch(
      mode === 'offline' ? /网关断开/ : /任务已更新/,
    )
    fireEvent.click(confirm)
    expect(writes).toHaveLength(0)
  },
)
it('失联时按原任务号核实，连接仍未恢复前阻止重复确认', async () => {
  const { props } = create({ ...sample, state: 'unknown' })
  const user = userEvent.setup()
  const writes: string[] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (body) {
      writes.push(path)
      throw Error('连接中断')
    }
    return props.api<T>(path)
  }
  render(<Spark {...props} api={api} />)
  await user.click(await screen.findByRole('button', { name: '按原号核实' }))
  const send = screen.getByRole('button', { name: /确认按原号核实/ })
  await user.click(send)
  expect(await screen.findByText(/连接中断/)).toBeTruthy()
  expect(send.hasAttribute('disabled')).toBe(true)
  fireEvent.click(send)
  expect(writes).toEqual([runPath(sample.id) + '/retry'])
})
it('取消已登记时继续显示真实状态，不重复发起取消', async () => {
  const { props } = create()
  const user = userEvent.setup()
  let job: Job = { ...sample, state: 'training' }
  let cancels = 0
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (path === runPath(job.id) + '/cancel') {
      cancels++
      job = { ...job, revision: 5 }
      return job as T
    }
    if (path === runPath(job.id)) return job as T
    return props.api<T>(path, body)
  }
  render(<Spark {...props} api={api} />)
  await user.click(await screen.findByRole('button', { name: '取消任务' }))
  await user.click(screen.getByRole('button', { name: '确认取消任务' }))
  expect(await screen.findByText(/已请求取消/)).toBeTruthy()
  expect(screen.getByRole('button', { name: '取消任务' }).hasAttribute('disabled')).toBe(true)
  expect(cancels).toBe(1)
})
it('Spark 画布编辑分支沿用已配参数并绑定同一预检', async () => {
  const user = userEvent.setup()
  const { props, writes } = create()
  render(<Spark {...props} id="graph" />)
  await user.click(await screen.findByRole('button', { name: '添加ItemCF 协同分支' }))
  await user.click(screen.getByRole('button', { name: '移除热门召回分支' }))
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  expect(await screen.findByRole('dialog')).toBeTruthy()
  expect(writes[0]).toMatchObject({
    path: root + '/plans',
    body: {
      config: {
        algorithm: 'rank_lr',
        params: {
          routes: ['content', 'itemcf'],
          epochs: 10,
          timeout: 900,
          pool: 30,
          top_k: 20,
        },
      },
    },
  })
})
it.each([
  ['rank_mlp', '多路 + DNN 精排'],
  ['mlp', '多层感知机 MLP'],
])('Hive 特征 %s 在实际输入行数上训练，隐层与学习率绑定预检，保留任务摘要', async (key, title) => {
  const user = userEvent.setup()
  const { props, writes } = create()
  const hive = { ...feature, hive: true, rows: 8167 }
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (path === '/feature-versions') return { items: [hive] } as T
    const result = await props.api<T>(path, body)
    if (path === root + '/plans') return { ...result, hive: true } as T
    if (path === root + '/runs') return { ...result, plan: { ...(result as Job).plan, hive: true } } as T
    return result
  }
  render(<Spark {...props} api={api} id="graph" />)
  await user.click(await screen.findByRole('button', { name: title }))
  expect(screen.getByRole('button', { name: '保存草稿' }).hasAttribute('disabled')).toBe(false)
  expect(screen.queryByText('公开输入规模')).toBeNull()
  expect((screen.getByLabelText(/Hive 实际输入/) as HTMLInputElement).value).toBe('8,167 行')
  expect((screen.getByLabelText('学习率') as HTMLInputElement).value).toBe('0.05')
  await chooseOption(user, screen.getByLabelText(/隐藏层数/), '3')
  const n = screen.getByLabelText('第 3 层宽度')
  await user.clear(n)
  await user.type(n, '4')
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  const dialog = await screen.findByRole('dialog')
  expect(dialog.textContent).toContain('ReLU · 32 → 16 → 4')
  expect(writes[0]).toMatchObject({
    path: root + '/plans',
    body: {
      rows: 8167,
      config: {
        algorithm: key,
        params: {
          epochs: 10,
          learning_rate: 0.05,
          hidden: [32, 16, 4],
          loss: 'bce',
          routes: key === 'mlp' ? [] : ['popular', 'content'],
        },
      },
    },
  })
  await user.click(within(dialog).getByRole('button', { name: '提交训练' }))
  expect(props.go).toHaveBeenCalledWith('spark', route(sample.id))
})
it('已发布 Hive 来源任务不允许扩容验收，交付日期使用本机当天', async () => {
  const { props } = create({
    ...sample,
    plan: { ...plan, hive: true, rows: 450 },
    preview,
    state: 'published',
  })
  render(<Spark {...props} />)
  const date = (await screen.findByLabelText('业务日期')) as HTMLInputElement
  const now = new Date()
  expect(date.value).toBe(
    new Date(now.getTime() - now.getTimezoneOffset() * 60000).toISOString().slice(0, 10),
  )
  expect(screen.queryByRole('button', { name: '容量验收' })).toBeNull()
})
it('Spark 森林限制与深层参数均纳入核对，拒绝错误的 Hive 来源、样本规模和层宽', () => {
  const input = { ...feature, hive: true, rows: 803 }
  const changes = [
    'fm',
    'rank_fm',
    'forest_classifier',
    'forest_regressor',
    'kmeans',
    'mlp',
    'rank_mlp',
    'isolation_forest',
    'variance',
    'correlation',
  ]
  for (const key of changes) {
    const cfg = sparkConfig(input, [], key)
    const request = proposal(cfg, { ...initial, rows: 803 })
    const current: Plan = { ...plan, ...JSON.parse(JSON.stringify(request)), hive: true }
    expect(matchesPlan(current, request, input)).toBe(true)
    expect(matchesPlan({ ...current, hive: false }, request, input)).toBe(false)
    expect(matchesPlan({ ...current, rows: 1800000 }, request, input)).toBe(false)
    if (current.config.params.hidden) {
      current.config.params.hidden[0] = 123
      expect(matchesPlan(current, request, input)).toBe(false)
    }
    if (current.config.params.forest) {
      expect(current.config.params.forest.trees).toBe(20)
      current.config.params.forest.trees = 300
      expect(matchesPlan(current, request, input)).toBe(false)
      expect(sparkReason(current.config, input)).toContain('最多 100 棵树')
    }
  }
})

it('Spark 草稿保留 MLP 和资源，刷新恢复后仍需重新预检，浏览器与地址不保存参数', async () => {
  const user = userEvent.setup()
  const { props, writes } = create()
  let saved: SparkDraft | undefined
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (path === root + '/drafts') {
      if (!body) return { items: saved ? [saved] : [] } as T
      saved = {
        ...(body as SparkDraft),
        id: 'd1',
        created_at: '2026-12-17T17:05:00Z',
        feature_name: feature.name,
        signature: feature.signature,
      }
      return saved as T
    }
    return props.api<T>(path, body)
  }
  const view = render(<Spark {...props} api={api} id="graph" />)
  await user.click(await screen.findByRole('button', { name: '多路 + DNN 精排' }))
  await chooseOption(user, screen.getByLabelText(/隐藏层数/), '3')
  await chooseOption(user, screen.getByLabelText(/公开输入规模/), '1800000')
  const version = screen.getByLabelText('版本名')
  await user.clear(version)
  await user.type(version, 'mytrial')
  await user.click(screen.getByRole('button', { name: '保存草稿' }))
  await waitFor(() => expect(props.go).toHaveBeenCalledWith('spark', 'graph-draft-d1'))
  expect(saved).toMatchObject({ rows: 1800000, config: { algorithm: 'rank_mlp', version_name: 'mytrial' } })
  expect(JSON.stringify(localStorage)).not.toContain('mytrial')
  expect(JSON.stringify(sessionStorage)).not.toContain('mytrial')
  view.unmount()
  const resumed = render(<Spark {...props} api={api} id="graph-draft-d1" />)
  expect(((await screen.findByLabelText('版本名')) as HTMLInputElement).value).toBe('mytrial')
  expect((screen.getByLabelText(/隐藏层数/) as HTMLButtonElement).value).toBe('3')
  expect((screen.getByLabelText(/公开输入规模/) as HTMLButtonElement).value).toBe('1800000')
  expect(screen.queryByRole('dialog')).toBeNull()
  resumed.unmount()
  render(<Spark {...props} api={api} id="graph" />)
  await user.click(await screen.findByRole('button', { name: '打开草稿' }))
  props.go.mockClear()
  const dialog = await screen.findByRole('dialog')
  await user.click(await within(dialog).findByRole('button', { name: /mytrial/ }))
  expect(props.go).toHaveBeenCalledWith('spark', 'graph-draft-d1')
  expect(writes).toHaveLength(0)
})

it.each(['missing', 'changed'])('Spark 草稿不可用或快照不一致时不默认回退到其他特征 %s', async (kind) => {
  const { props, writes } = create()
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (path === root + '/drafts')
      return {
        items:
          kind === 'missing'
            ? []
            : [{ ...plan, id: 'd1', created_at: '2026-12-17T17:05:00Z', signature: 'different' }],
      } as T
    return props.api<T>(path, body)
  }
  render(<Spark {...props} api={api} id="graph-draft-d1" />)
  expect((await screen.findByRole('alert')).textContent).toContain(kind === 'missing' ? '找不到' : '不匹配')
  expect(screen.queryByRole('button', { name: 'Spark 预检' })).toBeNull()
  expect(writes).toHaveLength(0)
})

const selectedMetrics = {
  'train/selected': 2,
  'train/retention': 0.5,
  'train/selected_0': 1,
  'train/selected_1': 0,
  'train/selected_2': 1,
  'train/selected_3': 0,
}
it.each([
  ['variance', '方差筛选'],
  ['correlation', '相关性筛选'],
])('Spark 独立%s 在训练完成后按原始列序显示筛选报告，无模型审批或交付', async (key, name) => {
  const user = userEvent.setup()
  const { props, writes } = create({ ...sample, metrics: selectedMetrics })
  const view = render(<Spark {...props} id="graph" />)
  await user.click(await screen.findByRole('button', { name }))
  expect(screen.queryByText('推理顺序')).toBeNull()
  const variance = screen.getByLabelText('方差下限')
  await user.clear(variance)
  await user.type(variance, '0.03')
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  const dialog = await screen.findByRole('dialog')
  expect(dialog.textContent).toContain('方差下限 0.03')
  expect(dialog.textContent).not.toContain('训练完成需单独审批')
  expect(writes[0]).toMatchObject({
    path: root + '/plans',
    body: {
      config: {
        algorithm: key,
        params: { variance: 0.03, correlation: key === 'variance' ? 0 : 0.95, selector: '' },
      },
    },
  })
  await user.click(within(dialog).getByRole('button', { name: '提交训练' }))
  await waitFor(() => expect(props.go).toHaveBeenCalledWith('spark', props.id))
  view.unmount()
  render(<Spark {...props} />)
  const kept = await screen.findByRole('list', { name: '保留列' })
  const removed = screen.getByRole('list', { name: '未保留列' })
  expect(
    within(kept)
      .getAllByRole('listitem')
      .map((i) => i.textContent),
  ).toEqual(['count', 'ratio'])
  expect(
    within(removed)
      .getAllByRole('listitem')
      .map((i) => i.textContent),
  ).toEqual(['sum', 'day'])
  expect(screen.getByRole('status').textContent).toContain('筛选完成')
  expect(screen.queryByText(/等待审批/)).toBeNull()
  expect(screen.queryByRole('button', { name: /批准模型|发布结果|批量推理|拒绝模型|容量验收/ })).toBeNull()
  expect(screen.getByText('50%')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '打开特征工程' }))
  expect(props.go).toHaveBeenCalledWith('features', feature.id)
  expect(writes).toHaveLength(2)
})
it('Spark 筛选结果不完整或统计不符时拒绝推测列的保留状态', async () => {
  const { props } = create({
    ...sample,
    plan: { ...plan, ...proposal(sparkConfig(feature, [], 'variance'), initial) },
    metrics: { ...selectedMetrics, 'train/selected_1': 1 },
  })
  render(<Spark {...props} />)
  expect((await screen.findByRole('alert')).textContent).toContain('筛选标记不完整')
  expect(screen.queryByRole('list', { name: '保留列' })).toBeNull()
  expect(screen.queryByRole('button', { name: '批准模型' })).toBeNull()
})
it('Spark 孤立森林约束采样数量，保留二元标签复核预算及后续推理', async () => {
  const user = userEvent.setup()
  const { props, writes } = create({ ...sample, metrics: { 'test/flag_rate': 0.05, 'model/threshold': 0.6 } })
  const view = render(<Spark {...props} id="graph" />)
  await user.click(await screen.findByRole('button', { name: '孤立森林' }))
  expect((screen.getByLabelText('树数') as HTMLInputElement).max).toBe('100')
  expect((screen.getByLabelText('最大深度') as HTMLInputElement).max).toBe('10')
  const max = screen.getByLabelText('单树采样上限') as HTMLInputElement
  expect(max.max).toBe('1024')
  await user.clear(max)
  await user.type(max, '1025')
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  expect(writes).toHaveLength(0)
  await user.clear(max)
  await user.type(max, '1024')
  const ratio = screen.getByLabelText('预期异常比例')
  await user.clear(ratio)
  await user.type(ratio, '0.025')
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  const dialog = await screen.findByRole('dialog')
  expect(dialog.textContent).toContain('预期异常比例 2.5%')
  expect(writes[0]).toMatchObject({
    body: {
      config: {
        algorithm: 'isolation_forest',
        params: {
          forest: { trees: 20, depth: 8, max_samples: 1024, review_budget: 20, contamination: 0.025 },
        },
      },
    },
  })
  await user.click(within(dialog).getByRole('button', { name: '提交训练' }))
  await waitFor(() => expect(props.go).toHaveBeenCalledWith('spark', props.id))
  view.unmount()
  render(<Spark {...props} />)
  expect(await screen.findByText('测试 · 异常标记率')).toBeTruthy()
  await user.click(await screen.findByRole('button', { name: '批准模型' }))
  await user.type(screen.getByLabelText('审批意见'), '确认异常检测阈值')
  await user.click(screen.getByRole('button', { name: '确认批准模型' }))
  expect(await screen.findByRole('button', { name: '批量推理' })).toBeTruthy()
})

const gpu = { device: 'Test CUDA', version: '2.7', memory_mb: 8192 }
const torchStatus = { ...gpu, free_mb: 4096, enabled: true, reason: '' }
it('LLM4Rec 按工作器反馈提示依赖与本地权重，保留编辑和草稿入口', async () => {
  const user = userEvent.setup()
  const { props } = create()
  let ready = false
  const api: API = async <T,>(path: string, body?: unknown) =>
    path === root
      ? ({ ...graph, torch: { ...torchStatus, llm4rec_weights: ready, llm4rec_runtime: ready } } as T)
      : props.api<T>(path, body)
  render(<Spark {...props} api={api} id="graph-gpu" />)
  await user.click(await screen.findByRole('button', { name: 'LLM4Rec' }))
  const device = within(screen.getByRole('region', { name: 'GPU 执行环境' }))
  expect((await device.findByRole('alert')).textContent).toMatch(
    /safetensors.*缺少本地权重.*model\.safetensors/,
  )
  expect(screen.getByRole('button', { name: '保存草稿' }).hasAttribute('disabled')).toBe(false)
  fireEvent.change(screen.getByLabelText('序列长度'), { target: { value: '35' } })
  ready = true
  await user.click(device.getByRole('button', { name: '刷新 GPU 环境' }))
  expect(await device.findByText(/权重可读/)).toBeTruthy()
  expect(device.queryByRole('alert')).toBeNull()
  expect((screen.getByLabelText('序列长度') as HTMLInputElement).value).toBe('35')
})
it('PyTorch 模型目录按架构绑定完整参数，验证预检环境及所有二级参数', () => {
  expect(torchKeys).toHaveLength(27)
  for (const key of torchKeys) {
    const m = architecture(key)
    const source = m.regression ? { ...feature, recommendation: false, label_kind: 'regression' } : feature
    const cfg = sparkConfig(source, [], key)
    const t = cfg.params.torch!
    expect(t).toMatchObject({
      optimizer: 'adamw',
      batch_size: 128,
      sampling: m.retrieval ? 'uniform' : 'observed',
    })
    expect(cfg.params).toMatchObject({
      top_k: m.recommendation ? 10 : 0,
      loss: m.regression ? 'mse' : m.retrieval ? 'bpr' : 'bce',
      epochs: 10,
      learning_rate: 0.001,
      routes: [],
    })
    if (m.secondary) {
      expect(sparkReason(cfg, source)).toContain('次目标')
      t.secondary_version = 'fv2'
    }
    if (m.scene) {
      expect(sparkReason(cfg, source)).toContain('场景')
      t.scene_index = 0
    }
    expect(sparkReason(cfg, source)).toBe('')
    const request = proposal(cfg, { ...initial, rows: 100000 })
    const response: Plan = { ...plan, ...JSON.parse(JSON.stringify(request)) }
    expect(matchesPlan(response, request, source)).toBe(false)
    response.gpu = gpu
    expect(matchesPlan(response, request, source)).toBe(true)
    response.config.params.torch!.amp = false
    expect(matchesPlan(response, request, source)).toBe(false)
  }
})

it('Hive 特征可打开 GPU，关联同切分次目标，恢复草稿并确认提交计划', async () => {
  const user = userEvent.setup()
  const { props, writes } = create()
  const source = { ...feature, hive: true, rows: 8176 }
  const second = { ...source, id: 'second', name: '次目标', recipe: { ...source.recipe, threshold: 5 } }
  let draft: SparkDraft | undefined
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (path === '/feature-versions')
      return { items: [source, second, { ...second, id: 'other', snapshot_id: 'unrelated' }] } as T
    if (path === root) return { ...graph, torch: torchStatus } as T
    if (path === root + '/drafts') {
      if (!body) return { items: [draft] } as T
      draft = {
        ...(body as SparkDraft),
        id: 'd_gpu',
        created_at: sample.created_at,
        feature_name: feature.name,
        signature: feature.signature,
        hive: true,
      }
      return draft as T
    }
    const res = await props.api<T>(path, body)
    if (path === root + '/plans') return { ...res, hive: true, gpu } as T
    if (path === root + '/runs') return { ...res, plan: { ...(res as Job).plan, hive: true, gpu } } as T
    return res
  }
  const view = render(<Spark {...props} api={api} id="graph" />)
  await user.click(await screen.findByRole('button', { name: 'MMoE' }))
  expect((screen.getByLabelText('运行环境') as HTMLButtonElement).value).toBe('gpu')
  expect((screen.getByLabelText(/Hive 实际输入/) as HTMLInputElement).value).toBe('8,176 行')
  const targets = screen.getByRole('combobox', { name: '次目标标签版本' }) as HTMLButtonElement
  expect(await optionValues(user, targets)).toEqual(['', 'second'])
  await chooseOption(user, targets, 'second')
  fireEvent.change(screen.getByLabelText('专家数量'), { target: { value: '6' } })
  await chooseOption(user, screen.getByLabelText('优化器'), 'adam')
  await user.click(screen.getByRole('button', { name: '保存草稿' }))
  await waitFor(() => expect(props.go).toHaveBeenCalledWith('spark', 'graph-draft-d_gpu'))
  expect(draft).toMatchObject({
    config: {
      algorithm: 'torch_mmoe',
      params: { torch: { experts: 6, secondary_version: 'second', optimizer: 'adam' } },
    },
  })
  view.unmount()
  render(<Spark {...props} api={api} id="graph-draft-d_gpu" />)
  await screen.findByText('Test CUDA')
  expect((screen.getByLabelText('专家数量') as HTMLInputElement).value).toBe('6')
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  const dialog = await screen.findByRole('dialog')
  expect(dialog.textContent).toContain('Test CUDA')
  expect(dialog.textContent).toContain('3 项参数变化')
  expect(writes[0]).toMatchObject({ path: root + '/plans', body: { rows: 8176, config: draft?.config } })
  await user.click(within(dialog).getByRole('button', { name: '提交训练' }))
  expect(writes[1]).toEqual({ path: root + '/runs', body: { plan_id: plan.id, digest: plan.digest } })
})

it('未启用 GPU 时保留草稿，禁止预检和规模扩展，切换回 Spark CPU 清空 PyTorch 字段', async () => {
  const user = userEvent.setup()
  const { props, writes } = create()
  render(<Spark {...props} id="graph-gpu" />)
  await screen.findByText(/未连接授权 GPU/)
  expect(screen.getByRole('button', { name: 'Spark 预检' }).hasAttribute('disabled')).toBe(true)
  expect(screen.getByRole('button', { name: '保存草稿' }).hasAttribute('disabled')).toBe(false)
  expect((screen.getByLabelText(/公开输入规模/) as HTMLInputElement).value).toBe('100,000 行')
  await user.click(screen.getByRole('button', { name: 'SASRec' }))
  expect(screen.queryByText('隐藏层数')).toBeNull()
  fireEvent.change(screen.getByLabelText('注意力头数'), { target: { value: '3' } })
  expect(screen.getByText(/必须是注意力头数的整数倍/)).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '多路 + LR 精排' }))
  expect(screen.queryByText('嵌入维度')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  await screen.findByRole('dialog')
  expect((writes[0].body as Plan).config.params.torch).toBeUndefined()
})
it('显示训练损失与 GPU 实测，按实际轮次对齐稀疏曲线，审批后进入 GPU 推理', async () => {
  const user = userEvent.setup()
  const input = proposal(sparkConfig(feature, [], 'torch_sasrec'), { ...initial, rows: 100000 })
  const { props, writes } = create({
    ...sample,
    plan: { ...plan, ...input, gpu },
    model_digest: 'checkpoint',
    torch: {
      device: gpu.device,
      torch_version: gpu.version,
      best_epoch: 1,
      epochs: [
        { epoch: 1, 'train/loss': 0.45, 'valid/loss': 0.51, lr: 0.001, gpu_memory_mb: 1024 },
        {
          epoch: 2,
          'train/loss': 0.4,
          'valid/loss': 0.55,
          'valid/auc': 0.71,
          lr: 0.0008,
          gpu_memory_mb: 1280,
        },
      ],
    },
  })
  render(<Spark {...props} />)
  expect((await screen.findByRole('progressbar')).getAttribute('aria-valuenow')).toBe('2')
  expect(screen.getByText('Epoch 1')).toBeTruthy()
  expect(screen.getByText('1,280 MiB')).toBeTruthy()
  expect((await screen.findByRole('button', { name: '曲线 AUC' })).textContent).toBe('[[2]]')
  await user.click(screen.getByRole('button', { name: '明细' }))
  const table = screen.getByRole('region', { name: '各轮训练明细' })
  expect(within(table).getByText('0.71')).toBeTruthy()
  expect(within(table).getByText('—')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '批准模型' }))
  expect(screen.getByRole('dialog').textContent).toContain('最佳检查点 · Epoch 1')
  await user.type(screen.getByLabelText('审批意见'), '已复核指标')
  await user.click(screen.getByRole('button', { name: '确认批准模型' }))
  await user.click(await screen.findByRole('button', { name: '批量推理' }))
  expect(screen.getByRole('dialog').textContent).toContain('授权 GPU')
  await user.click(screen.getByRole('button', { name: '确认批量推理' }))
  expect(await screen.findByText('m1')).toBeTruthy()
  expect(writes.map((row) => row.path.split('/').at(-1))).toEqual(['approve', 'predict'])
})

it('PyTorch 训练曲线按模型版本和实际轮次对比，可切换指标和取消选择', async () => {
  const user = userEvent.setup()
  const cfg = proposal(sparkConfig(feature, [], 'torch_dnn'), { ...initial, rows: 100000 })
  const jobs = ['v1', 'v2'].map((version_name, i) => ({
    ...sample,
    id: version_name,
    plan: { ...plan, ...cfg, gpu, config: { ...cfg.config, version_name } },
    torch: {
      best_epoch: 1,
      device: gpu.device,
      torch_version: gpu.version,
      epochs: [
        { epoch: 1, 'valid/loss': 0.5, 'train/loss': 0.7, lr: 0.001 },
        ...(i === 1 ? [{ epoch: 2, 'valid/loss': 0.4, 'train/loss': 0.5, lr: 0.0005 }] : []),
      ],
    },
  }))
  render(<Compare jobs={jobs} />)
  await user.click(screen.getByText(/对比 PyTorch 训练曲线/))
  const chart = await screen.findByRole('button', { name: '曲线 valid/loss' })
  expect(chart.textContent).toBe('[[1],[1,2]]')
  await chooseOption(user, screen.getByLabelText('训练曲线指标'), 'lr')
  await user.click(screen.getByRole('checkbox', { name: /v1/ }))
  expect(screen.getByRole('button', { name: '曲线 lr' }).textContent).toBe('[[1,2]]')
})

it('手填版本号在切换运行环境和 PyTorch 模型时不应回退到已占用版本', async () => {
  const user = userEvent.setup()
  const prior = {
    ...sample,
    plan: {
      ...plan,
      ...proposal(sparkConfig(feature, [], 'torch_deepfm'), { ...initial, rows: 100000 }),
      gpu,
    },
  }
  const { props, writes } = create(prior, true)
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (path === root) return { ...graph, torch: torchStatus, items: [prior] } as T
    const response = await props.api<T>(path, body)
    if (path === root + '/plans') return { ...response, gpu } as T
    return response
  }
  render(<Spark {...props} api={api} id="graph" />)
  const version = await screen.findByLabelText('版本名')
  await user.clear(version)
  await user.type(version, 'trial-07')
  await user.click(screen.getByRole('button', { name: '双塔召回' }))
  await user.click(screen.getByRole('button', { name: 'DeepFM' }))
  expect((version as HTMLInputElement).value).toBe('trial-07')
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  expect(writes[0]).toMatchObject({
    body: { config: { version_name: 'trial-07', algorithm: 'torch_deepfm' } },
  })
})

it('PyTorch 对比图选取超过调色板长度的两个不同版本，图例仍应可区分', async () => {
  const user = userEvent.setup()
  const jobs = Array.from({ length: 10 }, (_, index) => ({
    ...sample,
    id: 'job' + index,
    plan: { ...plan, gpu, config: { ...plan.config, version_name: 'v' + (index + 1) } },
    torch: {
      device: gpu.device,
      torch_version: gpu.version,
      best_epoch: 1,
      epochs: [{ epoch: 1, 'valid/loss': 0.5 }],
    },
  }))
  render(<Compare jobs={jobs} />)
  await user.click(screen.getByText(/对比 PyTorch 训练曲线/))
  const list = await screen.findByRole('group', { name: '选择训练曲线版本' })
  const inputs = within(list).getAllByRole('checkbox')
  await user.click(inputs[9])
  const colors = [0, 1, 2, 9].map((i) => inputs[i].closest('label')!.querySelector('i')!.style.background)
  expect(new Set(colors).size).toBe(4)
})
