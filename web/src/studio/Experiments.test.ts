import { expect, it, vi } from 'vitest'
vi.mock('uplot', () => ({ default: class {} }))
import { pickRange } from './Experiments'
import { smooth, short, alignSeries, tickLabels } from './MetricPlot'
import type { Run } from './trainer/types'

it('拖动连续勾选，反向恢复开始前状态', () => {
  const list = ['a', 'b', 'c', 'd'].map((id) => ({ id })) as Run[]
  const first = { first: 0, goal: true, before: ['c'] }
  expect(pickRange(first, 3, list).sort()).toEqual(['a', 'b', 'c', 'd'])
  expect(pickRange(first, 1, list).sort()).toEqual(['a', 'b', 'c'])
  expect(pickRange({ ...first, first: 3, goal: false }, 1, list)).toEqual([])
  expect(first.before).toEqual(['c'])
})
it('平滑值与原值分开，保留版本名末尾', () => {
  const points = [2, 4, 1]
  expect(smooth(points, 0.5)).toEqual([2, 3, 2])
  expect(points).toEqual([2, 4, 1])
  expect(short('Ranking-Experiment-01', 12)).toMatch(/…t-01$/)
})

it('按实际时间对齐，不填造异步缺失点', () => {
  expect(
    alignSeries(
      [
        [1, 2],
        [0, 3],
      ],
      [
        [0.1, 0.3],
        [0.1, 0.2],
      ],
    ),
  ).toEqual({
    xs: [0.1, 0.2, 0.3],
    ys: [
      [1, null, 2],
      [0, 3, null],
    ],
  })
  expect(alignSeries([[0, 2], [3]])).toEqual({
    xs: [1, 2],
    ys: [
      [0, 2],
      [3, null],
    ],
  })
})

it('窄范围精度不压成同一个刻度', () => {
  expect(new Set(tickLabels([0.6034, 0.60345, 0.6035, 0.60355])).size).toBe(4)
})
