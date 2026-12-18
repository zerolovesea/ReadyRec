import { Choice } from '../../shared/Choice'
import { useState } from 'react'
import { Copy, Database, ShieldCheck } from 'lucide-react'
import { Button, Field, type StudioProps } from '../ui'
import { quantity, time, type Job, type Change, type Target } from './model'

export type Destination = Required<Pick<Change, 'sink' | 'date' | 'format' | 'scene'>>
const source = ['subject', 'item', 'rank', 'score', 'reason', 'model_id', 'build_id', 'generation']
const identifier = (v: unknown) => typeof v === 'string' && /^[a-zA-Z_][a-zA-Z0-9_]*$/.test(v)
export function validTarget(t?: Target): t is Target {
  return (
    !!t &&
    (t.sink === 'user' || t.sink === 'detail') &&
    identifier(t.database) &&
    identifier(t.table) &&
    Array.isArray(t.columns) &&
    t.columns.length === 8 &&
    t.columns.every(identifier) &&
    Array.isArray(t.partitions) &&
    t.partitions.length === 3 &&
    t.partitions.every(identifier) &&
    new Set([...t.columns, ...t.partitions]).size === 11
  )
}
function validRows(rows: string[][] | undefined, count: number, width: number): rows is string[][] {
  return (
    Number.isSafeInteger(count) &&
    count > 0 &&
    Array.isArray(rows) &&
    rows.length === Math.min(10, count) &&
    rows.every(
      (row) =>
        Array.isArray(row) && row.length === width && row.every((v) => typeof v === 'string') && !!row[0],
    )
  )
}
export function hasPreview(job: Job) {
  return validRows(job.preview, job.metrics?.result_rows, 5)
}
// Bind what we show and copy to the selected table, partition and actual prediction sample.
export function verifiedReceipt(job: Job) {
  const r = job.receipt
  const t = job.targets?.find((t) => t?.sink === r?.sink)
  if (
    !r ||
    !validTarget(t) ||
    !identifier(r.delivery_id) ||
    !(Date.parse(r.verified_at) > 0) ||
    typeof r.date !== 'string' ||
    !/^\d{4}-\d{2}-\d{2}$/.test(r.date) ||
    !Number.isFinite(Date.parse(r.date)) ||
    new Date(r.date).toISOString().slice(0, 10) !== r.date ||
    typeof r.scene !== 'string' ||
    !/^[a-z][a-z0-9_]{0,31}$/.test(r.scene) ||
    !['yyyyMMdd', 'yyyy-MM-dd'].includes(r.format) ||
    !job.metrics ||
    !job.generation ||
    !Number.isSafeInteger(r.row_count) ||
    r.row_count !== job.metrics.result_rows ||
    !Number.isSafeInteger(r.subjects) ||
    r.subjects < 1 ||
    r.subjects > r.row_count ||
    r.subjects !== job.metrics.subjects - job.metrics.empty ||
    !validRows(job.preview, r.row_count, 5) ||
    !validRows(r.rows, r.row_count, 8)
  )
    return false
  const preview = job.preview
  if (
    !r.rows.every(
      (row, i) =>
        preview[i].every((v, j) => row[j] === v) &&
        !!row[5] &&
        !!row[6] &&
        row[5] === r.rows[0][5] &&
        row[6] === r.rows[0][6] &&
        row[7] === String(job.generation),
    )
  )
    return false
  const quoted = (s: string) => '`' + s + '`'
  const values = [r.format === 'yyyyMMdd' ? r.date.replaceAll('-', '') : r.date, r.scene, r.delivery_id]
  const where = t.partitions.map((p, i) => quoted(p) + "='" + values[i] + "'").join(' AND ')
  return (
    r.sql ===
    'SELECT ' +
      t.columns.map(quoted).join(', ') +
      ' FROM ' +
      quoted(t.database) +
      '.' +
      quoted(t.table) +
      ' WHERE ' +
      where +
      ' ORDER BY ' +
      quoted(t.columns[0]) +
      ', ' +
      quoted(t.columns[2]) +
      ' LIMIT 10'
  )
}
export function region(t: Target, d: Destination, delivery?: string) {
  return [d.format === 'yyyyMMdd' ? d.date.replaceAll('-', '') : d.date, d.scene, delivery || '提交时生成']
    .map((v, i) => t.partitions[i] + '=' + v)
    .join(' / ')
}
export function Table({ headers, rows }: { headers: string[]; rows?: string[][] }) {
  return rows?.length ? (
    <div className="sg-table" tabIndex={0} role="region" aria-label="抽查结果">
      <table>
        <thead>
          <tr>
            {headers.map((k) => (
              <th key={k}>{k}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.slice(0, 10).map((row, i) => (
            <tr key={i}>
              {row.map((v, j) => (
                <td key={j}>{v === '' ? '—' : v}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  ) : (
    <small>此阶段暂无可查看的行。</small>
  )
}
export function HiveFields({
  hive = false,
  targets,
  propose,
  busy,
}: {
  hive?: boolean
  targets: Target[]
  propose: (d: Destination) => void
  busy: boolean
}) {
  const [sink, select] = useState<Target['sink']>()
  const [date, pick] = useState(() => {
    if (!hive) return '1998-04-23'
    const now = new Date()
    return new Date(now.getTime() - now.getTimezoneOffset() * 60000).toISOString().slice(0, 10)
  })
  const [scene, edit] = useState('home')
  const [format, change] = useState<Destination['format']>('yyyy-MM-dd')
  if (
    !targets.length ||
    !targets.every(validTarget) ||
    new Set(targets.map((t) => t.sink)).size !== targets.length
  )
    return <p role="alert">未收到完整的 Hive 目标，暂不可交付。</p>
  const target = sink ? targets.find((t) => t.sink === sink) : targets[0]
  const dbs = Array.from(new Set(targets.map((t) => t.database)))
  if (!validTarget(target)) return <p role="alert">未收到完整的 Hive 目标，暂不可交付。</p>
  const d: Destination = { date, scene, format, sink: target.sink }
  return (
    <form
      className="stack"
      onSubmit={(e) => {
        e.preventDefault()
        if (!busy) propose(d)
      }}
    >
      <div className="row">
        <Database size={16} />
        <b>Hive 交付配置</b>
      </div>
      <div className="sg-pair">
        <Field label="数据库">
          <Choice
            value={target.database}
            onValueChange={(choice) => select(targets.find((t) => t.database === choice)?.sink)}
          >
            {dbs.map((db) => (
              <option key={db}>{db}</option>
            ))}
          </Choice>
        </Field>
        <Field label="目标表">
          <Choice value={target.sink} onValueChange={(choice) => select(choice as Target['sink'])}>
            {targets
              .filter((t) => t.database === target.database)
              .map((t) => (
                <option key={t.sink} value={t.sink}>
                  {t.sink === 'user' ? '用户推荐' : '明细'} · {t.table}
                </option>
              ))}
          </Choice>
        </Field>
      </div>
      <small>每个任务使用独立表名，字段映射随授权目标切换。提交前请核对全部列名和分区。</small>
      <Mapping target={target} />
      <div className="sg-three">
        <Field label="业务日期">
          <input required type="date" value={date} onChange={(e) => pick(e.target.value)} />
        </Field>
        <Field label="日期格式">
          <Choice value={format} onValueChange={(choice) => change(choice as Destination['format'])}>
            <option>yyyy-MM-dd</option>
            <option>yyyyMMdd</option>
          </Choice>
        </Field>
        <Field label="场景">
          <input
            value={scene}
            required
            maxLength={32}
            pattern="[a-z][a-z0-9_]{0,31}"
            title="小写字母开头，只允许小写字母、数字和下划线"
            onChange={(e) => edit(e.target.value)}
          />
        </Field>
      </div>
      <small>
        {hive ? '默认使用本机今日日期。' : '公开 MovieLens 回放默认使用 1998-04-23。'}请按实际业务日修改。
      </small>
      <code>{region(target, d)}</code>
      <div className="row">
        <span className="spacer" />
        <Button primary disabled={busy} type="submit">
          核对落表配置
        </Button>
      </div>
    </form>
  )
}
export function Mapping({ target }: { target: Target }) {
  return (
    <div className="sg-mapping">
      {source.map((key, i) => (
        <div key={key}>
          <span>{key}</span>
          <span aria-hidden>→</span>
          <b>{target.columns[i]}</b>
        </div>
      ))}
    </div>
  )
}
export function Receipt({ job, notice }: { job: Job; notice: StudioProps['notice'] }) {
  const r = job.receipt
  const target = job.targets?.find((t) => t?.sink === r?.sink)
  if (!r || !validTarget(target) || !verifiedReceipt(job))
    return <p role="alert">Hive 回执缺失或与推理结果不一致。请执行 SQL 回查，核对分区和抽样结果。</p>
  async function copy(sql: string) {
    try {
      await navigator.clipboard.writeText(sql)
      notice('已复制核验 SQL')
    } catch {
      notice('请直接选中下方 SQL 复制')
    }
  }
  return (
    <div className="stack">
      <div className="row">
        <ShieldCheck size={16} />
        <strong>Hive 回查记录</strong>
        <span className="spacer" />
        <small>{time(r.verified_at)}</small>
      </div>
      <code>
        {target.database}.{target.table}
      </code>
      <code>{region(target, r, r.delivery_id)}</code>
      <div>
        主体数 {quantity(r.subjects)} · 明细 {quantity(r.row_count)} 行 · 交付号 {r.delivery_id}
      </div>
      <div className="row">
        <strong>核验 SQL</strong>
        <span className="spacer" />
        <Button onClick={() => void copy(r.sql)}>
          <Copy />
          复制 SQL
        </Button>
      </div>
      <pre>{r.sql}</pre>
      <strong>分区抽查 · 最多 10 行</strong>
      <Table headers={target.columns} rows={r.rows} />
    </div>
  )
}
