import { afterEach, expect, it, vi } from 'vitest'
import { forProject } from './request'

afterEach(() => vi.unstubAllGlobals())

it('检查实验曲线和发布列表的嵌套内容，不匹配 Spark 子路由', async () => {
  const api = forProject('p')
  vi.stubGlobal(
    'fetch',
    vi
      .fn()
      .mockResolvedValueOnce(
        Response.json({
          items: [{ id: 'bad', metrics: { loss: 'no' } }],
          as_of: new Date().toISOString(),
          next_cursor: '',
          summary: true,
        }),
      )
      .mockResolvedValueOnce(Response.json({ items: [{}], generations: {}, blocks: 0 }))
      .mockResolvedValueOnce(Response.json({ items: [] })),
  )
  await expect(api('/runs?limit=50')).rejects.toThrow('工作区数据格式不符')
  await expect(api('/releases')).rejects.toThrow('工作区数据格式不符')
  await expect(api('/spark/graph/runs')).resolves.toEqual({ items: [] })
})

it('截断的成功响应和不合规回执保留原操作号，完整确认后才分配新号', async () => {
  const api = forProject('q')
  const release = {
    name: 'demo',
    scene: 'home',
    run_ids: ['a'],
    top_k: 1,
    group_limit: 1,
    diversity: 0,
    format: 'csv',
    filename: 'out',
    online: false,
    id: 'b',
    state: 'draft',
    digest: '',
    generation: 0,
    expected_generation: 0,
    created_at: new Date().toISOString(),
    valid_until: '0001-01-01T00:00:00Z',
    subjects: 0,
    rows: 0,
    empty: 0,
    excluded: 0,
  }
  const send = vi
    .fn()
    .mockResolvedValueOnce(new Response('{', { status: 201 }))
    .mockResolvedValueOnce(Response.json({ id: 'b' }))
    .mockResolvedValueOnce(Response.json(release))
    .mockResolvedValueOnce(Response.json(release))
  vi.stubGlobal('fetch', send)
  const create = () => api('/releases', { name: 'demo' })
  await expect(create()).rejects.toThrow('响应格式异常')
  await expect(create()).rejects.toThrow('工作区数据格式不符')
  await expect(create()).resolves.toMatchObject({ id: 'b' })
  await create()
  const keys = send.mock.calls.map(([, options]) => options.headers.get('Idempotency-Key'))
  expect(new Set(keys.slice(0, 3)).size).toBe(1)
  expect(keys[3]).not.toBe(keys[0])
})
