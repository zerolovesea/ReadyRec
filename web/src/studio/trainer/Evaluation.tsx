import { Popover } from '@base-ui/react/popover'
import { useState, useRef, type CSSProperties } from 'react'
import { ArrowDownRight, ArrowUpRight, ChartNoAxesColumn, ChartScatter, Grid2X2, Search } from 'lucide-react'
import { metricLabel as label, display, priority } from '../spark/measures'
import { Indicator } from '../Motion'
import './evaluation.css'

type Values = Record<string, number>
type Fold = 'test' | 'valid'
const folds = { test: '测试集', valid: '验证集' }
const matrixKeys = ['tp', 'fn', 'fp', 'tn']
const useful = [
  'auc',
  'accuracy',
  'precision',
  'recall',
  'f1',
  'ks',
  'ndcg',
  'hr',
  'map',
  'mrr',
  'coverage',
  'rmse',
  'mae',
  'r2',
  'mse',
  'logloss',
  'loss',
  'silhouette',
  'observed_clusters',
  'flag_rate',
  'average_precision',
  'mean_score',
  'p95',
]
const bounded = new Set([
  'auc',
  'accuracy',
  'precision',
  'recall',
  'f1',
  'ks',
  'ndcg',
  'hr',
  'map',
  'mrr',
  'coverage',
  'flag_rate',
  'average_precision',
])
function compact(key: string, n: number) {
  if (!Number.isFinite(n)) return '—'
  const base = key.split('/').at(-1)!.split('@')[0]
  if (
    [
      'accuracy',
      'precision',
      'recall',
      'hr',
      'coverage',
      'flag_rate',
      'average_precision',
      'retention',
    ].includes(base)
  )
    return (n * 100).toFixed(2) + '%'
  if (bounded.has(base) || base === 'r2') return n.toFixed(4)
  return display(key, n)
}
const pct = (x: number) => x * 100 + '%'
const number = (v: number) => v.toLocaleString('zh-CN', { maximumFractionDigits: 4 })

function ScoreBoard({ values, keys }: { values: Values; keys: string[] }) {
  const valid = keys.some((k) => Number.isFinite(values['valid/' + k]))
  const test = keys.some((k) => Number.isFinite(values['test/' + k]))
  const container = useRef<HTMLElement>(null)
  return (
    <section ref={container} className="ev-board ev-paper" data-both={test && valid} aria-label="核心指标">
      <div className="ev-score-head">
        <h3>
          <ChartNoAxesColumn size={16} />
          核心指标
        </h3>
        {test && (
          <small>
            <i />
            {folds.test}
          </small>
        )}
        {valid && (
          <small className="ev-valid">
            <i />
            {folds.valid}
          </small>
        )}
      </div>
      <div className="ev-list">
        {keys.map((key, i) => {
          const a = values['test/' + key],
            b = values['valid/' + key]
          const track =
            bounded.has(key.split('@')[0]) && [a, b].every((x) => !Number.isFinite(x) || (x >= 0 && x <= 1))
          const diff = a - b
          return (
            <div key={key} className="ev-line">
              <Popover.Root modal={false}>
                <Popover.Trigger style={{ '--delay': i * 40 + 'ms' } as CSSProperties}>
                  <span>{label(key)}</span>
                  {track ? (
                    <span className="ev-track" aria-hidden="true">
                      {Number.isFinite(b) && <i className="ev-reference" style={{ left: pct(b) }} />}
                      {Number.isFinite(a) && <i className="ev-value" style={{ width: pct(a) }} />}
                    </span>
                  ) : (
                    <span />
                  )}
                  {test && <b>{compact('test/' + key, a)}</b>}
                  {valid && <span className="ev-muted">{compact('valid/' + key, b)}</span>}
                </Popover.Trigger>
                <Popover.Portal container={container} className="ev-portal">
                  <Popover.Positioner
                    positionMethod="fixed"
                    sideOffset={5}
                    collisionPadding={10}
                    className="ev-anchor"
                  >
                    <Popover.Popup className="ev-precision" aria-label={label(key) + ' 精确值'}>
                      {Number.isFinite(a) && (
                        <code>
                          test/{key} {a}
                        </code>
                      )}
                      {Number.isFinite(b) && (
                        <code>
                          valid/{key} {b}
                        </code>
                      )}
                      {Number.isFinite(diff) && (
                        <span>
                          测试集 − 验证集{' '}
                          {diff > 0 ? (
                            <ArrowUpRight size={14} />
                          ) : diff < 0 ? (
                            <ArrowDownRight size={14} />
                          ) : null}
                          {Number(diff.toPrecision(5))}
                        </span>
                      )}
                    </Popover.Popup>
                  </Popover.Positioner>
                </Popover.Portal>
              </Popover.Root>
            </div>
          )
        })}
      </div>
    </section>
  )
}

function matrix(data: Values, fold: Fold) {
  const cells = matrixKeys.map((k) => data[fold + '/' + k])
  return cells.every((n) => Number.isFinite(n) && n >= 0) && cells.some((n) => n > 0) ? cells : undefined
}
function coverage(data: Values, fold: Fold) {
  const v = data[fold + '/coverage']
  return Number.isFinite(v) && v >= 0 && v <= 1
}
function FoldSwitch({ fold, set }: { fold: Fold; set: (v: Fold) => void }) {
  return (
    <div className="ev-switch" role="group" aria-label="切换评估集">
      <Indicator value={fold} />
      {(['test', 'valid'] as const).map((v) => (
        <button type="button" key={v} aria-pressed={v === fold} onClick={() => set(v)}>
          {folds[v]}
        </button>
      ))}
    </div>
  )
}
function Breakdown({ values, threshold }: { values: Values; threshold?: number }) {
  const [picked, set] = useState<Fold>('test')
  const isMatrix = !!(matrix(values, 'test') || matrix(values, 'valid'))
  const has = (v: Fold) => (isMatrix ? !!matrix(values, v) : coverage(values, v))
  const fold = has(picked) ? picked : has('test') ? 'test' : 'valid'
  const cells = matrix(values, fold)
  if (!has(fold)) return null
  const total = cells?.reduce((sum, v) => sum + v, 0) ?? 0
  const ratio = values[fold + '/coverage']
  const parts = [
    ['subjects', '评估主体'],
    ['excluded', '排除的正反馈'],
    ['items', '索引物品'],
  ] as const
  return (
    <section className="ev-paper ev-breakdown" aria-label={isMatrix ? '混淆矩阵' : '物品覆盖率'}>
      <div className="ev-head">
        <h3>
          {isMatrix ? <Grid2X2 size={15} /> : <ChartScatter size={16} />}
          {isMatrix ? '混淆矩阵' : '物品覆盖率'}
        </h3>
        {has('valid') && has('test') ? <FoldSwitch fold={fold} set={set} /> : <small>{folds[fold]}</small>}
      </div>
      {cells ? (
        <div className="ev-heat" key={fold}>
          <span />
          <span>预测正类</span>
          <span>预测负类</span>
          {[0, 1].map((row) => (
            <div className="ev-matrix-row" key={row}>
              <span>实际{row ? '负' : '正'}类</span>
              {[0, 1].map((col) => {
                const i = row * 2 + col
                const share = cells[i] / total
                const desc = ['命中', '漏报', '误报', '正确排除'][i]
                return (
                  <div
                    key={i}
                    className="ev-cell"
                    data-match={row === col && cells[i] > 0}
                    style={{ '--intensity': 22 + Math.sqrt(share) * 78 + '%' } as CSSProperties}
                    title={
                      matrixKeys[i].toUpperCase() +
                      ' · ' +
                      cells[i] +
                      ' · 占总权重 ' +
                      (share * 100).toFixed(2) +
                      '%'
                    }
                  >
                    <b>{number(cells[i])}</b>
                    <small>{desc}</small>
                  </div>
                )
              })}
            </div>
          ))}
          <div className="ev-foot">
            <small>权重合计 {number(total)}</small>
            {Number.isFinite(threshold) && <small>分类阈值 {threshold}</small>}
          </div>
        </div>
      ) : (
        <div className="ev-catalog" key={fold}>
          <div className="ev-gauge">
            <svg viewBox="0 0 120 120" aria-hidden="true">
              {Array.from({ length: 80 }, (_, i) => (
                <line
                  key={i}
                  x1="60"
                  y1="5"
                  x2="60"
                  y2={i % 4 === 0 ? 16 : 13}
                  transform={'rotate(' + i * 4.5 + ' 60 60)'}
                  data-filled={i < Math.round(80 * ratio)}
                  style={{ animationDelay: i * 5 + 'ms' }}
                />
              ))}
            </svg>
            <b>{compact(fold + '/coverage', ratio)}</b>
          </div>
          <dl>
            {parts.map(([field, title]) => {
              const value = values[(field === 'items' ? 'index' : fold) + '/' + field]
              if (!Number.isFinite(value)) return null
              return (
                <div key={field}>
                  <dt>{title}</dt>
                  <dd>{number(value)}</dd>
                </div>
              )
            })}
          </dl>
        </div>
      )}
    </section>
  )
}

export function MetricDetails({ values }: { values: Values }) {
  const [query, search] = useState('')
  const [rawValues, raw] = useState(false)
  const keys = priority(Object.keys(values).filter((k) => Number.isFinite(values[k])))
  const filter = query.trim().toLowerCase()
  const rows = Array.from(new Set(keys.map((k) => k.replace(/^(test|valid|train)\//, ''))))
    .map((k) => {
      const raw = ['test/', 'valid/', 'train/', ''].map((prefix) => prefix + k)
      return { key: k, title: label(k), raw: raw.map((key) => (Number.isFinite(values[key]) ? key : '')) }
    })
    .filter((row) => [row.title, ...row.raw].join(' ').toLowerCase().includes(filter))
  const columns = ['测试集', '验证集', '训练集', '其他']
    .map((name, i) => ({ name, i }))
    .filter(({ i }) => rows.some((r) => r.raw[i]))
  if (!keys.length) return null
  return (
    <details className="ev-all ev-paper">
      <summary>
        全部指标 <small>{keys.length}</small>
      </summary>
      <div className="row">
        <label className="ev-search">
          <Search size={15} />
          <input
            type="search"
            placeholder="搜索指标或字段"
            aria-label="搜索指标或字段"
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </label>
        <span className="spacer" />
        <button className="btn" type="button" aria-pressed={rawValues} onClick={() => raw(!rawValues)}>
          原始值
        </button>
      </div>
      {!rows.length ? (
        <p className="muted">没有匹配的指标</p>
      ) : (
        <div className="ev-scroll">
          <table>
            <thead>
              <tr>
                <th>指标</th>
                {columns.map((c) => (
                  <th key={c.name}>{c.name}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={row.key}>
                  <th scope="row" title={row.key}>
                    {rawValues ? row.key : row.title}
                  </th>
                  {columns.map(({ name, i }) => {
                    const key = row.raw[i]
                    return (
                      <td key={name} title={key ? key + ' · ' + values[key] : undefined}>
                        {key ? (rawValues ? values[key] : compact(key, values[key])) : '—'}
                      </td>
                    )
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </details>
  )
}

export function Evaluation({ values, threshold }: { values: Values; threshold?: number }) {
  const hasCoverage = coverage(values, 'test') || coverage(values, 'valid')
  const names = Array.from(
    new Set(
      Object.keys(values)
        .filter((k) => /^(test|valid)\//.test(k) && Number.isFinite(values[k]))
        .map((k) => k.split('/').slice(1).join('/')),
    ),
  )
  const rank = (key: string) => useful.indexOf(key.split('@')[0])
  const keys = names
    .filter(
      (k) =>
        rank(k) >= 0 && !(hasCoverage && k === 'coverage') && !(k === 'loss' && names.includes('logloss')),
    )
    .sort((a, b) => rank(a) - rank(b))
    .slice(0, 6)
  if (!keys.length && !hasCoverage && !matrix(values, 'test') && !matrix(values, 'valid')) return null
  return (
    <div className="ev-grid">
      {!!keys.length && <ScoreBoard values={values} keys={keys} />}
      <Breakdown values={values} threshold={threshold} />
    </div>
  )
}
