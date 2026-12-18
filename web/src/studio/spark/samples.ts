import type { Job } from './model'

export const algorithms = ['popular', 'content', 'rank_lr']
export const fields = [
  'total_ms',
  'features_ms',
  'fit_ms',
  'predict_ms',
  'subjects',
  'result_rows',
  'short',
  'empty',
  'spill_bytes',
  'peak_execution_memory_bytes',
  'peak_heap_bytes',
  'retries',
  'tasks',
  'max_task_ms',
  'mean_task_ms',
  'executor_cpu_ms',
  'shuffle_read_bytes',
  'shuffle_write_bytes',
]

// Fixed column names and numeric values keep exports independent of user text,
// gateway logs and the localized units displayed in the comparison chart.
export function samplesCsv(records: NonNullable<Job['benchmarks']>) {
  const cell = (value: number) => (Number.isFinite(value) && value >= 0 ? String(value) : '')
  const rows = records.map((r) => [
    cell(r.rows),
    Number.isInteger(r.algorithm) ? (algorithms[r.algorithm] ?? '') : '',
    cell(r.round),
    ...fields.map((key) => cell(r[key])),
  ])
  return [['rows', 'algorithm', 'round', ...fields], ...rows].map((r) => r.join(',')).join('\r\n') + '\r\n'
}
