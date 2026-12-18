import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { Client, type V1, type V2 } from '../api/client'
import { ConfirmProvider } from '../shared/Confirm'
import { Delivery } from './Delivery'

const spec: V1['DeliverySpec'] = {
  mode: 'append',
  sink_id: 'warehouse',
  by: 'subject',
  scene: 'home',
  business_date: '2026-12-01',
  build_id: 'released',
  top_k: 6,
  expected_generation: 1,
}
const unresolved: V1['Delivery'] = {
  delivery_id: 'only-id',
  status: 'unknown',
  spec,
  digest: 'a'.repeat(64),
  row_count: 600,
}
const received: V1['Delivery'] = { ...unresolved, status: 'committed', receipt: 'verified' }
const active: V2['Workspace'] = {
  live: {
    generation: 1,
    active_id: 'released',
    catalog_id: 'released',
    previous_id: null,
    enabled: true,
    valid_until: '2026-12-02T00:00:00Z',
  },
  pending_delivery_ids: [unresolved.delivery_id],
  recent_deliveries: [unresolved],
  recent_jobs: [],
  publishable_id: null,
}
const build = {
  build_id: 'released',
  stage: 'ready',
  status: 'ready',
  progress: 100,
  dataset_id: 'data',
  model_id: 'fit',
  catalog_digest: 'b'.repeat(64),
  catalog_complete: true,
  coverage: [{ scene: 'home', processed: 100, nonempty: 100, short: 0, empty: 0, cold: 0, rows: 600 }],
}
const clock = (ms: number) =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
  })
const response = () => Response.json(received)
const button = (name: string) => screen.getByRole('button', { name })

function harness(
  read: () => Promise<Response>,
  start = active,
  submit = () => Promise.resolve(Response.json(unresolved, { status: 202 })),
) {
  const client = new Client('fixture', () => {})
  const calls: string[] = []
  vi.stubGlobal('fetch', async (path: string, opts: RequestInit) => {
    if (path === '/v2/builds/released') return Response.json(build)
    calls.push((opts.method ?? 'GET') + ' ' + path)
    if (path === '/v2/deliveries') return submit()
    return read()
  })
  const refresh = vi.fn()
  const app = (workspace: V2['Workspace']) => (
    <ConfirmProvider>
      <Delivery
        sinks={[
          {
            sink_id: 'warehouse',
            driver: 'local',
            scenes: ['home'],
            modes: ['append'],
            by: ['subject'],
            max_k: 20,
          },
        ]}
        control={{ client, protocol: 'v2', workspace, refresh }}
      />
    </ConfirmProvider>
  )
  const view = render(app(start))
  return { calls, refresh, show: (ws: V2['Workspace']) => view.rerender(app(ws)) }
}
beforeEach(() => {
  vi.useFakeTimers()
  // 非 Spark 的默认交付日取本机日历，固定为测试回执的业务日。
  vi.setSystemTime(new Date(2026, 11, 1, 12))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

it('断网后只 GET 原交付号，服务暂时不可用时退避，确认后停止', async () => {
  const read = vi
    .fn<() => Promise<Response>>()
    .mockRejectedValueOnce(new TypeError())
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(response())
  const { calls, refresh } = harness(read)
  await clock(2000)
  expect(screen.getByText(/2 秒后重试/)).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.click(screen.getByText('交付到授权目标'))
  expect(button('确认交付').hasAttribute('disabled')).toBe(true)
  await clock(2000)
  expect(screen.getByText(/4 秒后重试/)).toBeTruthy()
  await clock(4000)
  expect(screen.getByText('verified')).toBeTruthy()
  await clock(40000)
  expect(calls).toEqual(Array(3).fill('GET /v2/deliveries/only-id'))
  expect(refresh).not.toHaveBeenCalled()
})

it('丢失连接后连续三次自动重试，工作区定时刷新不重置预算，手动重新查收可恢复', async () => {
  let online = false
  const { calls, show } = harness(async () => {
    if (!online) throw new TypeError()
    return response()
  })
  await clock(8000)
  show({ ...active, recent_deliveries: [{ ...unresolved }] })
  await clock(50000)
  expect(calls).toHaveLength(4)
  expect(screen.getByText(/尚未核实交付结果/)).toBeTruthy()
  online = true
  fireEvent.click(button('重新查收'))
  await clock(0)
  expect(screen.getByText('verified')).toBeTruthy()
  expect(screen.queryByRole('button', { name: '重新查收' })).toBeNull()
  expect(calls).toEqual(Array(5).fill('GET /v2/deliveries/only-id'))
})

it('禁止认领其他交付号，权限错误不自动重试', async () => {
  let wrong = false
  const { calls } = harness(async () =>
    wrong ? Response.json({ ...received, delivery_id: 'other' }) : new Response(null, { status: 403 }),
  )
  await clock(90000)
  expect(calls).toHaveLength(1)
  wrong = true
  fireEvent.click(button('重新查收'))
  await clock(90000)
  expect(screen.queryByText('verified')).toBeNull()
  expect(calls).toEqual(Array(2).fill('GET /v2/deliveries/only-id'))
})

it.each([false, true])('收到 202 后立即锁住原目标，受理响应丢失 %s 时也不能重复提交', async (lost) => {
  const show = HTMLDialogElement.prototype.showModal,
    close = HTMLDialogElement.prototype.close
  HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close = function () {
    this.removeAttribute('open')
  }
  try {
    const work = harness(
      async () => response(),
      { ...active, recent_deliveries: [], pending_delivery_ids: [] },
      async () => {
        if (lost) throw new TypeError()
        return Response.json(unresolved, { status: 202 })
      },
    )
    await clock(0)
    fireEvent.click(screen.getByText('交付到授权目标'))
    fireEvent.click(button('确认交付'))
    await clock(0)
    fireEvent.click(button('确认发送'))
    await clock(0)
    expect(button('确认交付').hasAttribute('disabled')).toBe(true)
    fireEvent.click(button('确认交付'))
    if (lost) {
      expect(work.refresh).toHaveBeenCalledOnce()
      expect(screen.getByText(/未收到交付号/)).toBeTruthy()
      work.show(active)
    }
    fireEvent.click(button('重新查收'))
    await clock(0)
    expect(screen.getByText('verified')).toBeTruthy()
    expect(work.calls).toEqual(['POST /v2/deliveries', 'GET /v2/deliveries/only-id'])
  } finally {
    HTMLDialogElement.prototype.showModal = show
    HTMLDialogElement.prototype.close = close
  }
})
