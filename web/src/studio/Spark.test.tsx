import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import Spark from './Spark'
import type { API } from './ui'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})
it('离线时可以查看已核验的交付和复制 SQL，不会向集群重复提交', async () => {
  const user = userEvent.setup()
  const query = "SELECT item_id FROM example WHERE delivery_id='delivery_abc' LIMIT 10"
  const api = vi.fn(async (path: string) => {
    if (path === '/spark/checks')
      return {
        items: [
          { sql: query, delivery_id: 'delivery_abc', row_count: 17526, verified_at: '2026-12-17T01:00:00Z' },
        ],
      }
    throw Error('通道已关闭')
  })
  const notice = vi.fn()
  render(<Spark project="p_demo" id="" api={api as API} notice={notice} go={vi.fn()} />)
  await user.click(await screen.findByText(/行 · livery_abc/))
  expect(screen.getByText(query)).toBeTruthy()
  expect(screen.getByText('scripts/reopen-studio-spark.command')).toBeTruthy()
  expect(screen.getByText('scripts/connect-studio-spark.command').closest('details')?.open).toBe(false)
  await user.click(screen.getByRole('button', { name: '复制 SQL' }))
  expect(await navigator.clipboard.readText()).toBe(query)
  expect(notice).toHaveBeenCalledWith('已复制 SQL')
  expect(api.mock.calls.map(([path]) => path)).toEqual(['/spark/v2/workspace', '/spark/checks'])
})
