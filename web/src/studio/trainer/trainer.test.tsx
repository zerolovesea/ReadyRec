import { chooseOption, optionValues } from '../../shared/choice.test-utils'
import { afterEach, it, expect, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import userEvent from '@testing-library/user-event'
import { Models, Versions } from './index'
import type { API } from '../ui'
import type { FeatureVersion } from '../data/types'
import type { Config, Run } from './types'
import { catalog, newConfig } from './catalog'
import { structure } from './architecture'
import { Settings } from './Settings'
import { TorchSettings } from './TorchSettings'
import type { Node, Edge } from '@xyflow/react'

// Keep layout measurement outside jsdom, but verify the graph contract sent
// to the renderer, including the extra ranking stage in multi-route models.
vi.mock('@xyflow/react', () => ({
  Background: () => null,
  Controls: () => null,
  ReactFlow: ({
    nodes,
    edges,
    onNodeClick,
  }: {
    nodes: Node[]
    edges: Edge[]
    onNodeClick: (event: unknown, node: Node) => void
  }) => {
    const keys = nodes.map((n) => n.id)
    if (
      new Set(keys).size !== nodes.length ||
      edges.some((e) => e.source === e.target || !keys.includes(e.source) || !keys.includes(e.target))
    )
      throw Error('Invalid training topology')
    return (
      <>
        <div data-testid="graph" data-edges={edges.map((e) => e.source + '→' + e.target).join(' ')}>
          {keys.join(' ')}
        </div>
        {nodes.map((n) => (
          <div
            key={n.id}
            tabIndex={0}
            data-testid={'step-' + n.id}
            onClick={(event) => onNodeClick(event, n)}
          >
            {n.data.label as ReactNode}
          </div>
        ))}
      </>
    )
  },
}))

afterEach(() => {
  cleanup()
  localStorage.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const input: FeatureVersion = {
  id: 'f1',
  name: '标签特征 v1',
  columns: ['count', 'group'],
  rows: 100,
  signature: 'schema',
  snapshot_id: 'a',
  label_kind: 'binary',
  recommendation: true,
  recipe: {
    name: '标签特征 v1',
    snapshot_id: 'a',
    label: 'rating',
    label_kind: 'binary',
    threshold: 4,
    user: 'uid',
    item: 'item',
    group: 'genre',
    weight: '',
    time: 'ts',
    available: '',
    nodes: [],
  },
}
function dialog() {
  const proto = HTMLDialogElement.prototype
  if (typeof proto.showModal !== 'function')
    Object.defineProperty(proto, 'showModal', {
      configurable: true,
      value: function (this: HTMLDialogElement) {
        this.open = true
      },
    })
  if (typeof proto.close !== 'function')
    Object.defineProperty(proto, 'close', {
      configurable: true,
      value: function (this: HTMLDialogElement) {
        this.open = false
      },
    })
}
function mockApi(responder: (path: string, body?: unknown, method?: string) => unknown) {
  return vi.fn(async (path: string, body?: unknown, method?: string) => responder(path, body, method)) as API
}

it('打开历史时才加载本机草稿，恢复后沿用保存的模型和版本', async () => {
  dialog()
  const user = userEvent.setup()
  const draft = {
    ...newConfig(input, []),
    id: 'draft_1',
    name: '组合推荐',
    version_name: 'v42',
    created_at: '2026-12-20T12:00:00Z',
  }
  const api = mockApi((path) => {
    if (path === '/feature-versions') return { items: [input] }
    if (path === '/model-drafts') return { items: [draft] }
    return { items: [] }
  })
  render(<Models api={api} project="drafts" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  const history = await screen.findByRole('button', { name: '草稿与历史实验' })
  expect(api).not.toHaveBeenCalledWith('/model-drafts')
  await user.click(history)
  await user.click(await screen.findByRole('button', { name: /组合推荐 · v42/ }))
  expect((screen.getByLabelText('模型名称') as HTMLInputElement).value).toBe(draft.name)
  expect((screen.getByLabelText('版本名') as HTMLInputElement).value).toBe(draft.version_name)
})

it('窄屏点击训练节点展开对应配置，Esc 后焦点回到画布', async () => {
  vi.stubGlobal('innerWidth', 390)
  const api = mockApi((path) => ({ items: path === '/feature-versions' ? [input] : [] }))
  const user = userEvent.setup()
  render(<Models api={api} project="mobile" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  const node = await screen.findByTestId('step-feature')
  expect(screen.queryByRole('complementary', { name: '属性检查器' })).toBeNull()
  await user.click(node)
  expect(document.activeElement).toBe(screen.getByRole('combobox', { name: '特征版本' }))
  await user.keyboard('{Escape}')
  expect(document.activeElement).toBe(node)
  await user.click(screen.getByTestId('step-evaluate'))
  expect(document.activeElement).toBe(screen.getByRole('spinbutton', { name: '返回数量 Top K' }))
})

it('多路精排保留特征版本和超参预算，提交只接受预检编号和摘要', async () => {
  dialog()
  const user = userEvent.setup(),
    go = vi.fn()
  const api = mockApi((path, body) => {
    if (path === '/feature-versions') return { items: [input] }
    if (path === '/plans')
      return {
        ...(body as Config),
        task: 'recommendation',
        feature_name: input.name,
        plan_id: 'plan',
        plan_digest: 'bound',
        counts: { train: 80, valid: 10, test: 10 },
      }
    if (path === '/searches') return { id: 'r1' }
    return { items: [] }
  })
  render(<Models api={api} project="p1" go={go} notice={vi.fn()} id={input.id} />)
  await user.click(await screen.findByRole('button', { name: '多路 + LR 精排' }))
  expect(screen.getByTestId('graph').textContent).toContain('merge algorithm')
  await chooseOption(user, screen.getByLabelText('超参数搜索'), 'grid')
  await user.click(screen.getByRole('button', { name: '训练预检' }))
  expect(api).toHaveBeenCalledWith(
    '/plans',
    expect.objectContaining({
      algorithm: 'rank_lr',
      feature_version: 'f1',
      params: expect.objectContaining({ search: expect.objectContaining({ budget: 4 }) }),
    }),
  )
  await user.click(await screen.findByRole('button', { name: '开始训练' }))
  expect(api).toHaveBeenCalledWith('/searches', { plan_id: 'plan', plan_digest: 'bound' })
  await waitFor(() => expect(go).toHaveBeenCalledWith('experiments', 'r1'))
})

it('审批需要明确意见及冻结模型摘要，审批后才能跳到部署与推理', async () => {
  dialog()
  const user = userEvent.setup(),
    go = vi.fn()
  const base: Run = {
    ...newConfig(input, []),
    id: 'run1',
    feature_name: input.name,
    task: 'recommendation',
    cohort: 'same',
    snapshot_id: 'a',
    signature: 'schema',
    digest: 'sha256:example',
    approval: 'pending',
    approved: false,
    created_at: '2026-12-17T10:00:00Z',
    updated_at: '2026-12-17T10:05:00Z',
    state: 'succeeded',
    metrics: { 'test/mrr@20': [0.4] },
    logs: [],
    error: '',
    top_k: 20,
    group_limit: 5,
    revision: 1,
    decisions: [],
    selected: [],
    counts: { train: 80 },
  }
  let accepted = false
  const api = mockApi((path) => {
    if (path === '/runs')
      return { items: [accepted ? { ...base, approved: true, approval: 'approved', revision: 2 } : base] }
    if (path === '/feature-versions')
      return { items: [{ ...input, id: 'newer', name: '较新且同签名的输入' }, input] }
    if (path.endsWith('/approval')) accepted = true
    return { items: [] }
  })
  render(<Versions api={api} project="p1" go={go} notice={vi.fn()} id="run1" />)
  await user.click(await screen.findByRole('button', { name: input.name }))
  expect(go).toHaveBeenCalledWith('features', input.id)
  await user.click(screen.getByRole('button', { name: '历史回放' }))
  expect((screen.getByRole('combobox', { name: '试算输入' }) as HTMLButtonElement).value).toBe(input.id)
  await user.click(screen.getByRole('button', { name: '开始试算' }))
  expect(api).toHaveBeenCalledWith('/model-versions/run1/replay', { feature_version: input.id })
  await user.click(await screen.findByRole('button', { name: '批准模型' }))
  expect(screen.queryByRole('button', { name: '部署与推理' })).toBeNull()
  const button = screen.getByRole('button', { name: '确认批准' })
  expect((button as HTMLButtonElement).disabled).toBe(true)
  await user.type(screen.getByRole('textbox', { name: '审核意见' }), '核验通过')
  await user.click(button)
  expect(api).toHaveBeenCalledWith(
    '/model-versions/run1/approval',
    { decision: 'approved', digest: base.digest, revision: 1, reason: '核验通过' },
    'PUT',
  )
  await user.click(await screen.findByRole('button', { name: '部署与推理' }))
  expect(go).toHaveBeenCalledWith('deploy', 'run1')
})

it('森林使用独立参数，切换到孤立森林会清空监督训练项', async () => {
  const user = userEvent.setup()
  const plans: Config[] = []
  const api = mockApi((path, body) => {
    if (path === '/feature-versions') return { items: [input] }
    if (path === '/model-drafts' && body) plans.push(body as Config)
    return { items: [] }
  })
  render(<Models api={api} project="p2" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  await user.click(await screen.findByRole('button', { name: '随机森林分类' }))
  expect((screen.getByLabelText('树数') as HTMLInputElement).value).toBe('200')
  expect(screen.queryByLabelText('学习率')).toBeNull()
  expect(screen.queryByLabelText('超参数搜索')).toBeNull()
  await user.click(screen.getByLabelText('验证集置换重要性'))
  await user.click(screen.getByRole('button', { name: '保存草稿' }))
  await waitFor(() => expect(plans).toHaveLength(1))
  expect(plans[0].params.forest).toMatchObject({ trees: 200, depth: 6, permutation: true })
  expect(plans[0].params.loss).toBe('bce')
  await user.click(screen.getByRole('button', { name: '孤立森林' }))
  expect(screen.queryByLabelText('分类阈值')).toBeNull()
  expect(screen.queryByLabelText('正类权重')).toBeNull()
  await user.click(screen.getByRole('button', { name: '保存草稿' }))
  await waitFor(() => expect(plans).toHaveLength(2))
  expect(plans[1].params).toMatchObject({
    loss: '',
    positive_weight: 0,
    forest: { trees: 200, review_budget: 20, permutation: false, contamination: 0.05, bootstrap: false },
  })
  const unsupervised = newConfig({ ...input, label_kind: 'none' }, [], 'isolation_forest')
  expect(unsupervised.params.forest?.review_budget).toBe(0)
  const regression = newConfig({ ...input, label_kind: 'regression' }, [], 'forest_regressor')
  expect(regression.params.loss).toBe('mse')
  expect(regression.params.forest?.trees).toBe(200)
})

it('模型仓库展示森林增益和验证置换损失，可按两者分别排序', async () => {
  const user = userEvent.setup()
  const run: Run = {
    ...newConfig(input, [], 'forest_classifier'),
    id: 'tree1',
    task: 'classification',
    feature_name: 'x',
    cohort: 'fixture',
    snapshot_id: 'a',
    signature: 'schema',
    digest: 'ok',
    approval: 'pending',
    approved: false,
    created_at: '2026-12-17T10:00:00Z',
    updated_at: '2026-12-17T10:00:10Z',
    state: 'succeeded',
    metrics: { 'test/auc': [0.7] },
    logs: [],
    error: '',
    top_k: 0,
    group_limit: 0,
    revision: 1,
    decisions: [],
    counts: { train: 80 },
    selected: ['first', 'second'],
    forest_report: {
      built: 15,
      retained: 10,
      samples: 80,
      columns: 2,
      leaves: 32,
      importance: [
        { name: 'first', gain: 0.9, permutation: -0.02 },
        { name: 'second', gain: 0.1, permutation: 0.3 },
      ],
    },
  }
  if (run.params.forest) run.params.forest.permutation = true
  const api = mockApi((path) => (path === '/runs' ? { items: [run] } : { items: [] }))
  render(<Versions api={api} project="p2" go={vi.fn()} notice={vi.fn()} id={run.id} />)
  await screen.findByText('特征重要性')
  expect(screen.getAllByText(/^(first|second)$/).map((r) => r.textContent)).toEqual(['first', 'second'])
  await chooseOption(user, screen.getByRole('combobox', { name: '重要性排序' }), 'permutation')
  expect(screen.getAllByText(/^(first|second)$/).map((r) => r.textContent)).toEqual(['second', 'first'])
  expect(screen.getByText('-0.02')).toBeTruthy()
})

function trainingApi(f: FeatureVersion) {
  return mockApi((path, body) => {
    if (path === '/feature-versions') return { items: [f] }
    if (path === '/plans')
      return {
        ...(body as Config),
        task: 'recommendation',
        feature_name: f.name,
        plan_id: 'plan',
        plan_digest: 'bound',
        counts: { train: 80, valid: 10, test: 10 },
      }
    return { items: [] }
  })
}
function dropAlgorithm(key: string) {
  fireEvent.drop(screen.getByTestId('graph'), {
    dataTransfer: { getData: (type: string) => (type === 'application/readyrec-algorithm' ? key : '') },
  })
}

it.each([
  ['hybrid', '多路融合'],
  ['rank_lr', '多路 + LR 精排'],
  ['rank_fm', '多路 + FM 精排'],
])('画布键盘、拖入和节点删除同步右侧分支、边和预检，保留 %s 版本与参数', async (key, title) => {
  dialog()
  const user = userEvent.setup()
  const api = trainingApi(input)
  render(<Models api={api} project="p1" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  await user.click(await screen.findByRole('button', { name: title }))
  const top = screen.getByLabelText('返回数量 Top K'),
    version = screen.getByLabelText('版本名')
  await user.clear(top)
  await user.type(top, '9')
  await user.clear(version)
  await user.type(version, 'release7')
  if (key !== 'hybrid') {
    const epochs = screen.getByLabelText('最多迭代')
    await user.clear(epochs)
    await user.type(epochs, '12')
    expect(screen.queryByLabelText('分类阈值')).toBeNull()
  }
  const toggle = screen.getByRole('button', { name: '移除ItemCF 协同分支' })
  toggle.focus()
  await user.keyboard('{Enter}')
  expect(document.activeElement).toBe(toggle)
  expect(toggle.getAttribute('aria-pressed')).toBe('false')
  expect(screen.getByTestId('graph').getAttribute('data-edges')).not.toContain('itemcf')
  await user.click(screen.getByRole('button', { name: '移除热门召回分支' }))
  expect(screen.getByRole('status').textContent).toContain('至少保留两条')
  dropAlgorithm('itemcf')
  expect(screen.getByTestId('graph').getAttribute('data-edges')).toContain('feature→itemcf')
  expect(screen.getByTestId('graph').getAttribute('data-edges')).toContain('itemcf→merge')
  dropAlgorithm('itemcf')
  expect(screen.getByRole('status').textContent).toContain('已在画布中')
  await user.click(screen.getByRole('button', { name: '在节点移除内容召回' }))
  const checkbox = screen.getByRole('checkbox', { name: '内容召回' }) as HTMLInputElement
  expect(checkbox.checked).toBe(false)
  expect(screen.getByTestId('graph').getAttribute('data-edges')).not.toContain('content')
  await user.click(checkbox)
  expect(screen.getByRole('button', { name: '移除内容召回分支' }).getAttribute('aria-pressed')).toBe('true')
  await user.click(screen.getByRole('button', { name: '移除热门召回分支' }))
  await user.click(screen.getByRole('button', { name: '训练预检' }))
  expect(api).toHaveBeenCalledWith(
    '/plans',
    expect.objectContaining({
      algorithm: key,
      version_name: 'release7',
      params: expect.objectContaining({
        routes: ['itemcf', 'content'],
        top_k: 9,
        epochs: key === 'hybrid' ? 0 : 12,
      }),
    }),
  )
})
it('无分组时拒绝内容分支并提示缺失字段，左侧点击和单算法拖放继续切换模型', async () => {
  const user = userEvent.setup()
  const api = trainingApi({ ...input, recipe: { ...input.recipe, group: '' } })
  render(<Models api={api} project="p1" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  await user.click(await screen.findByRole('button', { name: '多路融合' }))
  dropAlgorithm('content')
  expect(screen.getByRole('status').textContent).toContain('需要物品分组字段')
  expect(screen.getByTestId('graph').textContent).toContain('popular itemcf merge')
  await user.click(screen.getByRole('button', { name: '热门召回' }))
  expect(screen.queryByRole('group', { name: '画布召回分支' })).toBeNull()
  dropAlgorithm('itemcf')
  expect(screen.getByRole('button', { name: 'ItemCF 协同' }).getAttribute('aria-pressed')).toBe('true')
})

function unifiedApi() {
  return mockApi((path) => {
    if (path === '/feature-versions') return { items: [input] }
    if (path === '/spark/graph')
      return {
        enabled: true,
        items: [],
        queue: 'default',
        torch: { enabled: true, device: 'Test GPU', version: '2.7', memory_mb: 8192, free_mb: 5000 },
      }
    return { items: [] }
  })
}

async function openModelCatalog() {
  const user = userEvent.setup()
  render(<Models api={unifiedApi()} project="catalog" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  const side = within(await screen.findByRole('complementary', { name: '资源列表' }))
  const featured = within(side.getByRole('region', { name: '按任务选模型' }))
  return { user, side, featured }
}

it.each([
  ['WuKong', '交互 / 压缩', '交互块层数'],
  ['STEM', '共享/专属专家', '专家数量'],
  ['HiNet', '场景嵌入', '场景字段'],
  ['HSTU', '门控残差', '注意力层数'],
  ['LLM4Rec', '行为投影', '嵌入维度'],
  ['生成式召回', '分组 → 物品', '候选池大小'],
])('%s 自动选择 GPU，点击结构图进入相应编辑项', async (name, layer, label) => {
  const { user, featured } = await openModelCatalog()
  await user.click(featured.getByRole('button', { name }))
  expect((screen.getByLabelText('运行环境') as HTMLButtonElement).value).toBe('gpu')
  await user.click(screen.getByRole('button', { name: '设置' + layer }))
  expect(document.activeElement).toBe(screen.getByLabelText(label))
})

it('六类推荐模型集中选型，切换时清除无关参数并支持按任务或骨干搜索', async () => {
  const { user, side, featured } = await openModelCatalog()
  expect(featured.getAllByRole('button')).toHaveLength(6)
  await user.click(featured.getByRole('button', { name: 'STEM' }))
  expect(screen.getByLabelText('专家数量')).toBeTruthy()
  await user.click(featured.getByRole('button', { name: '生成式召回' }))
  expect(screen.getByLabelText('损失函数').getAttribute('value')).toMatch(/BPR.*CE/)
  expect(screen.queryByLabelText('专家数量')).toBeNull()
  const search = side.getByLabelText('搜索模型')
  fireEvent.change(search, { target: { value: 'smollm2' } })
  await user.click(side.getByRole('button', { name: 'LLM4Rec' }))
  expect(screen.queryByLabelText('注意力头数')).toBeNull()
  expect(screen.queryByLabelText('隐藏层数')).toBeNull()
  expect(screen.getByText(/model\.safetensors/)).toBeTruthy()
  fireEvent.change(search, { target: { value: '多任务多场景' } })
  expect(side.getByRole('button', { name: 'HiNet' })).toBeTruthy()
  fireEvent.change(search, { target: { value: '' } })
  await chooseOption(user, side.getByLabelText('筛选任务与环节'), 'sequence')
  expect(side.getByRole('button', { name: 'HSTU' })).toBeTruthy()
  expect(side.getByRole('button', { name: 'SASRec' })).toBeTruthy()
  expect(side.queryByRole('button', { name: 'WuKong' })).toBeNull()
})

// 保持同一张表单跨 CPU、GPU 和 Spark 切换，验证手动调整的资源不会丢失。
it('统一模型库和画布节点共用环节，切换算法保留版本和资源并自动匹配引擎', async () => {
  dialog()
  const user = userEvent.setup()
  render(<Models api={unifiedApi()} project="p" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  const side = within(await screen.findByRole('complementary', { name: '资源列表' }))
  expect(side.queryByRole('button', { name: 'PyTorch GPU' })).toBeNull()
  const recall = within(side.getByRole('region', { name: '推荐 · 召回' }))
  expect(recall.getByRole('button', { name: '热门召回' })).toBeTruthy()
  expect(recall.getByRole('button', { name: '双塔召回' })).toBeTruthy()
  const runtime = () => screen.getByRole('combobox', { name: '运行环境' }) as HTMLButtonElement
  expect(await optionValues(user, runtime())).toEqual(['cpu', 'spark'])
  fireEvent.change(screen.getByLabelText('模型名称'), { target: { value: '自定义推荐' } })
  fireEvent.change(screen.getByLabelText('版本名'), { target: { value: 'audit-6' } })
  fireEvent.change(screen.getByLabelText('返回数量 Top K'), { target: { value: '8' } })
  await user.click(screen.getByTestId('step-algorithm'))
  const pick = within(await screen.findByRole('dialog', { name: '选择节点模型' }))
  await chooseOption(user, pick.getByLabelText('节点任务与环节'), 'ranking')
  expect(pick.getByRole('button', { name: '多路 + LR 精排' })).toBeTruthy()
  expect(pick.getByRole('button', { name: '多路 + DNN 精排' })).toBeTruthy()
  await user.click(pick.getByRole('button', { name: 'DeepFM' }))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(runtime().value).toBe('gpu')
  expect(runtime().disabled).toBe(true)
  expect(await screen.findByText('Test GPU')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: /调整训练资源/ }))
  expect(document.activeElement).toBe(screen.getByLabelText('执行器数量'))
  expect(screen.getByLabelText('嵌入维度')).toBeTruthy()
  expect(screen.getByText('内置候选 · 热门 + 内容')).toBeTruthy()
  expect((screen.getByLabelText('返回数量 Top K') as HTMLInputElement).value).toBe('8')
  expect((screen.getByRole('combobox', { name: '特征版本' }) as HTMLButtonElement).value).toBe(input.id)
  expect((screen.getByLabelText('模型名称') as HTMLInputElement).value).toBe('自定义推荐')
  expect((screen.getByLabelText('版本名') as HTMLInputElement).value).toBe('audit-6')
  await chooseOption(user, screen.getByLabelText('每个执行器核数'), '2')
  await user.click(side.getByRole('button', { name: '多层感知机 MLP' }))
  expect(runtime().value).toBe('spark')
  expect(runtime().disabled).toBe(true)
  expect((screen.getByLabelText('每个执行器核数') as HTMLButtonElement).value).toBe('2')
  expect(screen.queryByLabelText('嵌入维度')).toBeNull()
  await user.click(side.getByRole('button', { name: '逻辑回归' }))
  expect(runtime().value).toBe('cpu')
  await chooseOption(user, runtime(), 'spark')
  await chooseOption(user, screen.getByLabelText(/公开输入规模/), '1800000')
  dropAlgorithm('torch_din')
  expect(runtime().value).toBe('gpu')
  await chooseOption(user, screen.getByLabelText('执行器数量'), '1')
  await user.click(side.getByRole('button', { name: '多路 + LR 精排' }))
  expect(runtime().value).toBe('spark')
  expect((screen.getByLabelText(/公开输入规模/) as HTMLButtonElement).value).toBe('1800000')
  expect((screen.getByLabelText('执行器数量') as HTMLButtonElement).value).toBe('1')
}, 12000)

it('召回节点只替换兼容分支，用户可显式改选完整方案并看到输入原因', async () => {
  dialog()
  const user = userEvent.setup()
  render(<Models api={unifiedApi()} cluster project="p" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  await user.click(await screen.findByTestId('step-popular'))
  const picker = within(screen.getByRole('dialog', { name: '替换召回分支' }))
  expect(picker.getByRole('button', { name: '双塔召回' }).hasAttribute('disabled')).toBe(true)
  expect(picker.getByRole('button', { name: '内容召回' }).hasAttribute('disabled')).toBe(true)
  await user.click(picker.getByRole('button', { name: 'ItemCF 协同' }))
  expect(screen.getByTestId('graph').getAttribute('data-edges')).toContain('itemcf→merge')
  expect(screen.getByTestId('graph').getAttribute('data-edges')).not.toContain('popular→merge')
  await user.click(screen.getByRole('button', { name: '替换召回分支 · ItemCF 协同' }))
  await user.click(screen.getByRole('button', { name: '改选完整模型' }))
  const choices = within(screen.getByRole('dialog', { name: '选择节点模型' }))
  expect(choices.getByRole('button', { name: 'DeepFM' }).textContent).toContain('替换现有分支')
  const regression = choices.getByRole('button', { name: 'MLP 回归' })
  expect(regression.hasAttribute('disabled')).toBe(true)
  expect(regression.textContent).toContain('需要连续标签')
  await user.type(choices.getByLabelText('搜索节点模型'), 'sasrec')
  await user.click(choices.getByRole('button', { name: 'SASRec' }))
  expect(screen.getByTestId('graph').textContent).not.toContain('merge')
  expect(screen.getByLabelText('注意力头数')).toBeTruthy()
  expect(screen.queryByRole('group', { name: '画布召回分支' })).toBeNull()
})

it('直接拖到召回分支仅替换该路径，拒绝不兼容的深度模型且保留精排', async () => {
  render(<Models api={unifiedApi()} cluster project="branch" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  const node = await screen.findByTestId('step-popular')
  const target = within(node).getByRole('button', { name: '替换召回分支 · 热门召回' })
  const drag = (key: string) => fireEvent.drop(target, { dataTransfer: { getData: () => key } })
  drag('torch_din')
  expect(screen.getByRole('status').textContent).toContain('更换完整方案')
  expect(screen.getByTestId('graph').getAttribute('data-edges')).toContain('popular→merge')
  drag('itemcf')
  expect(screen.getByTestId('graph').getAttribute('data-edges')).toContain('itemcf→merge')
  expect(screen.getByTestId('graph').getAttribute('data-edges')).toContain('content→merge')
  expect((screen.getByRole('combobox', { name: '节点模型' }) as HTMLButtonElement).value).toBe('rank_lr')
})

it('窄屏键盘从模型节点选型后直接展开参数检查器', async () => {
  dialog()
  vi.stubGlobal('innerWidth', 390)
  const user = userEvent.setup()
  render(<Models api={unifiedApi()} project="narrow" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  const button = await screen.findByRole('button', { name: '选择节点模型 · 热门召回' })
  button.focus()
  await user.keyboard('{Enter}')
  const modal = within(screen.getByRole('dialog', { name: '选择节点模型' }))
  await user.type(modal.getByLabelText('搜索节点模型'), 'DeepFM')
  const model = modal.getByRole('button', { name: 'DeepFM' })
  model.focus()
  await user.keyboard('{Enter}')
  const inspector = within(await screen.findByRole('complementary', { name: '属性检查器' }))
  expect(document.activeElement).toBe(inspector.getByRole('combobox', { name: '节点模型' }))
  expect((inspector.getByRole('combobox', { name: '运行环境' }) as HTMLButtonElement).value).toBe('gpu')
})

it('模型结构的每一层都对应本模型可编辑的参数', () => {
  for (const model of catalog) {
    const config = newConfig(input, [], model.key)
    const props = { config, feature: input, update: vi.fn() }
    const { container, unmount } = render(
      config.params.torch ? <TorchSettings {...props} versions={[input]} /> : <Settings {...props} />,
    )
    const layers = structure(config)
    expect(layers.length, model.name).toBeGreaterThan(0)
    expect(new Set(layers.map((l) => l.parameter)).size, model.name).toBe(layers.length)
    for (const layer of layers) {
      const controls = container.querySelectorAll(
        `[data-fit-key="${layer.parameter}"]:enabled:not([readonly])`,
      )
      expect(controls, model.name + ' · ' + layer.title).toHaveLength(1)
    }
    unmount()
  }
})

it('双塔在点积前独立收窄，修改层宽时两座塔同步变化', () => {
  const config = newConfig(input, [], 'torch_two_tower')
  config.params.hidden = [64, 32]
  const layers = structure(config)
  const dot = layers.findIndex((layer) => layer.parameter === 'temperature')
  expect(layers.slice(0, dot).every((layer) => layer.paths.length === 2)).toBe(true)
  expect(layers[dot].paths).toHaveLength(1)
  const first = layers[dot - 2].paths
  expect(first[0]).toBeGreaterThan(layers[dot - 1].paths[0])
  config.params.hidden = [96, 32]
  const wider = structure(config)[dot - 2].paths
  expect(wider[0]).toBeGreaterThan(first[0])
  expect(wider[0]).toEqual(wider[1])
})

it('点击图层自动展开参数，修改层宽和层数后图形与预检使用同一份数据', async () => {
  const user = userEvent.setup()
  const api = unifiedApi()
  render(<Models api={api} project="layers" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  await user.click(await screen.findByRole('button', { name: '双塔召回' }))
  await user.click(screen.getByText('网络结构'))
  const row = screen.getByRole('button', { name: '设置双塔 1' })
  await user.click(row)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(row.getAttribute('aria-pressed')).toBe('true')
  const width = screen.getByRole('spinbutton', { name: '第 1 层宽度' })
  expect(document.activeElement).toBe(width)
  await user.clear(width)
  expect(row.textContent).not.toContain('NaN')
  await user.type(width, '96')
  expect(row.textContent).toContain('96 单元')
  await chooseOption(user, screen.getByLabelText('隐藏层数'), '3')
  await user.click(screen.getByRole('button', { name: '设置双塔 3' }))
  expect(document.activeElement).toBe(screen.getByRole('spinbutton', { name: '第 3 层宽度' }))
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  expect(api).toHaveBeenCalledWith(
    '/spark/graph/plans',
    expect.objectContaining({
      config: expect.objectContaining({
        algorithm: 'torch_two_tower',
        params: expect.objectContaining({ hidden: [96, 32, 16] }),
      }),
    }),
  )
  await user.click(screen.getByRole('button', { name: '随机森林分类' }))
  expect(screen.queryByRole('button', { name: '设置双塔 3' })).toBeNull()
  await user.click(screen.getByRole('button', { name: '设置分裂深度' }))
  expect(document.activeElement).toBe(screen.getByLabelText('最大深度'))
})

it('窄屏从模型库选择算法后先展示结构，选择某层才进入检查器，Esc 回到原图层', async () => {
  vi.stubGlobal('innerWidth', 390)
  const user = userEvent.setup()
  render(<Models api={unifiedApi()} project="structure" go={vi.fn()} notice={vi.fn()} id={input.id} />)
  await user.click(await screen.findByRole('button', { name: '展开资源列表' }))
  await user.click(screen.getByRole('button', { name: 'SASRec' }))
  expect(screen.queryByRole('complementary', { name: '资源列表' })).toBeNull()
  expect(screen.queryByRole('complementary', { name: '属性检查器' })).toBeNull()
  const attention = screen.getByRole('button', { name: '设置因果注意力' })
  await user.click(attention)
  expect(document.activeElement).toBe(screen.getByLabelText('注意力头数'))
  await user.keyboard('{Escape}')
  expect(document.activeElement).toBe(attention)
})

const hive = { ...input, id: 'fv-hive', hive: true, rows: 8167, recommendation: false }

it('Hive 先列出兼容模型，展示缺少的输入，可仅看适配的模型并保留搜索能力', async () => {
  const user = userEvent.setup()
  const api = mockApi((path) => ({ enabled: true, items: path === '/feature-versions' ? [hive] : [] }))
  render(<Models cluster api={api} project="hive" go={vi.fn()} notice={vi.fn()} id={hive.id} />)
  const side = within(await screen.findByRole('complementary', { name: '资源列表' }))
  expect(side.getAllByRole('region')[0].getAttribute('aria-label')).toBe('二分类')
  await user.click(side.getByRole('button', { name: '热门召回' }))
  expect(side.getByText(/需要主体、物品/)).toBeTruthy()
  await user.click(side.getByRole('button', { name: '只看适配当前特征的模型' }))
  expect(side.queryByRole('button', { name: '热门召回' })).toBeNull()
  expect(side.getByRole('button', { name: '逻辑回归' }).getAttribute('aria-pressed')).toBe('true')
  fireEvent.change(side.getByRole('searchbox'), { target: { value: '回归' } })
  expect(side.queryByRole('button', { name: '线性回归' })).toBeNull()
  await user.click(side.getByRole('button', { name: '只看适配当前特征的模型' }))
  expect(side.getByRole('button', { name: '线性回归' })).toBeTruthy()
})

it('Hive 模型按图层前后导航，当前层和资源变化即时反馈，预检沿用实际行数', async () => {
  const user = userEvent.setup()
  const api = mockApi((path) => {
    if (path === '/feature-versions') return { items: [hive] }
    if (path === '/spark/graph/plans') throw Error('模拟预检结束')
    return { items: [], enabled: true }
  })
  render(<Models cluster api={api} project="hive" go={vi.fn()} notice={vi.fn()} id={hive.id} />)
  const setup = within(await screen.findByRole('group', { name: '训练设置' }))
  await user.click(setup.getByRole('button', { name: /Hive · 8,167 行/ }))
  expect(document.activeElement).toBe(screen.getByLabelText('特征版本'))
  await user.click(screen.getByRole('button', { name: '多层感知机 MLP' }))
  await user.click(setup.getByRole('button', { name: /点击调参/ }))
  const nav = within(screen.getByRole('group', { name: '图层导航' }))
  expect(document.activeElement).toBe(screen.getByLabelText('第 1 层宽度'))
  expect(nav.getByRole<HTMLButtonElement>('button', { name: '上一层' }).disabled).toBe(true)
  await user.click(nav.getByRole('button', { name: '下一层' }))
  const width = screen.getByLabelText('第 2 层宽度')
  expect(document.activeElement).toBe(width)
  fireEvent.change(width, { target: { value: '24' } })
  expect(nav.getByText('24 单元')).toBeTruthy()
  const row = screen.getByRole('button', { name: '设置隐藏层 2' })
  expect(row.getAttribute('aria-pressed')).toBe('true')
  expect(row.textContent).toContain('24 单元')
  await user.click(nav.getByRole('button', { name: '上一层' }))
  expect(document.activeElement).toBe(screen.getByLabelText('第 1 层宽度'))
  await user.click(setup.getByRole('button', { name: /Spark CPU/ }))
  expect(document.activeElement).toBe(screen.getByLabelText('执行器数量'))
  await chooseOption(user, screen.getByLabelText('每个执行器核数'), '2')
  expect(setup.getByRole('button', { name: /Spark CPU · 4 核/ })).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Spark 预检' }))
  expect(await screen.findByText('模拟预检结束')).toBeTruthy()
  expect(api).toHaveBeenCalledWith(
    '/spark/graph/plans',
    expect.objectContaining({
      rows: hive.rows,
      cores: 2,
      executors: 2,
      config: expect.objectContaining({
        algorithm: 'mlp',
        feature_version: hive.id,
        params: expect.objectContaining({ hidden: [32, 24] }),
      }),
    }),
  )
  await chooseOption(user, screen.getByLabelText('执行器数量'), '1')
  expect(screen.queryByText('模拟预检结束')).toBeNull()
  expect(api).not.toHaveBeenCalledWith('/spark/graph/runs', expect.anything())
})

it('窄屏预检先定位重复的版本名，修复后能看到服务端返回的错误', async () => {
  vi.stubGlobal('innerWidth', 390)
  const user = userEvent.setup()
  const api = mockApi((path) => {
    if (path === '/feature-versions') return { items: [hive] }
    if (path === '/spark/graph')
      return { enabled: true, items: [{ plan: { config: { name: '逻辑回归', version_name: 'v1' } } }] }
    if (path === '/spark/graph/plans') throw Error('请核对模拟资源配置')
    return { items: [] }
  })
  render(<Models cluster api={api} project="hive-mobile" go={vi.fn()} notice={vi.fn()} id={hive.id} />)
  await screen.findByRole('button', { name: /版本名已占用/ })
  const check = screen.getByRole('button', { name: 'Spark 预检' })
  await user.click(check)
  expect(api).not.toHaveBeenCalledWith('/spark/graph/plans', expect.anything())
  expect(document.activeElement).toBe(screen.getByLabelText('版本名'))
  await user.click(screen.getByRole('button', { name: '改用 v2' }))
  await user.click(check)
  expect(await screen.findByText('请核对模拟资源配置')).toBeTruthy()
  expect(screen.queryByRole('complementary', { name: '属性检查器' })).toBeNull()
})

it.each([
  ['strategy', '热门召回', '候选名单'],
  ['recommendation', '多路 + LR 精排', '个性化排序'],
  ['classification', '逻辑回归', '正类概率'],
  ['regression', '线性回归', '数值预测'],
  ['clustering', 'K-Means', '样本分群'],
  ['anomaly', '孤立森林', '异常分与标记'],
  ['selection', '方差筛选', '保留字段清单'],
])('工作台目标 %s 直达对应模型与评估说明', async (goal, name, outcome) => {
  const source: FeatureVersion =
    goal === 'regression'
      ? {
          ...input,
          recommendation: false,
          label_kind: 'regression',
          recipe: { ...input.recipe, label_kind: 'regression' },
        }
      : input
  render(
    <Models
      api={trainingApi(source)}
      project="goal"
      go={vi.fn()}
      notice={vi.fn()}
      id={'intent-' + goal + ':f1'}
    />,
  )
  const side = within(await screen.findByRole('complementary', { name: '资源列表' }))
  expect(side.getByRole('button', { name }).getAttribute('aria-pressed')).toBe('true')
  expect(side.getByText(outcome)).toBeTruthy()
})

it('回归目标遇到二元标签，沿用指定版本准备新特征，不直接切换到分类', async () => {
  const go = vi.fn()
  render(
    <Models api={trainingApi(input)} project="goal" go={go} notice={vi.fn()} id="intent-regression:f1" />,
  )
  fireEvent.click(await screen.findByRole('button', { name: '调整标签与特征' }))
  expect(go).toHaveBeenCalledWith('features', 'intent-regression:f1')
})

it('用封存模型预测无标签快照，按需翻页并保留业务编号', async () => {
  const user = userEvent.setup()
  const run = {
    ...newConfig(input, []),
    id: 'model',
    algorithm: 'logistic',
    task: 'classification',
    state: 'succeeded',
    approval: 'approved',
    approved: true,
    metrics: {},
    feature_name: input.name,
    selected: input.columns,
    counts: { train: 80 },
    signature: input.signature,
    created_at: '2026-12-18T02:00:00Z',
  }
  let done = false
  const api = mockApi((path) => {
    if (path === '/runs') return { items: [run] }
    if (path === '/feature-versions') return { items: [input] }
    if (path === '/snapshots')
      return {
        items: [
          { id: 'today', name: '新客户', base: 'users', tables: [{ name: 'users', rows: 51 }] },
          { id: 'labels', name: '真实标签', base: 'users', tables: [{ name: 'users', rows: 35 }] },
        ],
      }
    if (path.endsWith('/replay')) done = true
    if (path.endsWith('/replays') && done)
      return {
        items: [
          {
            id: 'replay',
            feature_name: '新客户',
            snapshot_id: 'today',
            rows: 51,
            metrics: { 'replay/outputs': 51 },
            created_at: run.created_at,
          },
        ],
      }
    if (path.endsWith('/evaluation?snapshot_id=labels'))
      return { matched: 35, rows: 51, as_of: run.created_at, metrics: { auc: 0.8 } }
    if (path.endsWith('/predictions?offset=0'))
      return { items: [{ row: '1', subject: '00017', score: 0.3 }], rows: 51, offset: 0, hidden: 0 }
    if (path.endsWith('/predictions?offset=50'))
      return { items: [{ row: '51', subject: '00078', score: 0.9 }], rows: 51, offset: 50, hidden: 0 }
    return { items: [] }
  })
  render(<Versions api={api} project="p" go={vi.fn()} notice={vi.fn()} id="model" />)
  await user.click(await screen.findByRole('button', { name: '历史回放' }))
  await chooseOption(user, screen.getByRole('combobox', { name: '试算输入' }), 'snapshot:today')
  await user.click(screen.getByRole('button', { name: '开始预测' }))
  expect(api).toHaveBeenCalledWith('/model-versions/model/replay', { snapshot_id: 'today' })
  const details = await screen.findByRole('button', { name: '查看逐行预测' })
  expect(screen.queryByText('00017')).toBeNull()
  await user.click(details)
  await screen.findByText('00017')
  expect(screen.getByText('正类概率')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '下一页' }))
  await screen.findByText('00078')
  await chooseOption(user, screen.getByRole('combobox', { name: '真实结果快照' }), 'labels')
  await user.click(screen.getByRole('button', { name: '补评估' }))
  await screen.findByText(/匹配 35 \/ 51 行/)
  expect(screen.queryByText('00017')).toBeNull()
})
