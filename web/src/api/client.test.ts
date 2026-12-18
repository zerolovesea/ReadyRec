import { afterEach, expect, it, vi } from 'vitest'
import { Client } from './client'
import * as guard from './check-v1'
import * as batch from './check-v2'
import fixture from '../../../docs/reference/examples/related/dataset.json'
import related from '../../../docs/reference/examples/related/build.json'
import multi from '../../../docs/reference/examples/multi_table/dataset.json'
import scenes from '../../../docs/reference/examples/multi_table/scenes.json'
import { fixture as course } from '../task/batch/state'

afterEach(() => vi.unstubAllGlobals())
it('按各自契约检查输入，拒绝额外属性、错误类型与不完整任务', () => {
  expect(guard.DatasetSpec(fixture)).toBe(true)
  expect(guard.Strategy(related.strategy)).toBe(true)
  expect(guard.DatasetSpec(multi)).toBe(true)
  expect(guard.Scenes(scenes.scenes)).toBe(true)
  expect(guard.DatasetSpec({ ...fixture, token: 'invalid' })).toBe(false)
  expect(guard.DatasetSpec({ ...fixture, outputs: {} })).toBe(false)
  expect(guard.Strategy({ ...related.strategy, max_per_group: '3' })).toBe(false)
  expect(batch.Course(course())).toBe(true)
  expect(batch.Prepare(course())).toBe(false)
})

it('丢失受理回包后保留原键和原文，已知任务号后新请求不复用', async () => {
  const client = new Client('test', vi.fn())
  const fetch = vi.fn<typeof window.fetch>()
  const body = {
    dataset_id: 'ds',
    mode: 'materialize',
    spec: fixture,
    status: 'running',
    progress: 0,
    error: null,
  }
  fetch
    .mockRejectedValueOnce(new TypeError())
    .mockImplementation(async () => Response.json(body, { status: 202 }))
  vi.stubGlobal('fetch', fetch)
  const create = () => client.create('/v1/datasets', guard.Dataset, fixture)
  await expect(create()).rejects.toMatchObject({ status: 0 })
  await expect(create()).resolves.toEqual(body)
  await create()
  const keys = fetch.mock.calls.map(([, opts]) => new Headers(opts?.headers).get('Idempotency-Key'))
  expect(keys[0]).toBeTruthy()
  expect(keys[1]).toEqual(keys[0])
  expect(keys[2]).not.toEqual(keys[1])
  expect(fetch.mock.calls[0][1]?.body).toEqual(fetch.mock.calls[1][1]?.body)
})

it('401 销毁会话，未知错误体不向页面回显', async () => {
  const expired = vi.fn()
  const client = new Client('test', expired)
  vi.stubGlobal('fetch', async () => new Response('unexpected-private-body', { status: 401 }))
  await expect(client.request('/v1/workspace', guard.getWorkspace)).rejects.toMatchObject({
    status: 401,
    message: '管理令牌无效或已过期，请重新登录。',
  })
  expect(expired).toHaveBeenCalledOnce()
})

it('批次重验留足等待时间，读取和取消仍用短超时，调用者的中止信号始终生效', async () => {
  const client = new Client('test', vi.fn())
  const timer = vi.spyOn(AbortSignal, 'timeout')
  try {
    const live = {
      active_id: null,
      previous_id: null,
      catalog_id: null,
      generation: 1,
      enabled: false,
      valid_until: null,
    }
    vi.stubGlobal('fetch', async () => Response.json(live))
    for (const [path, method, timeout] of [
      ['/v2/live', 'PUT', 150000],
      ['/v2/previews', 'POST', 150000],
      ['/v2/blocks', 'PUT', 150000],
      ['/v2/models/fit/approval', 'PUT', 150000],
      ['/v2/deliveries', 'POST', 150000],
      ['/v2/deliveries/receipt/preview', 'GET', 175000],
      ['/v2/deliveries/receipt', 'GET', 30000],
      ['/v2/workspace', 'GET', 30000],
      ['/v2/models/fit/cancel', 'POST', 30000],
      ['/v1/previews', 'POST', 30000],
    ] as const) {
      await client.request(path, batch.Live, { method })
      expect(timer).toHaveBeenLastCalledWith(timeout)
    }
    const control = new AbortController()
    vi.stubGlobal(
      'fetch',
      (_path: string, opts: RequestInit) =>
        new Promise((_, reject) =>
          opts.signal?.addEventListener('abort', () => reject(new Error('stopped'))),
        ),
    )
    const request = client.request('/v2/previews', batch.List, { method: 'POST', signal: control.signal })
    control.abort()
    await expect(request).rejects.toMatchObject({ name: 'AbortError' })
  } finally {
    timer.mockRestore()
  }
})
