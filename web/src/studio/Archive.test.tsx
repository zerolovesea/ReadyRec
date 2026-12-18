import { afterEach, it, expect, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import Archive from './Archive'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
it('历史副本只读展示集群训练与容量测量，不访问集群接口或展示额外字段', async () => {
  const user = userEvent.setup()
  const base = {
    name: '榜单',
    version_name: 'v1',
    algorithm: 'rank_lr',
    feature_name: '时序',
    rows: 100000,
    updated_at: '2026-11-23T00:00:00Z',
  }
  const fetch = vi.fn(async (path: string) =>
    Response.json({
      items: path.endsWith('/spark_graph')
        ? [
            {
              ...base,
              id: 'g1',
              state: 'trained',
              metrics: { 'test/hr@20': 0.72 },
              preview: [['sensitive-preview']],
              sql: 'sensitive-sql',
            },
            {
              ...base,
              id: 'g2',
              state: 'benchmarked',
              benchmarks: [1, 2, 3].map((round) => ({
                rows: 100000,
                algorithm: 1,
                total_ms: round * 1000,
                round,
              })),
            },
          ]
        : [],
    }),
  )
  vi.stubGlobal('fetch', fetch)
  render(<Archive projects={[{ id: 'p_demo', name: '样例', created_at: '2026-11-23T00:00:00Z' }]} />)
  await user.click(screen.getByRole('button', { name: 'Spark 集群' }))
  await user.click(await screen.findByText(/榜单 · v1 · 等待审批/))
  expect(screen.getByText('72%')).toBeTruthy()
  expect(screen.queryByText(/sensitive/)).toBeNull()
  await user.click(screen.getByText(/榜单 · v1 · 容量验收完成/))
  expect(screen.getByRole('figure').textContent).toContain('2 秒')
  expect(screen.queryByText('批准模型')).toBeNull()
  expect(fetch.mock.calls.map((c) => c[0])).toEqual([
    '/v3/projects/p_demo/history/run',
    '/v3/projects/p_demo/history/spark_graph',
  ])
})
