import { act, cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { chooseOption } from '../shared/choice.test-utils'
import { ActivityContext, ActivityPanel, ActivityToggle, useActivity } from './Activity'
import type { API } from './ui'
import type { components } from './contracts'

const run: components['schemas']['Activity'] = {
  id: 'local',
  engine: 'local',
  name: '逻辑回归',
  version: 'v1',
  algorithm: 'logistic',
  state: 'running',
  updated_at: '2026-12-18T08:00:00Z',
  active: true,
  step: 3,
  total: 3,
  unit: '轮',
  series: { 'train/loss': [1, 0.8, 0.5], 'test/auc': [0], 'valid/loss': [] },
}
const go = vi.fn()
const toggle = () => screen.getByRole('button', { name: '后台任务与指标' })
function Monitor({ api, project = 'first', page = 'home' }: { api: API; project?: string; page?: string }) {
  const value = useActivity(api, project, page)
  return (
    <ActivityContext.Provider value={value}>
      <ActivityToggle open toggle={() => {}} />
      <ActivityPanel go={go} />
    </ActivityContext.Provider>
  )
}

afterEach(cleanup)
it('shows a chosen metric in the header across pages and handles zero values and missing series', async () => {
  const api = vi.fn(async () => ({ items: [run] })) as API
  const user = userEvent.setup()
  const view = render(<Monitor api={api} />)
  const metric = await screen.findByLabelText('逻辑回归 · v1 关注指标')
  expect(toggle().textContent).toContain('训练损失 0.5')
  expect(api).toHaveBeenCalledTimes(1)
  await chooseOption(user, metric, 'test/auc')
  view.rerender(<Monitor api={api} page="data" />)
  expect(toggle().textContent).toContain('测试 AUC 0')
  expect(api).toHaveBeenCalledTimes(2)
  await user.click(screen.getByRole('button', { name: /逻辑回归 · v1 本机/ }))
  expect(go).toHaveBeenCalledWith('experiments', 'local')
})
it('can pin a second job to the header and restore automatic tracking', async () => {
  const user = userEvent.setup()
  const other = {
    ...run,
    id: 'other',
    name: '双塔',
    engine: 'spark',
    state: 'training',
    active: true,
    series: {},
  }
  const api: API = async <T,>() => ({ items: [other, run] }) as T
  render(<Monitor api={api} />)
  await user.click(await screen.findByRole('button', { name: '固定到顶栏 逻辑回归 · v1' }))
  expect(toggle().textContent).toContain('逻辑回归')
  expect(toggle().textContent).toContain('2 项运行中')
  await user.click(screen.getByRole('button', { name: '取消固定 逻辑回归 · v1' }))
  expect(toggle().textContent).toContain('双塔')
  expect(toggle().textContent).not.toContain('损失')
})
it('discards late results from the previous project', async () => {
  let resolve!: (value: unknown) => void
  const old = new Promise((done) => {
    resolve = done
  })
  const api = (() => old) as API
  const empty: API = async <T,>() => ({ items: [] }) as T
  const view = render(<Monitor api={api} />)
  view.rerender(<Monitor api={empty} project="second" />)
  await screen.findByText('还没有训练记录')
  await act(async () => resolve({ items: [run] }))
  expect(toggle().textContent).not.toContain('逻辑回归')
})

it('opens an active Spark job in the cluster graph', async () => {
  const api: API = async <T,>() =>
    ({ items: [{ ...run, id: 'training', engine: 'spark', state: 'training' }] }) as T
  const user = userEvent.setup()
  render(<Monitor api={api} />)
  await user.click(await screen.findByRole('button', { name: /逻辑回归 · v1 Spark/ }))
  expect(go).toHaveBeenCalledWith('spark', 'graph-training')
})

it('collapses progress without stopping work and clears completed pins from the header', async () => {
  const user = userEvent.setup()
  const api: API = async <T,>() => ({ items: [run] }) as T
  const view = render(<Monitor api={api} />)
  await user.click(await screen.findByRole('button', { name: '收起任务详情，继续后台运行' }))
  expect(toggle().textContent).not.toContain('逻辑回归')
  expect(toggle().textContent).toContain('1 项运行中')
  await user.click(screen.getByRole('button', { name: '固定到顶栏 逻辑回归 · v1' }))
  expect(toggle().textContent).toContain('逻辑回归')
  const finished: API = async <T,>() => ({ items: [{ ...run, active: false, state: 'succeeded' }] }) as T
  view.rerender(<Monitor api={finished} />)
  await screen.findByRole('button', { name: /逻辑回归 · v1 本机/ })
  expect(toggle().textContent).not.toContain('逻辑回归')
  expect(screen.queryByRole('button', { name: /取消固定/ })).toBeNull()
})
