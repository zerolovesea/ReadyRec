import { expect, it } from 'vitest'
import { fields, samplesCsv } from './samples'

it('导出单轮原始值，保留有效零值，剔除未知字段，缺失值保持为空', () => {
  const csv = samplesCsv([
    { rows: 1000000, algorithm: 2, round: 1, total_ms: 123.4, spill_bytes: 0, private_extra: 11111 },
  ])
  const [head, first, end] = csv.split('\r\n')
  expect(head.split(',')).toEqual(['rows', 'algorithm', 'round', ...fields])
  expect(first.split(',').slice(0, 5)).toEqual(['1000000', 'rank_lr', '1', '123.4', ''])
  expect(first.split(',')[3 + fields.indexOf('spill_bytes')]).toBe('0')
  expect(csv).not.toContain('11111')
  expect(end).toBe('')
})
