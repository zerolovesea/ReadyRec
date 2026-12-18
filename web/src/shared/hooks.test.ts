import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { Client } from '../api/client'
import { usePolling } from './hooks'

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const job = { kind: 'datasets', id: 'd1' } as const
const pending = {
  dataset_id: 'd1',
  stage: 'read',
  progress: 0,
  status: 'running',
  spec: { mode: 'profile', inputs: [{ name: 'table', import_id: 'i1' }] },
  error: null,
  mode: 'profile',
}

it('轮询遇到 BUSY 后退避，离页不触发服务端取消', async () => {
  vi.useFakeTimers()
  const client = new Client('test', vi.fn())
  const fetch = vi
    .fn<typeof window.fetch>()
    .mockResolvedValueOnce(
      Response.json({ code: 'BUSY', message: '任务槽正忙', issues: [] }, { status: 409 }),
    )
    .mockResolvedValueOnce(Response.json(pending))
  vi.stubGlobal('fetch', fetch)
  const onDone = vi.fn()
  const hook = renderHook(() => usePolling(client, 'v1', job, true, 1, onDone))
  await act(async () => vi.advanceTimersByTimeAsync(6999))
  expect(fetch).toHaveBeenCalledTimes(1)
  await act(async () => vi.advanceTimersByTimeAsync(1))
  expect(fetch).toHaveBeenCalledTimes(2)
  hook.unmount()
  await vi.advanceTimersByTimeAsync(3000)
  expect(fetch).toHaveBeenCalledTimes(2)
  expect(fetch.mock.calls.every(([path, opts]) => path === '/v1/datasets/d1' && opts?.method === 'GET')).toBe(
    true,
  )
  expect(onDone).not.toHaveBeenCalled()
})

it('取消请求受理后继续读取，直到收到服务端终态', async () => {
  vi.useFakeTimers()
  const client = new Client('test', vi.fn())
  const fetch = vi
    .fn<typeof window.fetch>()
    .mockResolvedValueOnce(Response.json({ ...pending, stage: 'cancelling' }, { status: 202 }))
    .mockResolvedValueOnce(Response.json({ ...pending, status: 'cancelled' }))
  vi.stubGlobal('fetch', fetch)
  const onDone = vi.fn()
  const { result } = renderHook(() => usePolling(client, 'v1', job, true, 1, onDone))
  await act(async () => result.current.cancel())
  expect(fetch.mock.calls[0][0]).toBe('/v1/datasets/d1/cancel')
  expect(fetch.mock.calls[0][1]?.method).toBe('POST')
  expect(onDone).not.toHaveBeenCalled()
  await act(async () => vi.advanceTimersByTimeAsync(2000))
  expect(onDone).toHaveBeenCalledWith(job)
})
