import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { chooseOption } from '../../shared/choice.test-utils'
import { MetricHistory } from './MetricHistory'

afterEach(cleanup)

it('omits summaries, test results, selection counters and incomplete series', () => {
  const { container } = render(
    <MetricHistory
      series={{ 'test/auc': [0.4, 0.6], 'train/loss': [1], 'valid/loss': [NaN, 3], 'train/selected': [3, 3] }}
    />,
  )
  expect(container.firstChild).toBeNull()
})

it('draws exact loss samples, navigates by pointer and keyboard and switches metrics', async () => {
  const user = userEvent.setup()
  const { container } = render(
    <MetricHistory
      series={{
        'valid/auc': [0.8, 0.8],
        'train/loss': [0.9, 0.6, 0.35123456789],
        'valid/loss': [0.98, 0.71, 0.52],
      }}
    />,
  )
  const plot = screen.getByRole('slider', { name: '损失采样点' })
  expect(plot.getAttribute('aria-valuetext')).toContain('训练 0.35123456789，验证 0.52')
  expect(screen.getByTitle('0.35123456789').textContent).toBe('0.35123')
  expect(container.querySelectorAll('.mh-line')).toHaveLength(2)
  expect(container.querySelector('.mh-line')?.getAttribute('d')).toMatch(/^M[^L]+L[^L]+L[^L]+$/)
  vi.spyOn(plot, 'getBoundingClientRect').mockReturnValue(new DOMRect(5, 0, 100, 100))
  fireEvent(plot, new MouseEvent('pointermove', { bubbles: true, clientX: 55 }))
  expect(plot.getAttribute('aria-valuetext')).toContain('采样点 2，训练 0.6，验证 0.71')
  fireEvent.keyDown(plot, { key: 'ArrowLeft' })
  expect(plot.getAttribute('aria-valuenow')).toBe('1')
  fireEvent.keyDown(plot, { key: 'End' })
  expect(plot.getAttribute('aria-valuenow')).toBe('3')
  expect(screen.getByTitle('0.35123456789').textContent).toBe('0.35123')
  await chooseOption(user, screen.getByRole('combobox', { name: '曲线指标' }), 'auc')
  expect(screen.getByRole('slider').getAttribute('aria-valuemax')).toBe('2')
  expect(container.querySelector('.mh-line')?.getAttribute('d')).toBe('M0 50L1000 50')
})

it('keeps unequal or asynchronously sampled traces separate', async () => {
  const user = userEvent.setup()
  const series = { 'train/loss': [0.9, 0.7, 0.6], 'valid/loss': [0.81, 0.73] }
  const { container, rerender } = render(<MetricHistory series={series} />)
  expect(container.querySelectorAll('.mh-line')).toHaveLength(1)
  await chooseOption(user, screen.getByRole('combobox'), 'valid/loss')
  expect(screen.getByRole('slider').getAttribute('aria-valuemax')).toBe('2')
  const sameLength = { ...series, 'valid/loss': [1, 0.81, 0.73] }
  rerender(
    <MetricHistory series={sameLength} elapsed={{ 'train/loss': [1, 2, 3], 'valid/loss': [1, 3, 4] }} />,
  )
  expect(container.querySelectorAll('.mh-line')).toHaveLength(1)
  rerender(
    <MetricHistory series={sameLength} elapsed={{ 'train/loss': [1, 2, 3], 'valid/loss': [1, 2, 3] }} />,
  )
  expect(container.querySelectorAll('.mh-line')).toHaveLength(2)
})
