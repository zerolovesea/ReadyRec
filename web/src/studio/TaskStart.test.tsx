import { afterEach, it, expect, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { TaskStart } from './TaskStart'
import { prepareTask } from './data/preparation'
import type { API } from './ui'

afterEach(cleanup)

it('新项目从数据接入开始，目标沿着关联、特征和建模页面传递', () => {
  const go = vi.fn()
  render(<TaskStart flow={{}} go={go} />)
  fireEvent.click(screen.getByRole('button', { name: '数值回归' }))
  expect(go).toHaveBeenCalledWith('data', 'intent-regression:connect')
  const entry = prepareTask({
    id: 'intent-regression:connect',
    go,
    notice: vi.fn(),
    project: 'p',
    api: vi.fn() as API,
  })
  expect(entry.id).toBe('connect')
  entry.go('features', 'snap_1')
  expect(go).toHaveBeenCalledWith('features', 'intent-regression:snap_1')
  entry.go('models', 'f-123')
  expect(go).toHaveBeenCalledWith('models', 'intent-regression:f-123')
  entry.go('settings')
  expect(go).toHaveBeenCalledWith('settings', undefined)
})
it('已有特征时从更多任务直达对应的输入版本', () => {
  const go = vi.fn()
  render(<TaskStart flow={{ features: { id: 'fv1', name: '用户画像', size: 3 } }} go={go} />)
  fireEvent.click(screen.getByRole('button', { name: '更多任务' }))
  fireEvent.click(screen.getByRole('button', { name: '异常检测' }))
  expect(go).toHaveBeenCalledWith('models', 'intent-anomaly:fv1')
})
