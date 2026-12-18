import { useEffect, useState } from 'react'
import { Indicator } from '../Motion'
import { Button, type API } from '../ui'
import type { Stats } from './types'

export function usePreview<T>(api: API, path: string, query: unknown, delay = 170) {
  const [state, set] = useState<{ api: API; path: string; payload: string; data?: T; error?: string }>()
  const payload = JSON.stringify(query)
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    if (!query) return
    let stale = false
    const timer = setTimeout(() => {
      api<T>(path, query)
        .then((data) => {
          if (!stale) set({ api, path, payload, data })
        })
        .catch((e: Error) => {
          if (!stale) set({ api, path, payload, error: e.message })
        })
    }, delay)
    return () => {
      stale = true
      clearTimeout(timer)
    }
  }, [api, path, payload, query, retry, delay])
  const current = state?.api === api && state.path === path && state.payload === payload
  return {
    data: current ? state.data : undefined,
    error: current ? state.error : undefined,
    refresh: () => {
      set(undefined)
      setRetry((n) => n + 1)
    },
  }
}

export function DataTable({ columns, rows }: { columns: string[]; rows: (string | number)[][] }) {
  return (
    <table className="ds-table">
      <thead>
        <tr>
          {columns.map((c) => (
            <th key={c} title={c}>
              {c}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {rows.map((r, i) => (
          <tr key={i}>
            {r.map((v, j) => (
              <td key={j} title={String(v)}>
                {typeof v === 'number' ? +v.toPrecision(6) : v || '—'}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

export function StatTable({ stats, total }: { stats: Stats[]; total: number }) {
  return (
    <DataTable
      columns={['字段', '类型', '缺失率', '唯一值', '均值', '最小值', 'P50', 'P95', '最大值']}
      rows={stats.map((s) => [
        s.name,
        s.numeric ? '数值' : '文本',
        ((100 * s.missing) / total).toFixed(2) + '%',
        s.distinct,
        ...[s.mean, s.min, s.p50, s.p95, s.max].map((v) => (s.numeric ? v : '—')),
      ])}
    />
  )
}

export function Tabs({
  items,
  value,
  change,
  detail,
}: {
  items: string[]
  value: number
  change: (n: number) => void
  detail?: string
}) {
  return (
    <div className="ds-tabs row">
      <Indicator value={value} />
      {items.map((x, i) => (
        <Button
          key={x}
          aria-pressed={value === i}
          className={value === i ? 'active' : ''}
          onClick={() => change(i)}
        >
          {x}
        </Button>
      ))}
      <span className="spacer" />
      <small>{detail}</small>
    </div>
  )
}

export function remember(key: string, val: unknown) {
  try {
    localStorage.setItem('rr.layout.' + key, JSON.stringify(val))
  } catch {
    /* Layout persistence is optional. */
  }
}
export function restore<T>(key: string, fallback: T): T {
  try {
    return JSON.parse(localStorage.getItem('rr.layout.' + key) ?? 'null') ?? fallback
  } catch {
    return fallback
  }
}
