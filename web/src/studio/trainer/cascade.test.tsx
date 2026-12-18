import { chooseOption } from '../../shared/choice.test-utils'
import { NodeChangeset } from '@xyflow/react'
import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, within, fireEvent, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import type { ReactFlowProps } from '@xyflow/react'
import type { FeatureVersion } from '../data/types'
import type { API } from '../ui'
import { GraphWorkspace } from '../spark/JobPage'
import { CascadeRuns } from '../spark/CascadeDetails'
import { ModelPicker } from '../delivery/ModelPicker'
import { SparkHistory } from '../spark/History'
import {
  build,
  changeStage,
  template,
  insert,
  makeNode,
  remove,
  editEdge,
  output,
  scope,
  replaceModel,
  validateFlow,
  type Flow,
} from './cascade'
import { matchesPlan, root, route, runPath, type Plan, type Job, type Graph } from '../spark/model'
import { isTorch } from './torch'
import type { components } from '../spark/contracts'

vi.mock('../MetricPlot', () => ({
  MetricPlot: ({ metric }: { metric: string }) => <span>{metric}曲线</span>,
}))

vi.mock('@xyflow/react', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@xyflow/react')>()),
  Background: () => null,
  Controls: () => null,
  ReactFlow: ({ nodes, edges, onNodeClick, onEdgeClick, onNodesChange, onConnect }: ReactFlowProps) => (
    <>
      {nodes?.map((n) => (
        <div key={n.id} data-testid={n.id} onClick={(e) => onNodeClick?.(e, n)}>
          {n.data.label as ReactNode}
        </div>
      ))}
      {edges?.map((e) => (
        <button key={e.id} onClick={(ev) => onEdgeClick?.(ev, e)}>
          {e.id}
        </button>
      ))}
      <button
        onClick={() =>
          onNodesChange?.(
            new NodeChangeset([{ id: 'n2', type: 'position', position: { x: 112.25, y: 207.9 } }]),
          )
        }
      >
        移动
      </button>
      <button
        onClick={() => onConnect?.({ source: 'n2', target: 'n4', sourceHandle: null, targetHandle: null })}
      >
        拖拽跨级
      </button>
      <button
        onClick={() => onConnect?.({ source: 'n4', target: 'n2', sourceHandle: null, targetHandle: null })}
      >
        反向拖拽
      </button>
    </>
  ),
}))
if (!HTMLDialogElement.prototype.showModal) {
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true
  }
  HTMLDialogElement.prototype.close = function () {
    this.open = false
  }
}
afterEach(cleanup)

const feature: FeatureVersion = {
  id: 'f1',
  name: '轨迹',
  hive: true,
  rows: 24000,
  columns: ['price', 'cnt'],
  label_kind: 'binary',
  snapshot_id: 'snap1',
  signature: 'sig',
  recommendation: true,
  recipe: {
    name: '轨迹',
    snapshot_id: 'snap1',
    label_kind: 'binary',
    label: 'y',
    threshold: 1,
    group: 'genre',
    user: 'u',
    item: 'i',
    time: 'ts',
    weight: '',
    available: '',
    nodes: [],
  },
}
const flow = (): Flow => ({
  name: '多路推荐',
  version_name: 'v1',
  feature_version: 'f1',
  nodes: template(feature, true),
})
const gpu = { device: 'CUDA', version: '2.10', memory_mb: 1000, code_digest: 'worker' }
type Proposal = components['schemas']['Proposal']
function seal(input: Proposal): Plan {
  return {
    ...input,
    feature_name: feature.name,
    columns: feature.columns,
    operators: [],
    id: 'p_flow',
    signature: feature.signature,
    digest: 'seal',
    hive: true,
    expires: '2099-01-01T00:00:00Z',
    node_gpus: Object.fromEntries(
      input.cascade!.nodes.filter((n) => isTorch(n.config.algorithm)).map((n) => [n.id, gpu]),
    ),
  }
}
const job: Job = {
  id: 'g_1',
  plan: seal(build(flow(), feature)),
  state: 'trained',
  digest: 'weights',
  revision: 3,
  created_at: '2026-12-15T09:00:00Z',
  updated_at: '2026-12-15T09:01:00Z',
  error: '',
  targets: [],
  applications: [],
  metrics: { rows: 24000 },
  logs: [],
  node_runs: flow().nodes.map((n) => ({
    id: n.id,
    state: 'trained',
    metrics: { 'test/auc': 0.724 },
    train_app: 'app_' + n.id,
  })),
}
function fixture(id = 'graph-cascade', versions = [feature]) {
  const writes: { path: string; body: Proposal }[] = []
  const graph: Graph = {
    enabled: true,
    queue: 'default',
    reason: '',
    database: 'demo',
    prefix: 'test',
    items: [],
    torch: { ...gpu, reason: '', free_mb: 500, enabled: true },
  }
  let plan = job.plan
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (path === '/feature-versions') return { items: versions } as T
    if (path === root) return graph as T
    if (path === runPath(job.id)) return job as T
    if (!body) return { items: [] } as T
    writes.push({ path, body: body as Proposal })
    if (path === root + '/plans') {
      plan = seal(body as Proposal)
      return plan as T
    }
    if (path === root + '/drafts') return { ...seal(body as Proposal), created_at: job.created_at } as T
    if (path === root + '/runs') return { ...job, plan, state: 'training' } as T
    throw Error(path)
  }
  const props = { api, id, project: 'p', go: vi.fn(), notice: vi.fn() }
  render(<GraphWorkspace {...props} />)
  return { writes, go: props.go }
}
const button = (name: string) => screen.getByRole('button', { name })

it('单模型转入编排保留 HSTU 的参数、资源、版本和召回位置', async () => {
  const user = userEvent.setup()
  const { writes } = fixture('graph-gpu')
  expect(((await screen.findByLabelText('节点模型')) as HTMLButtonElement).value).toBe('torch_hstu')
  fireEvent.change(screen.getByLabelText('序列长度'), { target: { value: '48' } })
  fireEvent.change(screen.getByLabelText('版本名'), { target: { value: 'experiment2' } })
  await chooseOption(user, screen.getByLabelText('每个执行器核数'), '2')
  await user.click(button('混合编排'))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect((screen.getByLabelText('序列长度') as HTMLInputElement).value).toBe('48')
  await user.click(button('保存草稿'))
  const nodes = writes[0].body.cascade!.nodes
  expect(nodes[1]).toMatchObject({
    stage: 'recall',
    cores: 2,
    config: {
      algorithm: 'torch_hstu',
      version_name: 'experiment2',
      params: { torch: { sequence_length: 48 } },
    },
  })
  expect(nodes[3].config.algorithm).toBe('torch_wukong')
})

it('HiNet 要求场景和次标签，只能替换末节点，封存计划包含两个绑定', async () => {
  const user = userEvent.setup()
  const second = { ...feature, id: 'f2', name: '转化', recipe: { ...feature.recipe, label: 'converted' } }
  const { writes } = fixture('graph-cascade', [feature, second])
  await user.click(await screen.findByTestId('n3'))
  expect(button('HiNet').getAttribute('aria-disabled')).toBe('true')
  await user.click(button('编排设置'))
  await user.click(button('HiNet'))
  await user.click(button('替换并配置'))
  expect(screen.getByRole('status').textContent).toContain('次目标')
  await chooseOption(user, screen.getByLabelText('次目标标签版本'), 'f2')
  expect(screen.getByRole('status').textContent).toContain('场景')
  await chooseOption(user, screen.getByLabelText('场景字段'), '1')
  fireEvent.change(screen.getByLabelText('专家数量'), { target: { value: '5' } })
  await user.click(button('Spark 预检'))
  const box = await screen.findByRole('dialog', { name: '确认 Spark 计划' })
  expect(box.textContent).toContain('场景 cnt')
  expect(writes[0].body.config).toMatchObject({
    algorithm: 'torch_hinet',
    params: { torch: { scene_index: 1, secondary_version: 'f2', experts: 5 } },
  })
  const nodes = writes[0].body.cascade!.nodes
  expect(nodes.at(-1)!.config.algorithm).toBe('torch_hinet')
  const broken = [...nodes]
  broken[3] = { ...broken[3], config: { ...broken[3].config, algorithm: 'torch_hinet' } }
  expect(validateFlow({ ...flow(), nodes: broken }, feature)).toContain('仅限最终节点')
  await user.click(within(box).getByRole('button', { name: '提交训练' }))
  expect(writes[1]).toEqual({ path: root + '/runs', body: { plan_id: 'p_flow', digest: 'seal' } })
})

it('单模型的召回分支可升级为可训练 GPU 节点并保留原排序模型', async () => {
  const user = userEvent.setup(),
    { writes } = fixture('graph')
  await user.click(await screen.findByRole('button', { name: '替换召回分支 · 热门召回' }))
  await user.click(button('转入混合编排'))
  const picker = within(screen.getByRole('dialog', { name: '选择节点模型' }))
  await user.click(picker.getByRole('button', { name: '双塔' }))
  await user.click(button('Spark 预检'))
  await screen.findByRole('dialog', { name: '确认 Spark 计划' })
  const nodes = writes[0].body.cascade!.nodes
  expect(nodes.map((n) => n.config.algorithm)).toEqual(['torch_two_tower', 'content', 'rank_lr'])
  expect(nodes.at(-1)).toMatchObject({ inputs: ['n1', 'n2'], limit: 20, config: { params: { epochs: 10 } } })
})

it('全图限制输出和环节顺序，允许跨级扇入扇出，插入并删除中间环节恢复连线', () => {
  const f = flow()
  expect(validateFlow(f, feature)).toBe('')
  expect(editEdge(f.nodes, 'n4', 'n2', true)).toBe(f.nodes)
  expect(editEdge(f.nodes, 'n1', 'n3', true)).toBe(f.nodes)
  const cut = editEdge(f.nodes, 'n2', 'n3', false)
  expect(validateFlow({ ...f, nodes: cut }, feature)).toContain('最终节点')
  const reconnect = editEdge(cut, 'n2', 'n4', true)
  expect(output(reconnect)?.id).toBe('n5')
  expect(validateFlow({ ...f, nodes: reconnect }, feature)).toBe('')
  const short = remove(f.nodes, f.nodes[2])
  expect(short.find((n) => n.id === 'n4')?.inputs).toEqual(['n1', 'n2'])
  const restored = insert(short, makeNode(feature, 'coarse', 'torch_deepfm', short))
  expect(restored.find((n) => n.id === 'n4')?.inputs).toEqual(['n3'])
  expect(restored.find((n) => n.id === 'n3')?.inputs).toEqual(['n1', 'n2'])
  expect(output(restored)?.config.algorithm).toBe('rank_fm')
})
it('每个环节能在兼容的传统和 PyTorch 推荐算法之间切换并保留资源与连线', () => {
  const keys = scope.flatMap((g) => g.items.map((a) => a.key))
  expect(keys).toContain('rank_mlp')
  expect(keys).toContain('torch_two_tower')
  expect(keys).not.toContain('torch_regression')
  for (const n of flow().nodes) {
    const switched = replaceModel(
      { ...n, executors: 1 },
      isTorch(n.config.algorithm) ? 'rank_lr' : 'torch_deepfm',
      feature,
    )
    expect(switched.inputs).toEqual(n.inputs)
    expect(switched.executors).toBe(1)
    expect(isTorch(switched.config.algorithm)).toBe(!isTorch(n.config.algorithm))
  }
})
it('更改环节保留其他节点手动布局，断开后重新连线不清空多样性', () => {
  const f = flow()
  f.nodes[1].x += 24
  f.nodes[1].y += 9
  const moved = changeStage(f.nodes, f.nodes[3], 'coarse')
  const relocated = moved.find((n) => n.id === 'n4')!
  expect(relocated.config.name).toBe('粗排 · WuKong')
  expect(moved.find((n) => n.id === 'n2')?.x).toBe(f.nodes[1].x)
  expect(moved.find((n) => n.id === 'n2')?.y).toBe(f.nodes[1].y)
  expect(output(moved)?.inputs).toEqual(['n3', 'n4'])
  const disconnected = editEdge(moved, 'n3', 'n5', false)
  expect(output(editEdge(disconnected, 'n3', 'n5', true))?.diversity).toBe(0.15)
})
it('有 GPU 时强制原始规模，纯 Spark 支持扩容，Hive 使用实际规模', () => {
  const publicFeature = { ...feature, hive: false }
  const mixed = { ...flow(), publicRows: 1000000 }
  const cpu = { ...mixed, nodes: template(publicFeature, false) }
  expect(build(mixed, publicFeature).rows).toBe(100000)
  expect(build(cpu, publicFeature).rows).toBe(1000000)
  expect(build(cpu, feature).rows).toBe(feature.rows)
})
it('切换节点后仍会检查离开的配置，防止空白数值在提交时变成零', async () => {
  const user = userEvent.setup(),
    { writes } = fixture()
  await user.click(await screen.findByTestId('n2'))
  fireEvent.change(screen.getByLabelText('训练轮数 Epoch'), { target: { value: '' } })
  await user.click(screen.getByTestId('n5'))
  await user.click(button('Spark 预检'))
  expect((await screen.findByRole('alert')).textContent).toMatch(/n2.*未填写/)
  expect(writes).toHaveLength(0)
})
it('末节点为 CPU 时，交付与历史仍可按上游 PyTorch 模型搜索并标识 GPU', async () => {
  const user = userEvent.setup(),
    go = vi.fn()
  const api: API = async <T,>() => ({ enabled: true, items: [{ ...job, state: 'approved' }] }) as T
  render(
    <>
      <ModelPicker inline api={api} go={go} runs={[]} selected={[]} choose={vi.fn()} />
      <SparkHistory api={api} go={go} />
    </>,
  )
  await user.type(await screen.findByLabelText('搜索已批准模型'), 'wukong')
  const approved = await screen.findByRole('button', { name: /Spark \+ PyTorch GPU.*混合编排/ })
  await user.click(approved)
  expect(go).toHaveBeenCalledWith('spark', route(job.id))
  await user.click(button('任务记录'))
  await user.type(await screen.findByLabelText('搜索集群任务'), '双塔')
  expect(await screen.findByText(/GPU · 混合编排 · 5 个节点/)).toBeTruthy()
})
it('预检绑定图结构、资源和超参数，节点 GPU 与最终输出合同均需一致', () => {
  const req = build(flow(), feature)
  const plan = seal(req)
  expect(matchesPlan(plan, req, feature)).toBe(true)
  for (const alter of [
    (p: Plan) => p.cascade!.nodes.reverse(),
    (p: Plan) => p.cascade!.nodes[2].inputs.pop(),
    (p: Plan) => (p.cascade!.nodes[1].cores = 2),
    (p: Plan) => (p.cascade!.nodes[3].config.params.torch!.amp = false),
    (p: Plan) => (p.cascade!.nodes[0].weight = 2),
    (p: Plan) => delete p.node_gpus!.n2,
    (p: Plan) => (p.cascade = undefined),
  ]) {
    const changed = structuredClone(plan)
    alter(changed)
    expect(matchesPlan(changed, req, feature)).toBe(false)
  }
  const swapped = structuredClone(plan)
  swapped.node_gpus!.n4.device = 'other'
  expect(matchesPlan(swapped, plan, feature)).toBe(false)
})
it('从同一个画布设置两套训练资源、修改输出并提交封存计划', async () => {
  const user = userEvent.setup(),
    { writes, go } = fixture()
  await user.click(await screen.findByTestId('n2'))
  await chooseOption(user, screen.getByLabelText('每个执行器核数'), '2')
  fireEvent.change(screen.getByLabelText('训练轮数 Epoch'), { target: { value: '5' } })
  fireEvent.change(screen.getByLabelText('融合权重'), { target: { value: '2.5' } })
  await user.click(screen.getByTestId('n5'))
  await chooseOption(user, screen.getByLabelText('执行器数量'), '1')
  fireEvent.change(screen.getByLabelText('返回数量 Top K'), { target: { value: '8' } })
  await user.click(button('Spark 预检'))
  const modal = within(await screen.findByRole('dialog', { name: '确认 Spark 计划' }))
  expect(modal.getByRole('table', { name: '混合编排执行顺序' })).toBeTruthy()
  expect(writes[0].body).toMatchObject({ rows: 24000, executors: 1, config: { params: { top_k: 8 } } })
  const nodes = writes[0].body.cascade!.nodes
  expect(nodes[1]).toMatchObject({ cores: 2, weight: 2.5, config: { params: { epochs: 5 } } })
  expect(nodes[3].config.params.epochs).toBe(4)
  expect(nodes[4]).toMatchObject({ limit: 8, executors: 1 })
  await user.click(modal.getByRole('button', { name: '提交训练' }))
  expect(writes[1]).toEqual({ path: root + '/runs', body: { plan_id: 'p_flow', digest: 'seal' } })
  expect(go).toHaveBeenCalledWith('spark', route(job.id))
})
it('连线、撤销、拖拽位置和节点模型均随 Spark 草稿保存', async () => {
  const user = userEvent.setup(),
    { writes, go } = fixture()
  await user.click(await screen.findByRole('button', { name: '移动' }))
  await user.click(button('拖拽跨级'))
  await user.click(button('反向拖拽'))
  expect(screen.getByRole('alert').textContent).toContain('后续环节')
  await user.click(button('关闭'))
  await user.click(button('n2-n4'))
  await user.click(button('断开连线'))
  await user.click(button('撤销上次编辑'))
  await user.click(button('选择模型 · 粗排 · LR · n3'))
  const modal = within(screen.getByRole('dialog', { name: '选择节点模型' }))
  await user.click(modal.getByRole('button', { name: 'DCN' }))
  await user.click(button('保存草稿'))
  await waitFor(() => expect(go).toHaveBeenCalledWith('spark', 'graph-draft-p_flow'))
  const nodes = writes[0].body.cascade!.nodes
  expect(nodes[1]).toMatchObject({ x: 112, y: 208 })
  expect(nodes[2].config.algorithm).toBe('torch_dcn')
  expect(nodes[3].inputs).toEqual(['n3', 'n2'])
})
it('按节点查看训练结果，只允许审批整图版本', async () => {
  const user = userEvent.setup()
  fixture(route(job.id))
  const region = within(await screen.findByRole('region', { name: '节点运行情况' }))
  await user.click(region.getByRole('button', { name: /双塔/ }))
  expect(region.getByText(/训练 app_n2/)).toBeTruthy()
  expect(region.getByText('0.724')).toBeTruthy()
  await user.click(button('批准模型'))
  expect(screen.getByRole('dialog', { name: '批准模型' }).textContent).toContain('全部 5 个节点')
})

it('同一页面从有曲线和独立指标的 GPU 节点切至 CPU 节点会卸载训练监控', async () => {
  const user = userEvent.setup()
  const trained = structuredClone(job)
  const run = trained.node_runs!.find((n) => n.id === 'n2')!
  run.metrics = { 'test/auc': 0.832 }
  run.torch = {
    device: gpu.device,
    torch_version: gpu.version,
    best_epoch: 1,
    epochs: [{ epoch: 1, 'train/loss': 0.36, 'valid/loss': 0.41 }],
  }
  render(<CascadeRuns job={trained} />)
  await user.click(screen.getByRole('button', { name: /双塔/ }))
  expect(await screen.findByText('损失曲线')).toBeTruthy()
  expect(screen.getByText('0.832')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: /粗排.*LR/ }))
  expect(screen.queryByRole('region', { name: 'PyTorch 训练监控' })).toBeNull()
  expect(screen.queryByText('损失曲线')).toBeNull()
  expect(screen.queryByText('0.832')).toBeNull()
  expect(screen.getByText('0.724')).toBeTruthy()
})

it('混合编排中切换模型只编辑所选节点的结构', async () => {
  const user = userEvent.setup()
  const { writes } = fixture()
  await user.click(await screen.findByTestId('n2'))
  await user.click(button('设置双塔 1'))
  const width = screen.getByLabelText('第 1 层宽度')
  expect(document.activeElement).toBe(width)
  fireEvent.change(width, { target: { value: '48' } })
  await user.click(screen.getByTestId('n4'))
  expect(screen.queryByRole('button', { name: '设置双塔 1' })).toBeNull()
  await user.click(button('设置隐藏层 1'))
  expect(document.activeElement).toBe(screen.getByLabelText('第 1 层宽度'))
  await user.click(button('保存草稿'))
  expect(writes[0].body.cascade?.nodes[1].config.params.hidden?.[0]).toBe(48)
  expect(writes[0].body.cascade?.nodes[3].config.params.hidden?.[0]).toBe(64)
})
