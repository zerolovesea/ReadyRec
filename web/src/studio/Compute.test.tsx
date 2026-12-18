import { chooseOption } from '../shared/choice.test-utils'
import { afterEach, expect, it } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import Compute from './Compute'
import type { API } from './ui'

afterEach(cleanup)
it('registers an immutable reference then simulates without launching training', async () => {
  const user = userEvent.setup()
  let registered = false
  const writes: { path: string; body: unknown }[] = []
  const api: API = async <T,>(path: string, body?: unknown) => {
    if (body !== undefined) writes.push({ path, body })
    if (path.endsWith('/register')) registered = true
    if (path.endsWith('/simulate')) return { state: 'matched', reasons: [], training_enabled: false } as T
    return {
      digest: 'a',
      registered,
      message: '仅模拟',
      resource: {
        name: '演示',
        provider: 'nvidia',
        observed_at: '2026-01-10T00:00:00Z',
        devices: [{ model: 'sample GPU', memory_mib: 8192, count: 1, driver: '1.2.3' }],
        frameworks: [],
        exclusive_only: true,
        max_queue_seconds: 100,
        max_run_seconds: 3600,
      },
    } as T
  }
  render(<Compute api={api} />)
  await user.click(await screen.findByRole('button', { name: '为当前项目登记' }))
  await user.click(await screen.findByText('模拟调度', { selector: 'summary' }))
  await user.click(screen.getByRole('button', { name: '模拟调度' }))
  await screen.findByText('模拟匹配')
  expect(writes[0]).toEqual({ path: '/compute/gpu/register', body: { digest: 'a' } })
  expect(writes[1]).toMatchObject({
    path: '/compute/gpu/simulate',
    body: { digest: 'a', device: 0, queue_seconds: 100, framework: 'hardware', exclusive: true },
  })
  await chooseOption(user, screen.getByLabelText('训练框架'), 'pytorch')
  expect(screen.queryByText('模拟匹配')).toBeNull()
  expect(writes).toHaveLength(2)
})

it('does not offer actions without a readable snapshot', async () => {
  const api: API = async <T,>() => ({ message: '设备描述不可用' }) as T
  render(<Compute api={api} />)
  await screen.findByText('设备描述不可用')
  expect(screen.queryByText('为当前项目登记')).toBeNull()
  expect(screen.queryByText('模拟调度')).toBeNull()
})
