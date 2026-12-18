import { Choice } from './Choice'
import { useRef, useState, type ReactNode } from 'react'
import { AlertCircle, Check, ChevronRight } from 'lucide-react'
import { RequestError, type V1, type Guard } from '../api/client'

/** 转为浏览器所在时区，保持日期时间输入框的分钟精度。 */
export function localTime(time: string | number) {
  const date = new Date(time)
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}

/** 已冻结时间的本地展示。 */
export function display(time?: string | null) {
  return time ? localTime(time).replace('T', ' ') : '未提供'
}

/** 根据后端诊断列出可修复的来源、步骤及行列。 */
export function Failure({ error }: { error?: unknown }) {
  if (!error) return null
  const detail = error instanceof RequestError ? error.detail : undefined
  return (
    <div className="failure" role="alert">
      <AlertCircle size={17} />
      <div>
        {detail?.code && <b>{detail.code} · </b>}
        {error instanceof Error ? error.message : '操作未完成，请检查网络后重试。'}
        {detail?.issues?.map((i, index) => (
          <div key={index}>
            {[i.scene, i.input, i.step, i.row && '第 ' + i.row + ' 行', i.column, i.fix]
              .filter(Boolean)
              .join(' / ')}
          </div>
        ))}
        {detail?.code === 'BUSY' && <p>任务槽正忙，请先在最近任务中核对当前进度。</p>}
      </div>
    </div>
  )
}

/** 任务失败与入口校验失败共用相同的定位方式。 */
export function Issue({ value }: { value?: V1['Error'] | null }) {
  return value ? <Failure error={new RequestError(422, value.message, value)} /> : null
}

/** 原始列报告支持拖动、方向键改变列宽，双击或回车恢复自动布局。 */
function AdjustableColumn({ label }: { label: string }) {
  const drag = useRef({ x: 0, width: 0 })
  const [size, set] = useState<number>()
  const resize = (n: number) => set(Math.round(Math.min(720, Math.max(80, n))))
  return (
    <th style={{ minWidth: size }}>
      {label}
      <span
        role="separator"
        className="sizer"
        aria-label={label + '列宽'}
        aria-orientation="vertical"
        aria-valuenow={size}
        aria-valuemin={80}
        aria-valuemax={720}
        tabIndex={0}
        title="拖动或用左右方向键调整列宽，双击或回车还原"
        onDoubleClick={() => set(undefined)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') set(undefined)
          if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
          e.preventDefault()
          resize((size ?? e.currentTarget.parentElement!.offsetWidth) + (e.key === 'ArrowLeft' ? -20 : 20))
        }}
        onPointerDown={(e) => {
          drag.current = { x: e.clientX, width: e.currentTarget.parentElement!.offsetWidth }
          e.currentTarget.setPointerCapture(e.pointerId)
        }}
        onPointerMove={(e) => {
          if (e.currentTarget.hasPointerCapture(e.pointerId))
            resize(drag.current.width + e.clientX - drag.current.x)
        }}
      />
    </th>
  )
}

/** 用真实表格展示有界报告，首列和表头固定。 */
export function Grid({
  labels,
  rows,
  adjustable,
}: {
  labels: string[]
  rows: ReactNode[][]
  adjustable?: boolean
}) {
  return (
    <div className="grid-scroll" tabIndex={0}>
      <table>
        <thead>
          <tr>
            {labels.map((label) =>
              adjustable ? <AdjustableColumn key={label} label={label} /> : <th key={label}>{label}</th>,
            )}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, i) => (
            <tr key={i}>
              {row.map((cell, j) => (
                <td key={j}>{cell ?? '未提供'}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

/** 选项从受信的枚举或发现结果反查，禁止任意类型断言。 */
export function Select<T extends string>({
  value,
  items,
  onChange,
  label,
  labels,
  empty,
  disabled,
}: {
  value: T | string
  items: readonly T[]
  onChange: (value: T) => void
  label: string
  labels?: Partial<Record<T, string>>
  empty?: string
  disabled?: boolean
}) {
  return (
    <label>
      {label}
      <Choice
        aria-label={label}
        value={value}
        disabled={disabled}
        onValueChange={(choice) => {
          const next = items.find((item) => item === choice)
          if (next !== undefined) onChange(next)
        }}
      >
        {empty && (
          <option value="" disabled>
            {empty}
          </option>
        )}
        {items.map((item) => (
          <option key={item} value={item}>
            {labels?.[item] ?? item}
          </option>
        ))}
      </Choice>
    </label>
  )
}

/** 有界字段编辑。 */
export function NumberInput({
  label,
  value,
  onChange,
  min = 1,
  max = 20,
}: {
  label: string
  value: number
  onChange: (n: number) => void
  min?: number
  max?: number
}) {
  return (
    <label>
      {label}
      <input
        type="number"
        min={min}
        max={max}
        value={value}
        onChange={(event) => onChange(event.target.valueAsNumber || 0)}
      />
    </label>
  )
}

/** 仅在应用且通过完整契约校验后替换草稿。 */
export function JsonEditor<T>({
  label,
  value,
  check,
  onChange,
}: {
  label: string
  value: T
  check: Guard<T>
  onChange: (next: T) => void
}) {
  const [text, set] = useState<string>()
  const [error, setError] = useState('')
  return (
    <details>
      <summary>{label}</summary>
      <textarea
        spellCheck={false}
        aria-label={label}
        rows={10}
        value={text ?? JSON.stringify(value, null, 2)}
        onChange={(e) => set(e.target.value)}
      />
      {error && (
        <p role="alert" className="warning">
          {error}
        </p>
      )}
      <div className="row">
        <button
          type="button"
          onClick={() => {
            try {
              const parsed: unknown = JSON.parse(text ?? '')
              if (!check(parsed)) {
                setError('结构与接口契约不符，请检查必填字段、类型和范围。')
                return
              }
              onChange(parsed)
              set(undefined)
              setError('')
            } catch {
              setError('无法读取 JSON，请检查逗号和引号。')
            }
          }}
          disabled={text === undefined}
        >
          应用配置
        </button>
        {text !== undefined && (
          <button
            type="button"
            onClick={() => {
              set(undefined)
              setError('')
            }}
          >
            放弃未应用的修改
          </button>
        )}
      </div>
    </details>
  )
}

/** 展示步骤及可回访的阶段，锁定未具备条件的下游。 */
export function Steps({
  steps,
  index,
  max,
  onChange,
}: {
  steps: string[]
  index: number
  max: number
  onChange: (i: number) => void
}) {
  return (
    <nav
      aria-label="任务步骤"
      className={steps.length === 5 ? 'steps spark-steps' : steps.length > 4 ? 'steps steps-many' : 'steps'}
    >
      {steps.map((step, i) => (
        <button
          key={step}
          disabled={i > max}
          aria-current={i === index ? 'step' : undefined}
          onClick={() => onChange(i)}
        >
          <span>{i < index ? <Check size={15} /> : i + 1}</span>
          {step}
          {i < steps.length - 1 && <ChevronRight size={15} />}
        </button>
      ))}
    </nav>
  )
}
