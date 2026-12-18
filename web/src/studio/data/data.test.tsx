import { chooseOption } from '../../shared/choice.test-utils'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, it, expect, vi } from 'vitest'
import { cleanup, render, renderHook, screen, fireEvent, waitFor } from '@testing-library/react'
import { Data, Features } from './index'
import { Connect } from './source'
import { useAutosave } from './draft'
import { usePreview } from './common'
import type { StudioProps } from '../ui'
import type { Snapshot, Preview, Recipe, Flow } from './types'

const columns = ['user_id', 'movie_id', 'rating', 'timestamp', 'genre']
const snap: Snapshot = {
  id: 'snap_a',
  parent_id: '',
  name: 'ratings',
  base: 'ratings',
  joins: [],
  tables: [
    {
      name: 'ratings',
      columns,
      kinds: ['text', 'text', 'number', 'number', 'text'],
      rows: 10,
      digest: 'sha',
      source: 'file',
    },
  ],
}
const preview: Preview = {
  columns,
  rows: [['001', 'A', '5', '1789', 'G1']],
  total: 10,
  checks: [],
  stats: columns.map((name, i) => ({
    name,
    numeric: i === 2 || i === 3,
    mean: 4,
    p50: 3,
    p95: 5,
    min: 1,
    max: 5,
    missing: 0,
    distinct: 4,
  })),
}
function setup(id = '') {
  const go = vi.fn(),
    notice = vi.fn()
  const transport = vi.fn(async (path: string, body?: unknown) => {
    switch (path) {
      case '/snapshots':
        return { items: [snap] }
      case '/feature-versions':
        return body ? { id: 'version_1', name: (body as Recipe).name } : { items: [] }
      case '/connections':
        return body
          ? snap
          : {
              items: [
                {
                  driver: 'postgres',
                  source_id: 'learning',
                  relation: 'scores',
                  columns: ['user_id', 'points', 'account'],
                },
              ],
            }
      case '/snapshots/plan':
        throw Error('stop before import')
      case '/flows/data-snap_a/draft':
      case '/flows/features-snap_a/draft':
        return { base_revision: body ? 1 : 0 }
      case '/previews':
        return preview
      case '/feature-previews':
        return {
          stats: preview.stats,
          columns,
          counts: { train: 8, valid: 1, test: 1 },
          rows: 10,
          values: [[1, 2]],
          positive: 5,
          excluded: { immature_test: 1 },
          recommendation: true,
        }
      case '/flows':
        return snap
      default:
        throw Error('unexpected route ' + path)
    }
  })
  const props: StudioProps = { api: transport as StudioProps['api'], go, notice, id, project: 'p' }
  return { props, transport, go }
}
beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
  if (!HTMLDialogElement.prototype.showModal)
    HTMLDialogElement.prototype.showModal = function () {
      this.open = true
    }
  if (!HTMLDialogElement.prototype.close)
    HTMLDialogElement.prototype.close = function () {
      this.open = false
    }
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it('公开样例需要明确载入，确认前不触发读取', async () => {
  const { transport, props, go } = setup('movies')
  render(<Data {...props} />)
  const load = await screen.findByRole('button', { name: '载入 MovieLens' })
  expect(transport.mock.calls.some((c) => c[0] === '/connections')).toBe(false)
  fireEvent.click(load)
  await waitFor(() => expect(go).toHaveBeenCalledWith('data', 'snap_a'))
  expect(transport).toHaveBeenCalledWith('/connections', { driver: 'movielens', parent_id: snap.id })
})

it('关联预览保留前导零，提交语义定义时不回传样本', async () => {
  const { transport, props, go } = setup()
  render(<Data {...props} />)
  expect(await screen.findByText('001')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '确认关联' }))
  await waitFor(() => expect(go).toHaveBeenCalledWith('features', snap.id))
  const value = transport.mock.calls.find((c) => c[0] === '/flows')?.[1] as Flow
  expect(value).toEqual({ snapshot_id: snap.id, base: snap.base, joins: [] })
})
it('特征算子可组合前序输出，保存的版本用于模型配置', async () => {
  const { transport, props, go } = setup()
  render(<Features {...props} />)
  const op = await screen.findByRole('button', { name: '分桶' })
  fireEvent.click(op)
  const user = userEvent.setup()
  await user.click(screen.getByLabelText('输入字段'))
  await user.click(await screen.findByRole('option', { name: 'actions_7d' }))
  await waitFor(() =>
    expect(screen.getByRole<HTMLButtonElement>('button', { name: '保存版本' }).disabled).toBe(false),
  )
  fireEvent.click(screen.getByRole('button', { name: '保存版本' }))
  fireEvent.click(screen.getByRole('button', { name: '保存并配置模型' }))
  await waitFor(() => expect(go).toHaveBeenCalledWith('models', 'version_1'))
  const recipe = transport.mock.calls.find((c) => c[0] === '/feature-versions' && c[1])?.[1] as Recipe
  expect(recipe.label).toBe('rating')
  expect(recipe.nodes.at(-1)).toMatchObject({ op: 'bucket', column: 'actions_7d', from_feature: true })
  expect(transport.mock.calls.some((c) => c[0].endsWith('/draft') && !!c[1])).toBe(true)
})

it('已登记数据源仅请求用户勾选的列', async () => {
  const { transport, props } = setup('connect')
  render(<Data {...props} />)
  fireEvent.click(await screen.findByRole('checkbox', { name: 'account' }))
  fireEvent.click(screen.getByRole('button', { name: '读取并核对' }))
  await screen.findByText('stop before import')
  expect(transport).toHaveBeenCalledWith('/snapshots/plan', {
    source_id: 'learning',
    relation: 'scores',
    table: 'scores',
    columns: ['user_id', 'points'],
    batch_id: '',
    independent: true,
    parent_id: snap.id,
  })
})

it('切换页面前保存最后一次字段编辑并带上草稿版本', async () => {
  const { transport, props } = setup()
  const draft = { base_revision: 3 }
  const flow: Flow = { base: 'ratings', joins: [], snapshot_id: snap.id }
  const { rerender, unmount } = renderHook((value: Flow) => useAutosave(props.api, draft, value, true), {
    initialProps: flow,
  })
  rerender({ ...flow, base: 'scores' })
  rerender({ ...flow, base: 'items' })
  unmount()
  await waitFor(() =>
    expect(transport).toHaveBeenCalledWith(
      '/flows/data-snap_a/draft',
      { base_revision: 3, flow: { ...flow, base: 'items' } },
      'PATCH',
    ),
  )
  expect(transport).toHaveBeenCalledTimes(1)
})

it('多工作表先列目录，明确选择后才生成计划，单独确认才发布快照', async () => {
  const { props, go } = setup()
  const original = '00'.repeat(32)
  vi.stubGlobal('crypto', { subtle: { digest: async () => new Uint8Array(32).buffer } })
  const file = new File(['test'], 'users.xlsx')
  Object.defineProperty(file, 'arrayBuffer', { value: async () => new ArrayBuffer(4) })
  const api = vi
    .fn()
    .mockResolvedValueOnce({ sha256: original, sheets: ['一期', '二期'] })
    .mockResolvedValueOnce({
      sheet: '二期',
      original,
      plan_id: 'plan_a',
      digest: 'digest',
      table: 'users',
      delta: { inserted: 3, changed: 0, removed: 0, kept: 0 },
    })
    .mockResolvedValueOnce(snap)
  render(<Connect {...props} initial="upload" api={api as StudioProps['api']} />)
  fireEvent.change(screen.getByLabelText(/^文件/), { target: { files: [file] } })
  fireEvent.click(screen.getByRole('button', { name: '核对文件' }))
  const sheet = await screen.findByLabelText(/^允许导入的工作表/)
  const authorize = screen.getByRole<HTMLButtonElement>('button', { name: '授权读取并核对' })
  expect(authorize.disabled).toBe(true)
  expect(api.mock.calls[0][1].get('sheet')).toBeNull()
  await chooseOption(userEvent.setup(), sheet, '二期')
  expect(api).toHaveBeenCalledTimes(1)
  fireEvent.click(authorize)
  const confirm = await screen.findByRole('button', { name: '确认导入' })
  expect(api.mock.calls[1][1].get('sheet')).toBe('二期')
  expect(api).toHaveBeenCalledTimes(2)
  expect(go).not.toHaveBeenCalled()
  fireEvent.click(confirm)
  await waitFor(() => expect(go).toHaveBeenCalledWith('data', snap.id))
  expect(api).toHaveBeenLastCalledWith('/snapshots', { plan_id: 'plan_a', digest: 'digest' })
})

it('标签成熟度与固定水位随配方预览，切分显示排除原因', async () => {
  const { props, transport } = setup()
  render(<Features {...props} />)
  fireEvent.click(await screen.findByText('截止水位与标签成熟度'))
  fireEvent.change(screen.getByLabelText(/^最短成熟窗口/), { target: { value: '24' } })
  fireEvent.change(screen.getByLabelText(/^截止水位/), { target: { value: '1998-04-23T00:00:00Z' } })
  await waitFor(() =>
    expect(transport).toHaveBeenCalledWith(
      '/feature-previews',
      expect.objectContaining({ as_of: '1998-04-23T00:00:00Z', label_window_hours: 24 }),
    ),
  )
  expect(await screen.findByText(/测试标签未成熟 1 行/)).toBeTruthy()
})

it('SQL 算子只提交绑定端口与当前参数，禁止读取标签，切换算子后清空表达式', async () => {
  const { props, transport } = setup()
  render(<Features {...props} />)
  fireEvent.click(await screen.findByRole('button', { name: 'SQL 表达式' }))
  const user = userEvent.setup()
  const x = screen.getByLabelText('输入 X') as HTMLButtonElement
  expect(x.value).toBe('f:group_hash')
  await user.click(x)
  expect((await screen.findByRole('option', { name: 'rating' })).getAttribute('aria-disabled')).toBe('true')
  expect(screen.getByRole('option', { name: 'user_id' }).getAttribute('aria-disabled')).toBe('true')
  await user.keyboard('{Escape}')
  const editor = screen.getByLabelText(/^SQL 表达式/)
  expect(screen.getByLabelText('参数 :scale')).toBeTruthy()
  await chooseOption(user, screen.getByLabelText('公式模板'), '2')
  expect(screen.queryByLabelText('参数 :scale')).toBeNull()
  await chooseOption(user, screen.getByLabelText('输入 Y（可选）'), 'f:actions_7d')
  const expression = 'SELECT x * :multiplier + y FROM input'
  fireEvent.change(editor, { target: { value: expression } })
  fireEvent.change(screen.getByLabelText('参数 :multiplier'), { target: { value: '0.25' } })
  await waitFor(() =>
    expect(transport).toHaveBeenCalledWith(
      '/feature-previews',
      expect.objectContaining({
        nodes: expect.arrayContaining([
          expect.objectContaining({
            op: 'sql',
            expression,
            parameters: { multiplier: 0.25 },
            column: 'group_hash',
            from_feature: true,
            other: 'actions_7d',
            other_feature: true,
          }),
        ]),
      }),
    ),
  )
  await chooseOption(user, screen.getByLabelText('算子'), 'number')
  await waitFor(() => {
    const payload = transport.mock.calls
      .filter(([path]) => path === '/feature-previews')
      .at(-1)?.[1] as Recipe
    const n = payload.nodes.at(-1)
    expect(n?.op).toBe('number')
    expect(n?.expression).toBeUndefined()
    expect(n?.parameters).toBeUndefined()
    expect(n?.other).toBe('')
  })
})

it('显式引用无效的特征版本时不回退到最新快照', async () => {
  const { props, transport, go } = setup('feature_missing')
  render(<Features {...props} />)
  expect((await screen.findByRole('alert')).textContent).toContain('找不到指定的特征版本')
  expect(transport.mock.calls.some(([path]) => path.includes('preview'))).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: '重新选择输入' }))
  expect(go).toHaveBeenCalledWith('features')
})

it('相同的预览参数在不同项目和接口之间不沿用上次结果', async () => {
  const query = { snapshot_id: 'snap_a' }
  const apiA = vi.fn(async () => 'a') as StudioProps['api']
  const apiB = vi.fn(async () => 'b') as StudioProps['api']
  const { result, rerender } = renderHook(({ api, path }) => usePreview<string>(api, path, query, 0), {
    initialProps: { api: apiA, path: '/previews' },
  })
  await waitFor(() => expect(result.current.data).toBe('a'))
  rerender({ api: apiB, path: '/previews' })
  expect(result.current.data).toBeUndefined()
  await waitFor(() => expect(result.current.data).toBe('b'))
  rerender({ api: apiB, path: '/feature-previews' })
  expect(result.current.data).toBeUndefined()
})

it('保存并配置 Spark 必须使用本次快照和已核验的版本', async () => {
  const { props, transport, go } = setup()
  const movie: Snapshot = {
    ...snap,
    tables: ['ratings', 'users', 'movies'].map((name) => ({ ...snap.tables[0], name, source: 'movielens' })),
    joins: [{ left: 'ratings', right: 'movies', kind: 'left', key: 'movie_id', foreign: 'movie_id' }],
  }
  let mismatch = true
  const api = vi.fn(async (path: string, body?: Recipe) => {
    if (path === '/snapshots') return { items: [movie] }
    if (path === '/feature-versions' && body)
      return {
        id: 'feature_trial',
        recipe: body,
        signature: 'sha',
        name: body.name,
        rows: 10,
        label_kind: body.label_kind,
        snapshot_id: mismatch ? 'other' : movie.id,
        columns: body.nodes.map((n) => n.name),
      }
    return transport(path, body)
  }) as StudioProps['api']
  render(<Features {...props} api={api} />)
  const save = await screen.findByRole<HTMLButtonElement>('button', { name: '保存版本' })
  await waitFor(() => expect(save.disabled).toBe(false))
  fireEvent.click(save)
  const next = screen.getByRole('button', { name: '保存并配置 Spark' })
  fireEvent.click(next)
  expect((await screen.findByRole('alert')).textContent).toContain('版本与当前输入不一致')
  expect(go).not.toHaveBeenCalled()
  mismatch = false
  fireEvent.click(next)
  await waitFor(() => expect(go).toHaveBeenCalledWith('spark', 'graph-feature-feature_trial'))
})

it('自定义 Hive 表与标签沿用真实快照签名，保存后直接打开 Spark 编排', async () => {
  const { props, transport, go } = setup()
  const hive = {
    ...snap,
    tables: snap.tables.map((t) => ({
      ...t,
      source: 'hive',
      name: 'activity',
      hive: {
        database: 'sandbox',
        table: 'events',
        partition: {},
        digest: 'sha',
      },
    })),
    base: 'activity',
  }
  const api = vi.fn(async (path: string, body?: Recipe) => {
    if (path === '/snapshots') return { items: [hive] }
    if (path === '/feature-versions' && body)
      return {
        id: 'feature_hive',
        recipe: body,
        signature: 'hash',
        name: body.name,
        rows: 10,
        label_kind: body.label_kind,
        snapshot_id: hive.id,
        columns: body.nodes.map((n) => n.name),
        hive: true,
      }
    return transport(path, body)
  }) as StudioProps['api']
  render(<Features {...props} api={api} />)
  const save = await screen.findByRole<HTMLButtonElement>('button', { name: '保存版本' })
  await waitFor(() => expect(save.disabled).toBe(false))
  fireEvent.click(save)
  fireEvent.click(screen.getByRole('button', { name: '保存并配置 Spark' }))
  await waitFor(() => expect(go).toHaveBeenCalledWith('spark', 'graph-feature-feature_hive'))
})
