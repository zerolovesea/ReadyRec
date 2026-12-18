import { afterEach, it, expect, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from './App'
import type { V1, Workspace } from './api/client'
import { address } from './shared/hooks'

afterEach(() => {
  cleanup()
  history.replaceState(null, '', '/')
  vi.unstubAllGlobals()
})

it('单表确认、构建、查询与发布使用服务端的版本和摘要，令牌与查询不写入地址', async () => {
  const live: V1['Live'] = {
    enabled: false,
    generation: 0,
    active_id: null,
    previous_id: null,
    catalog_id: null,
    valid_until: null,
  }
  let workspace: Workspace = {
    live,
    recent_deliveries: [],
    pending_delivery_ids: [],
    publishable_id: null,
    latest_dataset_id: null,
    latest_materialized_id: null,
    pending_tables: [],
    pending_import: null,
    pending_events: null,
    training_devices: [],
    latest_build: null,
    latest_ready_id: null,
    blocked_ids: [],
  }
  const table: V1['Import'] = {
    kind: 'table',
    import_id: 'i1',
    expires_at: '2026-12-16T01:00:00Z',
    rows: 5,
    columns: ['编号', '名称', '栏目', '上架', '展示组'].map((name) => ({
      name,
      value_type: 'text',
      samples: [],
      missing: 0,
      duplicates: 0,
      suggested: null,
      feature_hint: null,
      hint_reason: '按列名推断',
    })),
  }
  const digest = 'a'.repeat(64)
  const dataset = {
    dataset_id: 'd1',
    mode: 'materialize',
    status: 'ready',
    progress: 100,
    error: null,
    report: { exact: true, digest, columns: [], joins: [] },
  }
  const build = {
    build_id: 'b1',
    dataset_id: 'd1',
    status: 'ready',
    progress: 100,
    error: null,
    report: {
      catalog_digest: digest,
      catalog_complete: true,
      active_count: 4,
      covered_count: 3,
      limited_count: 0,
      changes: [],
      empty_examples: [],
      sample_ids: ['001'],
      feature_stats: [],
      scene_reports: [
        {
          scene: 'default',
          entries: ['seed_item_id'],
          covered_count: 3,
          matched_subjects: 0,
          limited_count: 0,
        },
      ],
    },
  }
  const bodies: Record<string, unknown> = {}
  const fetch = vi.fn(async (path: string, opts: RequestInit) => {
    if (new Headers(opts.headers).get('Authorization') !== 'Bearer test-token')
      return Response.json({}, { status: 401 })
    if (typeof opts.body === 'string') bodies[path] = JSON.parse(opts.body)
    switch (path) {
      case '/v1/workspace':
        return Response.json(workspace)
      case '/v1/imports':
        bodies[path] = opts.body
        return Response.json(table, { status: 201 })
      case '/v1/datasets':
        return Response.json({ ...dataset, spec: bodies[path] }, { status: 202 })
      case '/v1/builds': {
        workspace = { ...workspace, publishable_id: 'b1' }
        return Response.json(
          {
            ...build,
            mapping: { item_id: '编号', title: '名称', availability: { all_public: true } },
            strategy: { recall: ['title', 'category'], merge: 'priority', max_per_group: null },
            observed_at: '2026-12-15T01:00:00Z',
            valid_until: '2026-12-22T01:00:00Z',
          },
          { status: 202 },
        )
      }
      case '/v1/previews':
        return Response.json({
          view: 'candidate',
          details: [],
          result: {
            build_id: 'b1',
            generation: 0,
            shortfall_reason: 'POOL_EXHAUSTED',
            items: [
              { item_id: '002', rank: 1, reason: 'TITLE_SIMILAR' },
              { item_id: '003', rank: 2, reason: 'SAME_CATEGORY' },
            ],
          },
        })
      case '/v1/live': {
        workspace = {
          ...workspace,
          publishable_id: null,
          live: { ...live, enabled: true, generation: 1, active_id: 'b1', catalog_id: 'b1' },
        }
        return Response.json(workspace.live)
      }
      default:
        return Response.json(path.startsWith('/v1/sources') ? { items: [], next_cursor: null } : [])
    }
  })
  vi.stubGlobal('fetch', fetch)
  const user = userEvent.setup()
  render(<App />)
  await user.type(screen.getByLabelText('管理令牌'), 'test-token')
  await user.click(screen.getByRole('button', { name: '进入工作区' }))
  await user.click(await screen.findByRole('button', { name: '新任务' }))
  await user.upload(
    await screen.findByLabelText('上传文件'),
    new File(['编号,名称'], 'items.csv', { type: 'text/csv' }),
  )
  expect(bodies['/v1/imports']).toBeInstanceOf(FormData)
  await user.click(await screen.findByRole('button', { name: /确认映射并保存数据/ }))
  expect(bodies['/v1/datasets']).toMatchObject({
    inputs: [{ name: 'catalog', import_id: 'i1' }],
    outputs: {
      catalog: {
        mapping: { item_id: '编号', availability: { column: '上架', active: '是', inactive: '否' } },
      },
    },
  })
  await user.click(await screen.findByRole('button', { name: /生成推荐/ }))
  expect(bodies['/v1/builds']).toMatchObject({
    dataset_id: 'd1',
    strategy: { recall: ['title', 'category'] },
  })
  await user.type(await screen.findByLabelText('查询内容'), '001')
  await user.click(screen.getByRole('button', { name: '查结果' }))
  expect(await screen.findByText('符合条件的内容只有 2 条')).toBeTruthy()
  expect(screen.getByText('002')).toBeTruthy()
  expect(screen.getByText('003')).toBeTruthy()
  expect(address('v1')).toEqual({ kind: 'builds', id: 'b1' })
  expect(location.search).not.toMatch(/001|token/)
  await user.click(screen.getByLabelText(/这是完整目录/))
  await user.click(screen.getByRole('button', { name: /确认发布/ }))
  expect(bodies['/v1/live']).toEqual({
    action: 'publish',
    expected_generation: 0,
    build_id: 'b1',
    confirmed_catalog_digest: digest,
  })
  expect(await screen.findByText(/已上线，可在交付/)).toBeTruthy()
})
