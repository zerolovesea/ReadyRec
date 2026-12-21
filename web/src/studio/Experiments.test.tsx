import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import Experiments from './Experiments'
import type { API } from './ui'

vi.mock('uplot', () => ({
  default: class {
    destroy() {}
    setSize() {}
  },
}))

beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  )
})

afterEach(() => {
  cleanup()
  localStorage.clear()
  vi.unstubAllGlobals()
})

function workspace(...scores: Record<string, number[]>[]) {
  const items = scores.map((metrics, i) => ({
    id: 'r' + i,
    name: '点击预测',
    version_name: 'v' + (i + 1),
    state: 'succeeded',
    cohort: 'a',
    params: { loss: 'bce' },
    metrics,
  }))
  const go = vi.fn()
  const api: API = async <T,>() => ({ items }) as T
  render(<Experiments api={api} project="p" id="r0" go={go} notice={vi.fn()} />)
  return { go, user: userEvent.setup() }
}

it('单次评估用紧凑数值，区分比率、排名分数和零值，原始值保留全部精度', async () => {
  const { user } = workspace({
    'test/auc': [0.8604526474183],
    'test/accuracy': [0.8751],
    'test/recall@10': [0],
    'test/ndcg@10': [0.812],
    'test/secondary/precision': [0.25],
    'test/f1': [],
  })
  const scores = within(await screen.findByLabelText('测试集指标'))
  for (const label of [
    '准确率',
    '87.51%',
    'AUC',
    '0.86045',
    '召回率@10',
    '0%',
    'NDCG@10',
    '0.812',
    '次目标 · 精确率',
    '25%',
  ]) {
    expect(scores.getByText(label)).toBeTruthy()
  }
  expect(scores.queryByText('F1')).toBeNull()
  expect(screen.queryByRole('img')).toBeNull()
  await user.click(screen.getByRole('button', { name: '测试集原始值' }))
  expect(scores.getByText('test/auc')).toBeTruthy()
  expect(scores.getByText('0.8604526474183')).toBeTruthy()
  expect(scores.getByText('0.8751')).toBeTruthy()
})

it('多实验按同一指标横向对齐，缺失值不当作零，损失越低越好，计数和相同分数不标优', async () => {
  const { user } = workspace(
    {
      'test/accuracy': [0.77],
      'test/loss': [0.5],
      'test/tp': [100],
      'test/f1': [0.62],
      'test/recall': [0],
    },
    { 'test/accuracy': [0.82], 'test/loss': [0.65], 'test/tp': [0], 'test/f1': [0.62] },
  )
  const table = within(await screen.findByRole('table', { name: '测试集指标' }))
  expect(table.getAllByRole('columnheader').map((h) => h.textContent)).toEqual([
    '指标',
    '点击预测-v1',
    '点击预测-v2',
  ])
  expect(table.getByText('82%').dataset.best).toBe('true')
  expect(table.getByText('0.5').dataset.best).toBe('true')
  expect(table.getByText('100').dataset.best).toBe('false')
  expect(table.getAllByText('0.62').every((el) => el.dataset.best === 'false')).toBe(true)
  expect(table.getByText('0%').dataset.best).toBe('false')
  expect(table.getByText('—')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '隐藏 点击预测-v2' }))
  expect(screen.queryByRole('table')).toBeNull()
  expect(screen.getByText('77%')).toBeTruthy()
})

it('支持以中文或原始键搜索，真实多点序列可展开原值并复制实验', async () => {
  const { user, go } = workspace(
    { 'train/loss': [0.51234567891, 0.42], 'test/accuracy': [0.6] },
    { 'train/loss': [0.43], 'test/accuracy': [0.5] },
  )
  await screen.findByRole('img', { name: /train\/loss/ })
  expect(screen.getAllByRole('img')).toHaveLength(1)
  const search = screen.getByPlaceholderText('搜索指标')
  await user.type(search, '准确率')
  expect(screen.queryByRole('img')).toBeNull()
  expect(screen.getByText('60%')).toBeTruthy()
  await user.clear(search)
  await user.type(search, 'train/loss')
  expect(screen.queryByText('60%')).toBeNull()
  await user.click(screen.getByRole('button', { name: '展开 train/loss' }))
  const details = within(screen.getByRole('dialog', { name: '指标详情' }))
  expect(details.getByText('0.51234567891')).toBeTruthy()
  await user.click(details.getByRole('button', { name: '关闭' }))
  await user.click(screen.getByRole('button', { name: '复制实验' }))
  expect(go).toHaveBeenCalledWith('models', 'r0')
})

it('仅合并二分类交叉熵中逐点相同的损失别名', async () => {
  workspace({ 'test/loss': [0.5], 'test/logloss': [0.5], 'valid/loss': [0.4], 'valid/logloss': [0.6] })
  const test = within(await screen.findByLabelText('测试集指标'))
  const valid = within(screen.getByLabelText('验证集指标'))
  expect(test.queryByText('Log Loss')).toBeNull()
  expect(test.getByText('0.5')).toBeTruthy()
  expect(valid.getByText('Log Loss')).toBeTruthy()
})

it('实验列表按游标翻页，仅请求可见实验曲线和当前日志', async () => {
  const user = userEvent.setup()
  const calls: string[] = []
  const api: API = async <T,>(path: string) => {
    calls.push(path)
    if (path.endsWith('/logs')) return { items: ['本页日志'] } as T
    const second = path.includes('cursor=r1') || path.includes('ids=r2')
    const item = {
      id: second ? 'r2' : 'r1',
      name: second ? '第二页' : '第一页',
      state: 'succeeded',
      cohort: 'a',
      metrics: { 'test/auc': [0.75] },
    }
    return { items: [item], summary: !path.includes('ids='), next_cursor: second ? '' : 'r1' } as T
  }
  render(<Experiments api={api} project="p" id="" go={vi.fn()} notice={vi.fn()} />)
  await screen.findByLabelText('测试集指标')
  await user.click(screen.getByRole('button', { name: '下一页实验' }))
  await screen.findByLabelText('测试集指标')
  expect(calls).toContain('/runs?limit=50&cursor=r1')
  expect(calls).toContain('/runs?ids=r2')
  await user.click(screen.getByRole('button', { name: '训练日志' }))
  expect(await screen.findByText('本页日志')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: '上一页实验' }))
  await screen.findByRole('button', { name: '下一页实验' })
  expect(calls).toContain('/runs/r1/logs')
})
