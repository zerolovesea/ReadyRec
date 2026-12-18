import { Choice } from '../../shared/Choice'
import { useState } from 'react'
import { ChartNoAxesCombined } from 'lucide-react'
import { type API, Button, Field } from '../ui'
import type { Run } from './types'
type Pair = {
  baseline_id: string
  candidate_id: string
  metric: string
  direction: 'lower' | 'higher'
  subjects: number
  resamples: number
  base: number
  value: number
  delta: number
  lower: number
  upper: number
}

const fmt = (x: number) => x.toLocaleString('zh-CN', { maximumFractionDigits: 6 })
const available = (run: Run) => run.state === 'succeeded' && ['pending', 'approved'].includes(run.approval)
export function Comparison({ api, run, items }: { api: API; run: Run; items: Run[] }) {
  const [selected, choose] = useState('')
  const [pair, set] = useState<Pair>()
  const [busy, wait] = useState(false)
  const [error, warn] = useState('')
  if (!['recommendation', 'classification', 'regression'].includes(run.task) || !available(run)) return null
  const peers = items.filter((v) => v.id !== run.id && v.task === run.task && available(v))
  const base = peers.find((v) => v.id === selected) ?? peers.find((v) => v.cohort === run.cohort)
  async function calculate() {
    if (!base || busy) return
    wait(true)
    warn('')
    try {
      const stats = await api<Pair>('/comparisons', { baseline_id: base.id, candidate_id: run.id })
      set(stats)
    } catch (e) {
      warn((e as Error).message)
    } finally {
      wait(false)
    }
  }
  return (
    <details className="fit-comparison">
      <summary>与历史基准配对比较</summary>
      <div className="stack">
        <p className="muted">
          使用相同的测试主体、标签、权重和分组限制。对每位主体的贡献进行 1,000 次有放回配对抽样。
        </p>
        {!peers.length ? (
          <small>还没有同类可用版本，可复制训练并更换算法。</small>
        ) : (
          <>
            <div className="row">
              <Field label="基准版本">
                <Choice
                  value={base?.id || ''}
                  disabled={busy}
                  onValueChange={(choice) => {
                    choose(choice)
                    warn('')
                    set(undefined)
                  }}
                >
                  <option disabled value="">
                    没有口径一致的版本
                  </option>
                  {peers.map((v) => (
                    <option key={v.id} value={v.id} disabled={v.cohort !== run.cohort}>
                      {v.name} · {v.version_name}
                      {v.cohort !== run.cohort ? ' · 口径不同' : ''}
                    </option>
                  ))}
                </Choice>
              </Field>
              <Button busy={busy} disabled={!base} onClick={calculate}>
                <ChartNoAxesCombined size={15} />
                配对比较
              </Button>
            </div>
            {error && <p role="alert">{error}</p>}
            {pair && pair.baseline_id === base?.id && (
              <>
                <strong>
                  {pair.metric} · {pair.subjects.toLocaleString()} 位主体 ·{' '}
                  {pair.direction === 'higher' ? '越高越好' : '越低越好'}
                </strong>
                <div className="fit-facts">
                  <div>
                    <small>基准值</small>
                    <strong>{fmt(pair.base)}</strong>
                  </div>
                  <div>
                    <small>当前值</small>
                    <strong>{fmt(pair.value)}</strong>
                  </div>
                  <div>
                    <small>差值</small>
                    <strong>{fmt(pair.delta)}</strong>
                  </div>
                </div>
                <p>
                  差值的 95% 区间为 [{fmt(pair.lower)}, {fmt(pair.upper)}]。
                  {pair.lower <= 0 && pair.upper >= 0 ? '区间包含零，差异证据不足。' : '区间未包含零。'}
                  仅用于离线比较。
                </p>
              </>
            )}
          </>
        )}
      </div>
    </details>
  )
}
