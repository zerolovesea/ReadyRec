import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { Library, sourceEntries } from './Library'
import type { Snapshot, Table } from './types'
import type { API } from '../ui'

const local: Table = {
  name: 'events',
  columns: ['key', 'visits'],
  rows: 20,
  kinds: ['text', 'number'],
  digest: 'events_digest',
  source: 'file',
}
const remote: Table = {
  ...local,
  name: 'members',
  source: 'warehouse',
  origin: 'warehouse',
  columns: ['key', 'age'],
  digest: 'members_digest',
}
const hive: Table = {
  ...local,
  name: 'daily',
  source: 'hive',
  hive: { database: 'db', table: 'raw', partition: { day: '20261201' }, digest: 'frozen' },
}
const snap = (id: string, ...tables: Table[]): Snapshot => ({
  id,
  tables,
  base: tables[0].name,
  name: 'test',
  parent_id: '',
  joins: [],
})
const fixtures = [snap('group', hive, { ...hive, name: 'tags' }), snap('cloud', remote), snap('file', local)]
function renderLibrary(snapshots = fixtures) {
  const go = vi.fn()
  const api = vi.fn(async () => snap('joined', local, remote))
  render(
    <Library
      api={api as API}
      go={go}
      project="p"
      id="library"
      snapshots={snapshots}
      notice={vi.fn()}
      refresh={vi.fn()}
    />,
  )
  return { go, api }
}
afterEach(cleanup)

it('数据源库可直接进入数据库，无需先配置其他来源', () => {
  const { api, go } = renderLibrary([])
  for (const [label, driver] of [
    ['PostgreSQL', 'postgres'],
    ['DuckDB', 'duckdb'],
    ['ClickHouse', 'clickhouse'],
    ['Flink', 'flink'],
  ]) {
    fireEvent.click(screen.getByRole('button', { name: new RegExp(label) }))
    expect(go).toHaveBeenLastCalledWith('data', driver)
  }
  expect(api).not.toHaveBeenCalled()
})

it('浏览数据源和字段不访问远端，重排主表后仅提交项目内快照引用', async () => {
  const { api, go } = renderLibrary()
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'age' } })
  expect(screen.queryByText('events')).toBeNull()
  fireEvent.click(screen.getByText('2 列'))
  expect(screen.getByText('age')).toBeTruthy()
  expect(api).not.toHaveBeenCalled()
  fireEvent.click(screen.getByLabelText('选用 members · v2'))
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: '' } })
  fireEvent.click(screen.getByLabelText('选用 events · v1'))
  expect(screen.getByLabelText<HTMLInputElement>(/选用 daily/).disabled).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: '设 events 为主表' }))
  fireEvent.click(screen.getByRole('button', { name: '配置表关联' }))
  await waitFor(() => expect(go).toHaveBeenCalledWith('data', 'joined'))
  expect(api).toHaveBeenCalledWith('/snapshots/compose', {
    parent_id: 'group',
    tables: [
      { snapshot_id: 'file', name: 'events' },
      { snapshot_id: 'cloud', name: 'members' },
    ],
  })
})

it('Hive 整个授权批次按原顺序复用，不能与独立导入的数据混选', async () => {
  const { api } = renderLibrary()
  fireEvent.click(screen.getByLabelText(/选用 daily/))
  expect(screen.getByLabelText<HTMLInputElement>(/选用 events/).disabled).toBe(true)
  expect(screen.getByLabelText<HTMLInputElement>(/选用 members/).disabled).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: '配置表关联' }))
  expect(api).toHaveBeenCalledWith('/snapshots/compose', {
    parent_id: 'group',
    tables: [
      { snapshot_id: 'group', name: 'daily' },
      { snapshot_id: 'group', name: 'tags' },
    ],
  })
})

it('关联快照不重复列出相同数据，区分同名版本及来源的授权', () => {
  const grant = { source_id: 'demo', relation: 'data', batch_id: 'abc', grant_digest: 'first' }
  const registered = { ...local, source: 'projection', grant }
  const list = [
    snap('one', local),
    snap('two', local, remote),
    snap('three', { ...local, digest: 'new' }),
    snap('four', registered),
    snap('five', { ...registered, grant: { ...grant, grant_digest: 'another' } }),
  ]
  expect(sourceEntries(list)).toHaveLength(5)
  renderLibrary(list)
  fireEvent.click(screen.getByLabelText('选用 events · v5'))
  expect(screen.getByLabelText<HTMLInputElement>('选用 events · v3').disabled).toBe(true)
  expect(screen.getByLabelText<HTMLInputElement>('选用 members · v4').disabled).toBe(false)
})
