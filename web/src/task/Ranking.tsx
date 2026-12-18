import { useState } from 'react'
import type { V1 } from '../api/client'
import { Select } from '../shared/ui'

type Rule = V1['RankRule']
const labels = { higher: '越高越好', lower: '越低越好', closer: '接近当前值', newer: '越新越好' }

/** 仅为数值和时间列提供加权入口，不把业务分当作相似候选来源。 */
export function Ranking({
  features,
  rules,
  update,
}: {
  features: V1['Feature'][]
  rules: Rule[]
  update: (rules: Rule[]) => void
}) {
  const eligible = features.filter((f) => f.kind === 'number' || f.kind === 'time')
  const available = eligible.filter((f) => !rules.some((r) => r.feature === f.key))
  const [key, choose] = useState('')
  const [preference, prefer] = useState<Rule['mode']>('higher')
  const [min, lo] = useState('0')
  const [max, hi] = useState('1')
  const [span, within] = useState('1')
  const [days, window] = useState('7')
  const [weight, setWeight] = useState('1')
  if (!eligible.length) return null
  const feature = available.find((f) => f.key === key) ?? available[0]
  const mode = feature?.kind === 'time' ? 'newer' : preference === 'newer' ? 'higher' : preference
  const prefix = { feature: feature?.key, weight: Number(weight) }
  const value: Rule =
    mode === 'newer'
      ? { ...prefix, mode, days: Number(days) }
      : mode === 'closer'
        ? { ...prefix, mode, span: Number(span) }
        : { ...prefix, mode, min: Number(min), max: Number(max) }
  const valid =
    Number(weight) > 0 &&
    Number(weight) <= 5 &&
    (mode === 'newer'
      ? Number.isInteger(Number(days)) && Number(days) > 0
      : mode === 'closer'
        ? Number(span) > 0
        : !!max && !!min && Number(max) > Number(min))
  const input = (label: string, value: string, set: (v: string) => void) => (
    <label>
      {label}
      <input type="number" step="any" value={value} onChange={(e) => set(e.target.value)} />
    </label>
  )
  return (
    <details open={!!rules.length}>
      <summary>调整业务分 · {rules.length} / 3</summary>
      <p>召回分权重为 1，业务分权重需大于 0 且不超过 5。每列只能参与一次，行为候选保持原序。</p>
      {rules.map((rule, i) => (
        <div className="row" key={rule.feature}>
          <strong>{rule.feature}</strong>
          {labels[rule.mode]} · 权重 {rule.weight}
          <button onClick={() => update(rules.filter((_, j) => i !== j))}>移除</button>
        </div>
      ))}
      {feature && rules.length < 3 && (
        <>
          <div className="fields">
            <Select
              label="业务列"
              value={feature.key}
              items={available.map((f) => f.key)}
              labels={Object.fromEntries(available.map((f) => [f.key, f.column]))}
              onChange={choose}
            />
            <Select
              label="偏好"
              value={mode}
              items={
                feature.kind === 'time' ? (['newer'] as const) : (['higher', 'lower', 'closer'] as const)
              }
              labels={labels}
              onChange={prefer}
            />
            {input('权重', weight, setWeight)}
          </div>
          <div className="fields">
            {mode === 'newer' ? (
              input('回看天数', days, window)
            ) : mode === 'closer' ? (
              input('差值上限', span, within)
            ) : (
              <>
                {input('原始值下限', min, lo)}
                {input('原始值上限', max, hi)}
              </>
            )}
          </div>
          <button disabled={!valid} onClick={() => update([...rules, value])}>
            添加权重
          </button>
        </>
      )}
    </details>
  )
}
