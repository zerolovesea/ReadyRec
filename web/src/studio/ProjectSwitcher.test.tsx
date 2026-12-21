import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { ProjectSwitcher, RecycleBin } from './ProjectSwitcher'
import { request, type Project } from './request'

vi.mock('./request', () => ({ request: vi.fn() }))
const api = vi.mocked(request)
const current: Project = { id: 'p1', name: '首页推荐', created_at: '2026-01-02T03:04:05Z' }
const other: Project = { ...current, id: 'p2', name: '阅读排序' }
const deleted: Project = { ...current, id: 'p3', name: '商品召回' }
const button = (name: string) => screen.getByRole('button', { name })

function setup() {
  const callbacks = { onSwitch: vi.fn(), onCreate: vi.fn(), onDeleted: vi.fn(), onRestored: vi.fn() }
  render(<ProjectSwitcher projects={[current, other]} current={current} {...callbacks} />)
  return { user: userEvent.setup(), ...callbacks }
}

afterEach(() => {
  cleanup()
  api.mockReset()
})

it('键盘打开删除确认时聚焦取消，取消后回到原项目的删除按钮', async () => {
  const { user, onSwitch, onDeleted } = setup()
  button('删除项目 阅读排序').focus()
  await user.keyboard('{Enter}')
  expect(screen.getByRole('group', { name: '删除「阅读排序」？' })).toBeTruthy()
  expect(document.activeElement).toBe(button('取消'))
  await user.keyboard('{Enter}')
  expect(document.activeElement).toBe(button('删除项目 阅读排序'))
  expect(button('首页推荐').getAttribute('aria-current')).toBe('true')
  expect(api).not.toHaveBeenCalled()
  expect(onDeleted).not.toHaveBeenCalled()
  expect(onSwitch).not.toHaveBeenCalled()
})

it('确认删除后才请求移入回收站，请求完成前禁用重复操作', async () => {
  const { user, onDeleted } = setup()
  let resolve!: () => void
  api.mockReturnValueOnce(
    new Promise<void>((done) => {
      resolve = done
    }),
  )
  await user.click(button('删除项目 首页推荐'))
  expect(api).not.toHaveBeenCalled()
  await user.click(button('确认删除'))
  expect(api).toHaveBeenCalledWith('/v3/projects/p1', {}, 'DELETE')
  expect(button('确认删除').hasAttribute('disabled')).toBe(true)
  expect(button('取消').hasAttribute('disabled')).toBe(true)
  expect(onDeleted).not.toHaveBeenCalled()
  resolve()
  await waitFor(() => expect(onDeleted).toHaveBeenCalledWith(current))
})

it('删除失败保留项目和错误原因，下次确认不会残留上一次的错误', async () => {
  const { user, onDeleted } = setup()
  api.mockRejectedValueOnce(new Error('仍有任务在运行'))
  await user.click(button('删除项目 首页推荐'))
  await user.click(button('确认删除'))
  expect((await screen.findByRole('alert')).textContent).toBe('仍有任务在运行')
  expect(button('确认删除').hasAttribute('disabled')).toBe(false)
  await user.click(button('取消'))
  expect(document.activeElement).toBe(button('删除项目 首页推荐'))
  await user.click(button('删除项目 阅读排序'))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(onDeleted).not.toHaveBeenCalled()
})

it('进入回收站才读取已删除项目，返回时聚焦回收站入口', async () => {
  const { user } = setup()
  expect(api).not.toHaveBeenCalled()
  api.mockResolvedValueOnce({ items: [deleted] })
  await user.click(button('回收站'))
  expect(api).toHaveBeenCalledWith('/v3/projects?deleted=true')
  await screen.findByText('商品召回')
  expect(screen.queryByText('首页推荐')).toBeNull()
  expect(document.activeElement).toBe(button('已删除项目'))
  await user.keyboard('{Enter}')
  expect(document.activeElement).toBe(button('回收站'))
  expect(screen.queryByText('商品召回')).toBeNull()
})

it('恢复失败可在原列表重试，成功后使用服务端返回的项目', async () => {
  const { user, onRestored } = setup()
  const restored = { ...deleted, name: '商品召回（恢复）' }
  api
    .mockResolvedValueOnce({ items: [deleted] })
    .mockRejectedValueOnce(new Error('暂时无法恢复'))
    .mockResolvedValueOnce(restored)
  await user.click(button('回收站'))
  await user.click(await screen.findByRole('button', { name: '恢复项目 商品召回' }))
  expect((await screen.findByRole('alert')).textContent).toBe('暂时无法恢复')
  expect(onRestored).not.toHaveBeenCalled()
  await user.click(button('恢复项目 商品召回'))
  await waitFor(() => expect(onRestored).toHaveBeenCalledWith(restored))
  expect(api).toHaveBeenLastCalledWith('/v3/projects/p3/restore', {})
  expect(screen.queryByRole('alert')).toBeNull()
})

it('没有当前项目时也可在新建页读取回收站，区分加载失败和空列表', async () => {
  const user = userEvent.setup()
  api.mockRejectedValueOnce(new Error('读取失败')).mockResolvedValueOnce({ items: [] })
  render(<RecycleBin onRestored={vi.fn()} />)
  expect((await screen.findByRole('alert')).textContent).toBe('读取失败')
  expect(screen.queryByText('没有已删除的项目')).toBeNull()
  await user.click(button('重试'))
  await screen.findByText('没有已删除的项目')
  expect(screen.queryByRole('alert')).toBeNull()
})
