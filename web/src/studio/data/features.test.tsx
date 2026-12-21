import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { API } from '../ui'
import { chooseOption } from '../../shared/choice.test-utils'
import { Features } from './features'
import type { Recipe } from './types'

beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const expected = ['user_id', 'item_id', 'label', 'visits_7d', 'visits_30d', 'days_inactive', 'client_type']
function fixture(columns = expected, valid = 240) {
  const go = vi.fn()
  const replies: Recipe[] = []
  const api = vi.fn(async (path: string, body?: Recipe) => {
    if (path === '/snapshots')
      return {
        items: [
          {
            id: 's1',
            name: 'Hive',
            base: 'events',
            joins: [],
            tables: [{ name: 'events', source: 'hive', columns }],
          },
        ],
      }
    if (path === '/flows/features-s1/draft') return { base_revision: 0 }
    if (path === '/feature-versions' && !body) return { items: [] }
    if (path === '/previews')
      return {
        columns,
        total: 2400,
        rows: [],
        stats: columns.map((name) => ({
          name,
          numeric: !name.endsWith('_id') && !['client_type', 'department'].includes(name),
          distinct: 10,
          min: 0,
          max: 10,
          mean: 5,
          p50: 4,
          p95: 9,
          missing: 0,
        })),
      }
    if (path === '/feature-previews' && body) {
      replies.push(body)
      return {
        columns: body.nodes.map((n) => n.name),
        values: [body.nodes.map(() => 0.75)],
        stats: [],
        counts: { train: 2160 - valid, valid, test: 240 },
        rows: 2400,
        positive: 450,
      }
    }
    if (path === '/feature-versions' && body)
      return {
        id: 'feature_done',
        name: body.name,
        signature: 'sealed',
        recipe: body,
        label_kind: body.label_kind,
        hive: true,
        snapshot_id: 's1',
        rows: 2400,
        columns: body.nodes.map((n) => n.name),
      }
    throw Error(path)
  })
  render(<Features go={go} api={api as API} project="demo" id="s1" notice={vi.fn()} />)
  return { replies, go, api }
}
const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name })
async function ready() {
  await waitFor(() => expect(button('保存版本').disabled).toBe(false))
}
it('样本设置切换成无标签后清除成熟规则，保留业务键及样本切分', async () => {
  const { replies } = fixture([...expected, 'event_time', 'label_ready_at'])
  await ready()
  const user = userEvent.setup()
  expect(replies[0].label_ready).toBe('label_ready_at')
  fireEvent.change(screen.getByLabelText('训练占比 (%)'), { target: { value: '65' } })
  await chooseOption(user, screen.getByLabelText('目标类型'), 'none')
  await ready()
  await waitFor(() =>
    expect(replies.at(-1)).toMatchObject({
      label_kind: 'none',
      label: '',
      label_ready: '',
      label_window_hours: 0,
      user: 'user_id',
      item: 'item_id',
      time: 'event_time',
      train_percent: 65,
      valid_percent: 10,
    }),
  )
})

it('区分同名原始列与前序特征，限制编号和标签，保护依赖顺序', async () => {
  const { replies } = fixture()
  await ready()
  expect(replies[0].nodes.map((n) => n.name)).toEqual(expected.slice(3))
  const user = userEvent.setup()
  await user.click(button('对数变换'))
  await ready()
  const field = screen.getByLabelText('输入字段')
  expect(field.textContent).toContain('visits_7d · 原始列')
  await user.click(field)
  await screen.findByRole('listbox')
  for (const name of ['user_id', 'item_id', 'label']) {
    expect(screen.getByRole('option', { name }).getAttribute('aria-disabled')).toBe('true')
  }
  await user.click(screen.getByRole('option', { name: 'days_inactive · 前序特征' }))
  expect(field.textContent).toContain('days_inactive · 前序特征')
  fireEvent.click(button('上移'))
  expect(button('上移').disabled).toBe(true)
  await ready()
  expect(replies.at(-1)?.nodes[3]).toMatchObject({ op: 'log', column: 'days_inactive', from_feature: true })
  fireEvent.click(screen.getByRole('button', { name: 'days_inactive' }))
  expect(button('下移').disabled).toBe(true)
  expect(button('删除特征').disabled).toBe(true)
})

it('Hive 自定义目标可在来源字段中选取，核对样本后原位保存至 Spark', async () => {
  const { go, replies, api } = fixture([
    'buyer_id',
    'sku_id',
    'department',
    'event_time',
    'units',
    'unit_price',
  ])
  await ready()
  fireEvent.click(button('来源字段'))
  fireEvent.click(button('将 units 设为标签'))
  fireEvent.change(screen.getByLabelText(/^正例阈值/), { target: { value: '6' } })
  await ready()
  expect(replies.at(-1)).toMatchObject({
    label_kind: 'binary',
    label: 'units',
    threshold: 6,
    user: 'buyer_id',
    item: 'sku_id',
    group: 'department',
    time: 'event_time',
  })
  fireEvent.click(button('来源字段'))
  fireEvent.click(button('从 unit_price 生成特征'))
  expect(screen.getByLabelText<HTMLInputElement>('输出列名').value).toBe('unit_price')
  await ready()
  fireEvent.click(button('预览'))
  await ready()
  expect(button('样本预览').getAttribute('aria-pressed')).toBe('true')
  expect(screen.getAllByText('0.75').length).toBeGreaterThan(0)
  fireEvent.click(button('保存版本'))
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.change(screen.getByLabelText('版本名称'), { target: { value: 'my-inputs' } })
  expect(button('保存并配置 Spark').disabled).toBe(false)
  expect(button('保存并配置 Spark').classList.contains('primary')).toBe(true)
  fireEvent.click(button('保存并配置 Spark'))
  await waitFor(() => expect(go).toHaveBeenCalledWith('spark', 'graph-feature-feature_done'))
  expect(api).toHaveBeenCalledWith('/feature-versions', expect.objectContaining({ name: 'my-inputs' }))
})

it('切换到已用输入列作标签时，明确移除冲突输出后才预览，可撤销', async () => {
  const { replies } = fixture()
  await ready()
  await chooseOption(userEvent.setup(), screen.getByLabelText('标签字段'), 'visits_7d')
  expect(button('保存版本').disabled).toBe(true)
  expect(screen.getByRole('alert').textContent).toContain('不能作为当行输入')
  fireEvent.click(button('移除受影响的 1 个特征'))
  await ready()
  expect(replies.at(-1)?.nodes.map((n) => n.column)).not.toContain('visits_7d')
  fireEvent.click(button('撤销'))
  expect(screen.getByRole('alert')).toBeTruthy()
})

it('验证折为空时提前说明集群要求，保留普通模型入口', async () => {
  fixture(expected, 0)
  await ready()
  fireEvent.click(button('保存版本'))
  expect(screen.getByText(/验证或测试分区没有可用样本/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: '保存并配置 Spark' })).toBeNull()
  expect(button('保存并配置模型').disabled).toBe(false)
})

it('窄屏从资源列表添加算子直接展开属性检查器', async () => {
  vi.stubGlobal('innerWidth', 390)
  fixture()
  await ready()
  fireEvent.click(button('展开资源列表'))
  fireEvent.click(button('分桶'))
  expect(screen.getByLabelText('输出列名')).toBeTruthy()
  expect(button('检查器').getAttribute('aria-expanded')).toBe('true')
})
