import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it } from 'vitest'
import { Evaluation, MetricDetails } from './Evaluation'

afterEach(cleanup)

it('compares two folds, keeps fractional weights and discloses raw precision on demand', async () => {
  const user = userEvent.setup()
  render(
    <Evaluation
      values={{
        'test/tp': 0.25,
        'test/fn': 1,
        'test/fp': 2,
        'test/tn': 0,
        'valid/tp': 8,
        'valid/fn': 2,
        'valid/fp': 1,
        'valid/tn': 9,
        'test/accuracy': 0.07692307692307693,
        'valid/accuracy': 0.85,
      }}
      threshold={0.4}
    />,
  )
  const matrix = within(screen.getByRole('region', { name: '混淆矩阵' }))
  expect(matrix.getByText('权重合计 3.25')).toBeTruthy()
  expect(matrix.getByText('分类阈值 0.4')).toBeTruthy()
  await user.click(matrix.getByRole('button', { name: '验证集' }))
  expect(matrix.getByText('权重合计 20')).toBeTruthy()
  const score = screen.getByRole('button', { name: /准确率.*7.69%.*85.00%/ })
  await user.click(score)
  const popup = await screen.findByRole('dialog', { name: '准确率 精确值' })
  expect(popup.textContent).toContain('0.07692307692307693')
  await user.keyboard('{Escape}')
})
it('shows recommendation coverage without combining excluded rows and subjects', () => {
  render(
    <Evaluation
      values={{
        'test/ndcg@20': 0.4,
        'test/coverage': 0.128,
        'test/subjects': 123,
        'test/excluded': 7,
        'test/tn': 0,
      }}
    />,
  )
  expect(screen.getByText('12.80%')).toBeTruthy()
  expect(screen.getByText('123')).toBeTruthy()
  expect(screen.getByText('7')).toBeTruthy()
  expect(screen.queryByText('混淆矩阵')).toBeNull()
})
it('keeps missing and negative values distinct and allows searching original fields', async () => {
  const user = userEvent.setup()
  render(<MetricDetails values={{ 'test/r2': -1.5035456, 'train/r2': 0, 'valid/loss': 4 }} />)
  await user.click(screen.getByText('全部指标'))
  expect(screen.getByText('-1.5035')).toBeTruthy()
  expect(screen.getByText('0.0000')).toBeTruthy()
  expect(screen.getAllByText('—').length).toBeGreaterThan(0)
  await user.type(screen.getByRole('searchbox'), 'test/r2')
  expect(screen.queryByText('损失')).toBeNull()
  await user.click(screen.getByText('原始值'))
  expect(screen.getByText('-1.5035456')).toBeTruthy()
})
