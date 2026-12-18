import { afterEach, expect, it } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Timeline } from './Timeline'
import { feedback } from './insight'

afterEach(cleanup)

it('运维时间轴首尾均可见，保留相邻刻度间距', () => {
  const points = Array.from({ length: 14 }, (_, i) => ({ label: String(i), value: i }))
  const { container } = render(<Timeline title="响应" points={points} />)
  const labels = Array.from(container.querySelectorAll('.xlabels span'), (el) => el.textContent)
  expect(labels).toEqual(['0', '4', '9', '13'])
})

it('多场景使用汇总后的曝光作分母，零点击与无曝光分别展示', () => {
  const total = feedback([
    { requests: 3, impressions: 2, clicked_impressions: 2 },
    { requests: 7, impressions: 6, clicked_impressions: 1 },
  ])
  expect(total).toEqual([10, 8, 3, 37.5])
  expect(feedback([{ requests: 1, impressions: 0, clicked_impressions: 0 }])[3]).toBeUndefined()
  expect(feedback([{ requests: 1, impressions: 4, clicked_impressions: 0 }])[3]).toBe(0)
})

it('键盘可按时间查看断点，不将无曝光时段填为零，且不能越过数据边界', async () => {
  const user = userEvent.setup()
  const points = [
    { label: '上午', value: 0 },
    { label: '中午', value: null },
    { label: '下午', value: 37.5 },
  ]
  const { container } = render(<Timeline title="曝光点击率" points={points} suffix="%" />)
  const chart = screen.getByRole('slider', { name: '曝光点击率' })
  const value = () => chart.getAttribute('aria-valuetext')
  expect(value()).toBe('下午 37.5%')
  expect(container.querySelector('path.line')?.getAttribute('d')).not.toContain('L')
  await user.tab()
  await user.keyboard('{ArrowLeft}')
  expect(value()).toBe('中午 无曝光')
  await user.keyboard('{ArrowLeft}{ArrowLeft}')
  expect(value()).toBe('上午 0%')
  await user.keyboard('{ArrowRight}{ArrowRight}{ArrowRight}')
  expect(value()).toBe('下午 37.5%')
})

it('覆盖分布触摸定位后保留选中项，更新数据后不读越界位置', () => {
  const points = [
    { label: '已处理', value: 943 },
    { label: '空结果', value: 0 },
  ]
  const { rerender } = render(<Timeline title="覆盖" points={points} initial={0} bars />)
  const chart = screen.getByRole('slider')
  chart.getBoundingClientRect = () => new DOMRect(100, 0, 200, 60)
  // jsdom 没有 PointerEvent 构造器时仍要传递坐标和指针类型。
  const point = (type: string) => {
    const event = new MouseEvent(type, { bubbles: true, clientX: 299 })
    Object.defineProperty(event, 'pointerType', { value: 'touch' })
    fireEvent(chart, event)
  }
  point('pointerdown')
  point('pointerout')
  expect(chart.getAttribute('aria-valuetext')).toBe('空结果 0')
  rerender(<Timeline title="覆盖" points={points.slice(0, 1)} bars />)
  expect(chart.getAttribute('aria-valuetext')).toBe('已处理 943')
  rerender(<Timeline title="覆盖" points={[]} bars />)
  expect(screen.getByRole('status').textContent).toContain('等待')
})
