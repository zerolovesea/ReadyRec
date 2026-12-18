import { chooseOption } from '../../shared/choice.test-utils'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { Connect } from './source'
import type { HiveInput, HiveProjection, Snapshot } from './types'
import type { API } from '../ui'

afterEach(() => {
  cleanup()
  vi.useRealTimers()
})
const fields = [
  { name: 'person', type: 'bigint', selectable: true, partition: false },
  { name: 'score', type: 'double', selectable: true, partition: false },
  { name: 'metadata', type: 'struct', selectable: false, partition: false },
]
const access = {
  enabled: true,
  reason: '',
  cluster: 'registered',
  queue: 'default',
  max_rows: 100000,
  max_bytes: 1048576,
}
const source: HiveInput = {
  database: 'sandbox',
  table: 'activity',
  partition: { dt: '2026-12-17', scene: 'home' },
  columns: ['person', 'score'],
  name: 'activity',
}
function frozen(inputs: HiveInput[], parent = ''): Snapshot {
  return {
    id: 's_frozen',
    parent_id: parent,
    name: 'Hive',
    base: inputs[0].name,
    joins: [],
    tables: inputs.map((v) => ({
      name: v.name,
      columns: v.columns,
      kinds: v.columns.map(() => 'text'),
      rows: 10,
      digest: 'sha',
      source: 'hive',
      hive: { database: v.database, table: v.table, partition: v.partition, digest: 'sealed' },
    })),
  }
}
function setup({
  current,
  invalid = false,
  denied = false,
  many = false,
  single,
  beforePreview,
}: {
  current?: Snapshot
  invalid?: boolean
  denied?: boolean
  many?: boolean
  single?: 'full' | 'truncated'
  beforePreview?: () => Promise<void>
} = {}) {
  const go = vi.fn()
  const notice = vi.fn()
  const calls: { path: string; body?: unknown }[] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    calls.push({ path, body })
    if (path === '/hive') return (denied ? { ...access, enabled: false, reason: '无目录权限' } : access) as T
    if (path === '/hive/catalog') {
      const { database, table, search } = body as { database?: string; table?: string; search?: string }
      if (!database && single) return { items: ['sandbox'], truncated: single === 'truncated' } as T
      if (!database) return { items: search ? ['sandbox'] : ['sandbox', 'second'], truncated: !search } as T
      if (!table) return { items: ['activity', 'profile'], truncated: false } as T
      if (table === 'activity')
        return {
          columns: [
            ...fields,
            ...['dt', 'scene'].map((name) => ({ name, type: 'string', partition: true, selectable: false })),
          ],
          partitions: many
            ? Array.from({ length: 20 }, (_, i) => ({ scene: 'home', dt: '2026-12-' + (i + 1) }))
            : [source.partition],
          truncated: false,
        } as T
      return { columns: fields, partitions: [], truncated: false } as T
    }
    if (path === '/hive/preview') {
      await beforePreview?.()
      const { columns } = body as HiveProjection
      return {
        columns: invalid ? ['secret'] : columns,
        rows: [columns.map((c) => (c === 'person' ? 'member47' : '0.8'))],
        truncated: true,
        bytes: 10,
      } as T
    }
    if (path === '/hive/import') {
      const { tables, parent_id } = body as { tables: HiveInput[]; parent_id: string }
      return frozen(tables, invalid ? 'stale' : parent_id) as T
    }
    throw Error(path)
  }
  render(<Connect api={api} id="hive" initial="hive" go={go} notice={notice} current={current} project="p" />)
  return { calls, go }
}
const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
async function select(label: string, value: string) {
  const trigger = await screen.findByLabelText(label)
  await waitFor(() => expect(trigger.hasAttribute('disabled')).toBe(false))
  await chooseOption(userEvent.setup(), trigger, value)
}
it('从授权目录检索，显式选择投影和完整分区，切字段清除样例，多表一次确认按主表顺序导入', async () => {
  const { calls, go } = setup()
  await screen.findByText('请选择授权数据库')
  const search = screen.getByLabelText('检索授权数据库')
  fireEvent.change(search, { target: { value: 'sand' } })
  fireEvent.keyDown(search, { key: 'Enter' })
  await waitFor(() => expect(calls).toContainEqual({ path: '/hive/catalog', body: { search: 'sand' } }))
  await screen.findByText('检索「sand」')
  expect(screen.queryByLabelText('数据表')).toBeNull()
  await select('授权数据库', 'sandbox')
  await select('数据表', 'activity')
  await screen.findByLabelText('person')
  expect(screen.getByLabelText('metadata').hasAttribute('disabled')).toBe(true)
  click('全选可用字段')
  expect(screen.getByRole('button', { name: '预览样例' }).hasAttribute('disabled')).toBe(true)
  await select('读取分区', '0')
  click('预览样例')
  expect(await screen.findByText('member47')).toBeTruthy()
  expect(calls).toContainEqual({
    path: '/hive/preview',
    body: {
      database: source.database,
      table: source.table,
      partition: source.partition,
      columns: source.columns,
    },
  })
  fireEvent.click(screen.getByLabelText('score'))
  expect(screen.queryByText('member47')).toBeNull()
  fireEvent.click(screen.getByLabelText('score'))
  click('加入清单')
  await select('数据表', 'profile')
  fireEvent.click(await screen.findByLabelText('person'))
  fireEvent.change(screen.getByLabelText('本机表别名'), { target: { value: 'activity' } })
  expect(screen.getByRole('button', { name: '加入清单' }).hasAttribute('disabled')).toBe(true)
  fireEvent.change(screen.getByLabelText('本机表别名'), { target: { value: 'members' } })
  click('加入清单')
  click('将 members 设为主表')
  click('核对清单')
  expect(calls.some((c) => c.path === '/hive/import')).toBe(false)
  click('确认导入并关联')
  await waitFor(() => expect(go).toHaveBeenCalledWith('data', 's_frozen'))
  expect(calls.at(-1)).toEqual({
    path: '/hive/import',
    body: {
      parent_id: '',
      tables: [
        { name: 'members', database: 'sandbox', table: 'profile', columns: ['person'], partition: {} },
        source,
      ],
    },
  })
})
it('明确沿用已有 Hive 清单，快照父版本不匹配时不跳转到画布', async () => {
  const { calls, go } = setup({ current: frozen([source]), invalid: true })
  fireEvent.click(await screen.findByText('沿用当前 Hive 清单'))
  click('核对清单')
  click('确认导入并关联')
  expect((await screen.findByRole('alert')).textContent).toContain('返回的快照与清单不一致')
  expect(go).not.toHaveBeenCalled()
  expect(calls).toContainEqual({ path: '/hive/import', body: { parent_id: 's_frozen', tables: [source] } })
})
it('拒绝字段不匹配的样例，不显示返回值', async () => {
  setup({ invalid: true })
  await select('授权数据库', 'sandbox')
  await select('数据表', 'profile')
  fireEvent.click(await screen.findByLabelText('person'))
  click('预览样例')
  expect((await screen.findByRole('alert')).textContent).toContain('返回的样例与当前字段不匹配')
  expect(screen.queryByText('member47')).toBeNull()
})
it('未登记权限时不访问目录，仍可打开已有的集群任务', async () => {
  const { calls, go } = setup({ denied: true })
  await screen.findByText('无目录权限')
  expect(calls.map((c) => c.path)).toEqual(['/hive'])
  click('打开 Spark 工作区')
  expect(go).toHaveBeenCalledWith('spark', 'graph')
})
it('按分区值筛选后保留原始分区身份，切换筛选不会复用旧选择和预览', async () => {
  const { calls } = setup({ many: true })
  await select('授权数据库', 'sandbox')
  await select('数据表', 'activity')
  fireEvent.click(await screen.findByLabelText('person'))
  fireEvent.change(screen.getByLabelText('筛选已列出的分区'), { target: { value: '12-19' } })
  await select('读取分区', '18')
  click('预览样例')
  await screen.findByText('member47')
  expect(calls.at(-1)).toMatchObject({
    path: '/hive/preview',
    body: { partition: { scene: 'home', dt: '2026-12-19' } },
  })
  fireEvent.change(screen.getByLabelText('筛选已列出的分区'), { target: { value: 'nothing' } })
  expect(screen.queryByText('member47')).toBeNull()
  expect(screen.getByRole('button', { name: '加入清单' }).hasAttribute('disabled')).toBe(true)
})

it('仅在完整目录中自动选唯一授权库，展示真实提交路径，不自动选择表或分区', async () => {
  const { calls, go } = setup({ single: 'full' })
  await screen.findByText('已自动选择')
  const route = within(screen.getByRole('list', { name: 'Hive 访问路径' }))
  expect(route.getByText('registered')).toBeTruthy()
  expect(route.getByText('default 队列')).toBeTruthy()
  expect(route.getAllByRole('listitem').map((item) => item.querySelector('b')?.textContent)).toEqual([
    '本机',
    'SSH 提交服务器',
    'Spark / YARN',
    'Hive 数据源',
  ])
  expect(screen.queryByRole('button', { name: '打开 Spark 工作区' })).toBeNull()
  await screen.findByText('请选择数据表')
  expect(calls).toEqual([
    { path: '/hive' },
    { path: '/hive/catalog', body: {} },
    { path: '/hive/catalog', body: { database: 'sandbox' } },
  ])
  await select('数据表', 'activity')
  await screen.findByText('请选择完整分区')
  click('全选可用字段')
  expect(screen.getByRole<HTMLButtonElement>('button', { name: '加入清单' }).disabled).toBe(true)
  expect(calls.every((c) => c.path === '/hive' || c.path === '/hive/catalog')).toBe(true)
  click('计算与设置')
  expect(go).toHaveBeenCalledWith('settings')
})

it('目录截断时即使只有一个结果也不发起下一步请求', async () => {
  const { calls } = setup({ single: 'truncated' })
  await screen.findByText('请选择授权数据库')
  expect(screen.queryByLabelText('数据表')).toBeNull()
  expect(calls).toHaveLength(2)
})

it('超过物理预算时减少字段仍不能加入清单，切换分区不沿用错误，切回原分区仍受限', async () => {
  const beforePreview = vi.fn(async () => {
    throw Error('所选表或分区超过 64 MiB 或 2048 个文件，请先缩小来源范围 · application_demo')
  })
  const { calls } = setup({ single: 'full', many: true, beforePreview })
  await select('数据表', 'activity')
  await select('读取分区', '0')
  click('全选可用字段')
  click('预览样例')
  expect((await screen.findByRole('alert')).textContent).toContain('减少字段无法缩小物理范围')
  const add = screen.getByRole<HTMLButtonElement>('button', { name: '加入清单' })
  fireEvent.click(screen.getByLabelText('score'))
  expect(add.disabled).toBe(true)
  await select('读取分区', '1')
  expect(add.disabled).toBe(false)
  await select('读取分区', '0')
  expect(add.disabled).toBe(true)
  expect(beforePreview).toHaveBeenCalledTimes(1)
  expect(calls.some((c) => c.path === '/hive/import')).toBe(false)
})
it('预览列超限时允许缩减字段后重试，再次选择原组合仍阻止加入', async () => {
  const beforePreview = vi
    .fn<() => Promise<void>>()
    .mockRejectedValueOnce(Error('超过行列或大小上限，请精简字段或分区，每格最多 4096 字节'))
    .mockResolvedValue(undefined)
  setup({ single: 'full', beforePreview })
  await select('数据表', 'profile')
  await screen.findByLabelText('person')
  click('全选可用字段')
  click('预览样例')
  await screen.findByRole('alert')
  const add = screen.getByRole<HTMLButtonElement>('button', { name: '加入清单' })
  expect(add.disabled).toBe(true)
  fireEvent.click(screen.getByLabelText('score'))
  expect(add.disabled).toBe(false)
  fireEvent.click(screen.getByLabelText('score'))
  expect(add.disabled).toBe(true)
  click('预览样例')
  await screen.findByText('member47')
  expect(add.disabled).toBe(false)
})
it('计时器按等待时长提示慢请求，完成后停止，不轮询或重复提交', async () => {
  let done!: () => void
  const pending = new Promise<void>((resolve) => {
    done = resolve
  })
  const { calls } = setup({ single: 'full', beforePreview: () => pending })
  await select('数据表', 'profile')
  fireEvent.click(await screen.findByLabelText('person'))
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'performance'] })
  click('预览样例')
  expect(screen.getByRole('timer').textContent).toBe('00:00')
  act(() => vi.advanceTimersByTime(29000))
  expect(screen.queryByText(/仍在等待集群响应/)).toBeNull()
  act(() => vi.advanceTimersByTime(36000))
  expect(screen.getByRole('timer').textContent).toBe('01:05')
  expect(screen.getByText(/仍在等待集群响应/)).toBeTruthy()
  await act(async () => done())
  expect(screen.queryByRole('timer')).toBeNull()
  expect(calls.filter((c) => c.path === '/hive/preview')).toHaveLength(1)
})
