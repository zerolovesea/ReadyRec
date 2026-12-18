import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { GraphWorkspace } from './JobPage'
import { SparkHistory } from './History'
import { Compare, Metrics } from './Metrics'
import { SnapshotTraining } from './Snapshot'
import { root, route, runPath, type Job, type Graph } from './model'
import { torchDefaults } from '../trainer/torch'
import type { API } from '../ui'

vi.mock('@xyflow/react', () => ({ Background: () => null, Controls: () => null, ReactFlow: () => null }))
if (!HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true
  }
  HTMLDialogElement.prototype.close = function () {
    this.open = false
  }
}
afterEach(cleanup)
const snapshot = {
  id: 'seed.12345678',
  name: '测试快照',
  feature_date: '2026-11-26',
  label_date: '2026-12-03',
  columns: ['value', 'ratio'],
  folds: { train: 80, valid: 10, test: 10 },
  positive: 41,
  negative: 59,
  app: 'application_123_456',
  digest: 'a'.repeat(64),
}
const gpu = { device: 'CUDA', version: '2.9.0', memory_mb: 4096 }
const job: Job = {
  id: 'g_run',
  state: 'trained',
  phase: 'train',
  revision: 3,
  digest: 'job',
  created_at: '2026-12-15T09:00:00Z',
  updated_at: '2026-12-15T09:05:00Z',
  error: '',
  logs: ['完成训练'],
  applications: [snapshot.app],
  targets: [],
  metrics: { 'test/auc': 0.75 },
  plan: {
    id: 'p_plan',
    digest: 'sealed',
    signature: 'signature',
    operators: [],
    expires: '2099-12-15T09:00:00Z',
    rows: 100,
    executors: 1,
    cores: 1,
    memory_mb: 1024,
    columns: snapshot.columns,
    feature_name: snapshot.name,
    config: {
      name: snapshot.name,
      version_name: 'mlp-v1',
      feature_version: snapshot.id,
      algorithm: 'torch_mlp',
      params: torchDefaults('torch_mlp'),
    },
    snapshot,
    gpu,
    hive: true,
  },
}
const graph: Graph = {
  snapshots: [snapshot],
  enabled: true,
  reason: '',
  items: [job],
  database: 'test',
  prefix: 'demo',
  queue: 'default',
  torch: { ...gpu, free_mb: 2000, reason: '', enabled: true },
}
function propsFor(current = job, catalog = graph) {
  const writes: { path: string; body: unknown }[] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (path === root) return catalog as T
    if (path === runPath(current.id)) return current as T
    writes.push({ path, body })
    return current as T
  }
  return { writes, props: { api, go: vi.fn(), project: 'p', id: route(job.id), notice: vi.fn() } }
}

it('仅在当前项目存在已登记快照时展示训练入口', async () => {
  const { props } = propsFor(job, { ...graph, snapshots: [] })
  render(<SparkHistory {...props} />)
  await userEvent.click(screen.getByRole('button', { name: '任务记录' }))
  await screen.findByRole('button', { name: '查看' })
  expect(screen.queryByRole('button', { name: '集群快照训练' })).toBeNull()
  expect(screen.getByText('训练完成')).toBeTruthy()
  expect(screen.queryByText('等待审批')).toBeNull()
})

it('空项目可直接选择已登记快照并按真实样本量展示切分比例', async () => {
  const custom = { ...snapshot, folds: { train: 70, valid: 20, test: 10 } }
  const { props } = propsFor(job, { ...graph, items: [], snapshots: [custom] })
  render(<SparkHistory {...props} offerSnapshot />)
  await userEvent.click(await screen.findByRole('button', { name: '集群快照训练' }))
  const dialog = within(screen.getByRole('dialog', { name: '集群快照训练' }))
  expect(dialog.getByText('训练 70% · 70')).toBeTruthy()
  expect(dialog.getByText('验证 20% · 20')).toBeTruthy()
})

it('从记录查看快照合同并仅提交摘要、版本和训练参数', async () => {
  const { props, writes } = propsFor()
  render(<SparkHistory {...props} />)
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: '任务记录' }))
  await user.click(await screen.findByRole('button', { name: '集群快照训练' }))
  const dialog = within(screen.getByRole('dialog', { name: '集群快照训练' }))
  expect(dialog.getByText(snapshot.name)).toBeTruthy()
  expect(dialog.getByText(snapshot.feature_date)).toBeTruthy()
  expect(dialog.getByText(snapshot.label_date)).toBeTruthy()
  expect(dialog.getByText(/训练 80% · 80/)).toBeTruthy()
  expect(dialog.getByText('value')).toBeTruthy()
  await user.type(dialog.getByRole('textbox', { name: '版本名' }), 'mlp-v1')
  const submit = dialog.getByRole('button', { name: '提交训练' })
  const set = (name: string, value: number) =>
    fireEvent.change(dialog.getByRole('spinbutton', { name }), { target: { value: String(value) } })
  set('学习率', 0)
  await user.click(submit)
  expect(dialog.getByRole('alert').textContent).toContain('学习率')
  expect(writes).toHaveLength(0)
  set('训练轮数', 5)
  set('批大小', 64)
  set('学习率', 0.002)
  await user.click(submit)
  await waitFor(() => expect(props.go).toHaveBeenCalledWith('spark', route(job.id)))
  expect(writes).toEqual([
    {
      path: root + '/snapshots/' + snapshot.id + '/train',
      body: {
        digest: snapshot.digest,
        version_name: 'mlp-v1',
        epochs: 5,
        batch_size: 64,
        learning_rate: 0.002,
      },
    },
  ])
})

it('快照摘要变更后阻止提交，与请求不符的回执不导航', async () => {
  const { props, writes } = propsFor({ ...job, plan: { ...job.plan, snapshot: undefined } })
  const config = { ...props, source: snapshot, error: '', back: vi.fn(), done: vi.fn() }
  const updated = { ...graph, snapshots: [{ ...snapshot, digest: 'b'.repeat(64) }] }
  const view = render(<SnapshotTraining {...config} graph={updated} />)
  expect(screen.getByRole('alert').textContent).toContain('快照已变更')
  expect((screen.getByRole('button', { name: '提交训练' }) as HTMLButtonElement).disabled).toBe(true)
  view.rerender(<SnapshotTraining {...config} graph={graph} />)
  await userEvent.type(screen.getByRole('textbox', { name: '版本名' }), 'mlp-v1')
  await userEvent.click(screen.getByRole('button', { name: '提交训练' }))
  expect((await screen.findByRole('alert')).textContent).toContain('不一致')
  expect(writes).toHaveLength(1)
  expect(props.go).not.toHaveBeenCalled()
})

it('快照对比按版本和实际维度区分，混淆矩阵需要匹配完整测试折', () => {
  const metrics = { 'test/tp': 3, 'test/fn': 1, 'test/fp': 2, 'test/tn': 4 }
  const view = render(<Metrics job={{ ...job, metrics }} />)
  const table = within(screen.getByRole('table', { name: '测试集分类结果' }))
  expect(table.getByRole('row', { name: /正样本 3 命中 1 漏报 4/ })).toBeTruthy()
  view.rerender(<Metrics job={{ ...job, metrics: { ...metrics, 'test/fp': 3 } }} />)
  expect(screen.queryByRole('table', { name: '测试集分类结果' })).toBeNull()
  view.rerender(<Compare jobs={[job]} />)
  expect(screen.getByText('快照 · 2 列 · 100 行')).toBeTruthy()
})

it('已完成的快照任务仅保留训练监控、指标与日志，隐藏其他阶段及原始输出', async () => {
  const { props } = propsFor({ ...job, preview: [['hidden-value']], decision: 'hidden-reason' })
  render(<GraphWorkspace {...props} />)
  await screen.findByRole('button', { name: '训练指标' })
  expect(screen.getByRole('region', { name: 'PyTorch 训练监控' })).toBeTruthy()
  expect(screen.getByText('训练完成')).toBeTruthy()
  expect(screen.queryByText(/审批|批准|推理|发布|交付|回查|复制配置|指标对比|执行计划|hidden-/)).toBeNull()
  await userEvent.click(screen.getByRole('button', { name: '运行日志' }))
  expect(screen.getByText('完成训练')).toBeTruthy()
})

it.each([
  ['training', '取消任务'],
  ['failed', '按原任务重试'],
] as const)('训练专用任务在 %s 可进行 %s', async (state, action) => {
  const { props } = propsFor({ ...job, state })
  render(<GraphWorkspace {...props} />)
  await userEvent.click(await screen.findByRole('button', { name: action }))
  expect(screen.getByRole('dialog', { name: action })).toBeTruthy()
  expect(screen.queryByRole('button', { name: '批准模型' })).toBeNull()
})

it('直接打开快照的复制地址时拒绝回填普通训练表单', async () => {
  const { props } = propsFor()
  render(<GraphWorkspace {...props} id={'graph-copy-' + job.id} />)
  expect((await screen.findByRole('alert')).textContent).toContain('无法复制配置')
  expect(screen.queryByRole('button', { name: '提交训练' })).toBeNull()
})
