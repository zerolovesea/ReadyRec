import { MarkGroup, markFor } from '../SourceMark'
import { useRef, useState } from 'react'
import { ArrowRight } from 'lucide-react'
import { Button, Field, type API } from '../ui'
import type { UpdatePlan } from './types'

export function CloudImport({
  api,
  kind,
  parent,
  independent,
  onPlan,
  busy,
  lock,
}: {
  api: API
  kind: string
  parent: string
  independent?: boolean
  busy: boolean
  lock: (v: boolean) => void
  onPlan: (p: UpdatePlan) => void
}) {
  return <CloudForm key={kind} {...{ api, kind, parent, independent, onPlan, busy, lock }} />
}

function CloudForm({
  api,
  kind,
  parent,
  independent,
  onPlan,
  busy,
  lock,
}: Parameters<typeof CloudImport>[0]) {
  const storage = kind === 'object'
  const [error, fail] = useState('')
  const form = useRef<HTMLFieldSetElement>(null)
  const [remote, setRemote] = useState('')
  const [columns, setColumns] = useState('')
  const [table, setTable] = useState('')
  const [credential, authorize] = useState('')
  async function load() {
    if (busy) return
    lock(true)
    fail('')
    const body = new FormData()
    for (const [key, value] of Object.entries({
      kind,
      remote,
      columns,
      table,
      credential,
      parent_id: parent,
      ...(independent ? { independent: 'true' } : {}),
    }))
      body.set(key, value)
    try {
      const result = await api<UpdatePlan>('/cloud/plan', body)
      if (!form.current) return
      authorize('')
      onPlan(result)
    } catch (e) {
      fail((e as Error).message)
    } finally {
      lock(false)
    }
  }
  return (
    <fieldset ref={form} disabled={busy} className="stack ds-cloud">
      <h3 className="row">
        {!storage && markFor(kind)}
        {storage ? '从对象存储导入' : 'Google BigQuery'}
      </h3>
      {storage && <MarkGroup kind="object" labels />}
      <p className="muted">
        {storage
          ? '粘贴文件的临时下载链接。支持 CSV、TSV 和制表符分隔的 TXT。'
          : '按表名只读导入完整小表。可指定所需列，不执行查询作业。'}
      </p>
      {!storage && (
        <Field label="云端表名">
          <input
            value={remote}
            placeholder="project.dataset.table"
            autoComplete="off"
            onChange={(e) => setRemote(e.target.value)}
          />
        </Field>
      )}
      <Field
        label={storage ? '授权文件链接' : 'OAuth 访问令牌'}
        hint={
          storage
            ? '使用厂商原始 HTTPS 地址，不支持短链接或自定义域名。'
            : '需要表元数据和数据读取权限。请使用短期令牌。'
        }
      >
        <input
          type="password"
          autoComplete="off"
          spellCheck={false}
          placeholder={storage ? 'https://…' : '输入临时访问令牌'}
          value={credential}
          onChange={(e) => authorize(e.target.value)}
        />
      </Field>
      <Field label="导入后的表名">
        <input value={table} placeholder="如 user_events" onChange={(e) => setTable(e.target.value)} />
      </Field>
      {!storage && (
        <Field label="指定字段（可选）" hint="按源表顺序导入。只支持标量字段，留空读取全部列。">
          <input
            value={columns}
            placeholder="user_id, item_id, event_time"
            onChange={(e) => setColumns(e.target.value)}
          />
        </Field>
      )}
      <p className="muted">
        上限 10 MiB、10 万行、64 列。读取后将在本机暂存数据，确认后生成快照。链接和令牌仅用于本次读取。
      </p>
      {error && <p role="alert">{error}</p>}
      <div>
        <Button
          primary
          busy={busy}
          onClick={load}
          disabled={!credential.trim() || !table.trim() || (!storage && !remote.trim())}
        >
          读取并核对数据
          <ArrowRight />
        </Button>
      </div>
    </fieldset>
  )
}
