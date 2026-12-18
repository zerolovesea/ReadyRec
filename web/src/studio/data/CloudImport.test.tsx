import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { chooseOption } from '../../shared/choice.test-utils'
import type { API } from '../ui'
import { CloudImport } from './CloudImport'
import { Connect } from './source'

afterEach(cleanup)

const table = 'ratings'
const link = 'https://storage.googleapis.com/example/ratings.csv?signature=fixture'
const snapshot = {
  id: 'snap-a',
  name: '本机数据',
  parent_id: '',
  base: 'events',
  tables: [
    { name: 'events', columns: ['user_id'], kinds: ['text'], rows: 2, source: 'file', digest: 'digest-old' },
  ],
  joins: [],
}
const plan = {
  table,
  plan_id: 'plan-a',
  digest: 'digest-a',
  original: 'file-a',
  delta: { inserted: 2, changed: 0, removed: 0, kept: 0 },
}

const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name })
const input = (name: string) => screen.getByLabelText<HTMLInputElement>(name)
function fill(name: string, value: string) {
  fireEvent.change(input(name), { target: { value } })
}
function fillObject() {
  fill('授权文件链接', link)
  fill('导入后的表名', table)
}
function chooseCsv(name: string) {
  const bytes = new TextEncoder().encode('user_id\n1')
  const file = new File([bytes], name)
  // jsdom's File lacks arrayBuffer(), which the upload checksum needs.
  Object.defineProperty(file, 'arrayBuffer', { value: async () => bytes.buffer })
  fireEvent.change(input('文件'), { target: { files: [file] } })
}

function setup(
  initial: 'object' | 'warehouse' | 'upload',
  options: { close?: () => void; update?: string } = {},
) {
  const api = vi.fn<(path: string, body?: unknown) => Promise<unknown>>()
  const go = vi.fn()
  const notice = vi.fn()
  const { unmount } = render(
    <Connect
      project="p"
      id={initial}
      initial={initial}
      api={api as API}
      current={snapshot}
      {...options}
      go={go}
      notice={notice}
    />,
  )
  function form(expectedPath = '/cloud/plan') {
    const [path, body] = api.mock.calls[0]
    expect(path).toBe(expectedPath)
    expect(body).toBeInstanceOf(FormData)
    return Object.fromEntries(body as FormData)
  }
  return { api, go, notice, unmount, form }
}

it('对象存储通过表单提交，核对后仅用计划编号和摘要确认快照', async () => {
  const { api, go, form } = setup('object')
  api.mockResolvedValueOnce(plan).mockResolvedValueOnce({ ...snapshot, id: 'snap-b' })
  const read = button('读取并核对数据')
  expect(read.disabled).toBe(true)
  fill('授权文件链接', link)
  expect(read.disabled).toBe(true)
  fill('导入后的表名', table)
  fireEvent.click(read)
  const confirm = await screen.findByRole('button', { name: '添加到项目' })
  expect(form()).toEqual({
    kind: 'object',
    table,
    credential: link,
    remote: '',
    columns: '',
    parent_id: 'snap-a',
    independent: 'true',
  })
  expect(api).toHaveBeenCalledTimes(1)
  expect(go).not.toHaveBeenCalled()
  fireEvent.click(confirm)
  await waitFor(() => expect(go).toHaveBeenCalledWith('data', 'snap-b'))
  expect(api).toHaveBeenLastCalledWith('/snapshots', { plan_id: plan.plan_id, digest: plan.digest })
})

it('关联画布追加对象存储表时沿用原快照，无独立标记，确认成功后关闭表单', async () => {
  const close = vi.fn()
  const { api, go, form } = setup('object', { close })
  api.mockResolvedValueOnce(plan).mockResolvedValueOnce({ ...snapshot, id: 'snap-b' })
  fillObject()
  fireEvent.click(button('读取并核对数据'))
  const confirm = await screen.findByRole('button', { name: '确认更新' })
  expect(form()).toEqual({
    kind: 'object',
    table,
    credential: link,
    remote: '',
    columns: '',
    parent_id: snapshot.id,
  })
  expect(close).not.toHaveBeenCalled()
  fireEvent.click(confirm)
  await waitFor(() => expect(go).toHaveBeenCalledWith('data', 'snap-b'))
  expect(close).toHaveBeenCalledTimes(1)
  expect(api).toHaveBeenLastCalledWith('/snapshots', { plan_id: plan.plan_id, digest: plan.digest })
})

it('独立导入同名文件时不显示旧表更新方式，文件表单保留父快照和独立标记', async () => {
  const { api, form } = setup('upload')
  api.mockResolvedValueOnce({ ...plan, table: snapshot.base })
  chooseCsv('events.csv')
  expect(input('表名').value).toBe(snapshot.base)
  expect(screen.queryByLabelText('更新方式')).toBeNull()
  fireEvent.click(button('核对文件'))
  await screen.findByRole('button', { name: '添加到项目' })
  expect(form('/uploads')).toMatchObject({
    table: snapshot.base,
    parent_id: snapshot.id,
    independent: 'true',
    mode: 'replace',
    key: '',
  })
})

it('显式更新保留旧表名和主键合并选项，核对后仍需确认更新', async () => {
  const { api, form } = setup('upload', { update: snapshot.base })
  api.mockResolvedValueOnce({ ...plan, table: snapshot.base, key: 'user_id' })
  chooseCsv('replacement.csv')
  expect(input('表名').value).toBe(snapshot.base)
  const user = userEvent.setup()
  await chooseOption(user, input('更新方式'), 'merge')
  expect(button('核对文件').disabled).toBe(true)
  await chooseOption(user, input('唯一键'), 'user_id')
  fireEvent.click(button('核对文件'))
  await screen.findByRole('button', { name: '确认更新' })
  const fields = form('/uploads')
  expect(fields).toMatchObject({
    table: snapshot.base,
    parent_id: snapshot.id,
    mode: 'merge',
    key: 'user_id',
  })
  expect(fields).not.toHaveProperty('independent')
})

it('BigQuery 必须指定云端表，按原文提交字段，失败后解锁并允许重试', async () => {
  const { api, go, form } = setup('warehouse')
  api.mockRejectedValueOnce(new Error('授权已过期')).mockResolvedValueOnce(plan)
  const read = button('读取并核对数据')
  fill('OAuth 访问令牌', 'test-token')
  fill('导入后的表名', table)
  expect(read.disabled).toBe(true)
  fill('云端表名', 'example.demo.events')
  fill('指定字段（可选）', 'user_id, score')
  fireEvent.click(read)
  expect((await screen.findByRole('alert')).textContent).toBe('授权已过期')
  expect(form()).toEqual({
    kind: 'warehouse',
    table,
    credential: 'test-token',
    remote: 'example.demo.events',
    columns: 'user_id, score',
    parent_id: 'snap-a',
    independent: 'true',
  })
  expect(read.disabled).toBe(false)
  fill('OAuth 访问令牌', 'replacement-token')
  fireEvent.click(read)
  await screen.findByRole('button', { name: '添加到项目' })
  expect((api.mock.calls[1][1] as FormData).get('credential')).toBe('replacement-token')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(go).not.toHaveBeenCalled()
})

it('切换云端来源时不沿用之前的链接或令牌', () => {
  setup('object')
  fillObject()
  fireEvent.click(button('云数仓'))
  expect(input('OAuth 访问令牌').value).toBe('')
  fill('OAuth 访问令牌', 'test-token')
  fireEvent.click(button('对象存储'))
  expect(input('授权文件链接').value).toBe('')
  expect(button('读取并核对数据').disabled).toBe(true)
})

it('读取期间卸载云端表单，不再向原页面提交迟到的计划', async () => {
  let finish!: () => void
  const pending = new Promise((resolve) => {
    finish = () => resolve(plan)
  })
  const lock = vi.fn()
  const onPlan = vi.fn()
  const { unmount } = render(
    <CloudImport
      api={(() => pending) as API}
      kind="object"
      parent=""
      busy={false}
      lock={lock}
      onPlan={onPlan}
    />,
  )
  fillObject()
  fireEvent.click(button('读取并核对数据'))
  expect(lock).toHaveBeenCalledWith(true)
  unmount()
  await act(async () => finish())
  expect(onPlan).not.toHaveBeenCalled()
  expect(lock).toHaveBeenLastCalledWith(false)
})

it('确认期间锁定提交，离开后不再跳转到旧项目的快照', async () => {
  const { api, go, notice, unmount } = setup('object')
  let finish!: () => void
  const pending = new Promise((resolve) => {
    finish = () => resolve(snapshot)
  })
  api.mockResolvedValueOnce(plan).mockReturnValueOnce(pending)
  fillObject()
  fireEvent.click(button('读取并核对数据'))
  expect(button('云数仓').disabled).toBe(true)
  const confirm = await screen.findByRole<HTMLButtonElement>('button', { name: '添加到项目' })
  fireEvent.click(confirm)
  expect(confirm.disabled).toBe(true)
  unmount()
  await act(async () => finish())
  expect(notice).not.toHaveBeenCalled()
  expect(go).not.toHaveBeenCalled()
})
