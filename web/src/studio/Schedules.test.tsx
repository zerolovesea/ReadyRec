import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import Schedules, { localInput } from './Schedules'
import type { API } from './ui'

// jsdom does not implement native dialogs. Leave React's dialog content and
// listeners untouched, emulating just the browser's visibility changes.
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
  vi.restoreAllMocks()
})
it('以本机时间编辑，保留真实的执行时点', () => {
  const t = new Date(2026, 11, 17, 19, 45)
  expect(localInput(t)).toBe('2026-12-17T19:45')
  expect(new Date(localInput(t)).toISOString()).toBe(t.toISOString())
})
it('计划仅可使用获批版本，保存后不触发发布', async () => {
  const user = userEvent.setup()
  const work = vi.fn(async (path: string, body?: unknown) => {
    if (path === '/runs')
      return {
        items: [
          { name: '未批准', approved: false },
          {
            id: 'r',
            approved: true,
            state: 'succeeded',
            feature_name: 'v1',
            name: '热门',
            version_name: 'v1',
            digest: 'd',
            params: { timeout: 60 },
          },
        ],
      }
    if (body) return {}
    return { items: [] }
  })
  const notice = vi.fn()
  render(<Schedules api={work as API} go={vi.fn()} notice={notice} />)
  await user.click(screen.getByRole('button', { name: '新建计划' }))
  await user.click(await screen.findByRole('combobox', { name: '已批准的基准模型' }))
  expect(await screen.findByRole('option', { name: '热门 · v1' })).toBeTruthy()
  expect(screen.queryByText('未批准')).toBeNull()
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: '确认启用' }))
  expect(work).toHaveBeenCalledWith(
    '/schedules',
    expect.objectContaining({
      source_id: 'r',
      digest: 'd',
      latest_matching: false,
      remaining: 1,
      period: 'once',
    }),
  )
  expect(notice).toHaveBeenCalledWith('已启用定时训练。')
  expect(work.mock.calls.every(([path]) => ['/schedules', '/runs'].includes(path))).toBe(true)
})
