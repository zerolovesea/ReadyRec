import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { Features } from '../data/features'
import Experiments from '../Experiments'
import type { API } from '../ui'

vi.mock('uplot', () => ({ default: class {} }))

beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
})
afterEach(() => {
  cleanup()
  localStorage.clear()
  vi.unstubAllGlobals()
})

it('从已保存的历史特征直接配置训练，无需另存或更改输入', async () => {
  const user = userEvent.setup()
  const go = vi.fn()
  const recipe = { name: '电影偏好', snapshot_id: 's1', label: 'rating', label_kind: 'binary', nodes: [] }
  const api = vi.fn(async (path: string) => {
    if (path === '/snapshots') return { items: [{ id: 's1', base: 'ratings', tables: [], joins: [] }] }
    if (path === '/feature-versions')
      return {
        items: [
          { id: 'f2', name: '新版本', snapshot_id: 's1', recipe },
          { id: 'f1', name: recipe.name, snapshot_id: 's1', recipe },
        ],
      }
    if (path === '/previews') return { columns: ['rating'], stats: [], rows: [], total: 0 }
    throw Error(path)
  })
  render(<Features api={api as API} project="p" id="f2" notice={vi.fn()} go={go} />)
  await user.click(await screen.findByRole('button', { name: '用 电影偏好 配置模型' }))
  expect(go).toHaveBeenCalledWith('models', 'f1')
  expect(api.mock.calls.filter(([path]) => path === '/feature-versions')).toHaveLength(1)
})

it('实验选择保留特征与运行编号，失败的实验只允许调整配置和查看日志', async () => {
  const user = userEvent.setup()
  const go = vi.fn()
  const api: API = async <T,>() =>
    ({
      items: [
        {
          id: 'r2',
          name: '最近实验',
          state: 'failed',
          feature_version: 'f2',
          feature_name: '另一输入',
          metrics: {},
        },
        {
          id: 'r1',
          name: '已选实验',
          state: 'succeeded',
          approval: 'pending',
          feature_version: 'f1',
          feature_name: '电影偏好',
          metrics: {},
        },
      ],
    }) as T
  render(<Experiments api={api} project="p" id="r1" go={go} notice={vi.fn()} />)
  await user.click(await screen.findByRole('button', { name: '电影偏好' }))
  expect(go).toHaveBeenCalledWith('features', 'f1')
  await user.click(screen.getByRole('button', { name: '评估与审批' }))
  expect(go).toHaveBeenCalledWith('versions', 'r1')
  await user.click(screen.getByRole('button', { name: '最近实验' }))
  expect(screen.queryByRole('button', { name: /评估与审批|查看模型/ })).toBeNull()
  await user.click(screen.getByRole('button', { name: '调整配置' }))
  expect(go).toHaveBeenCalledWith('models', 'r2')
})
