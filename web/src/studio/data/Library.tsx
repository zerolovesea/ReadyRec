import { useMemo, useRef, useState } from 'react'
import { databaseEngines } from './engines'
import { ArrowUp, ChevronDown, Database, FileSpreadsheet, Plus, Search, Table2, X } from 'lucide-react'
import { ActionLabel } from '../Motion'
import { markFor } from '../SourceMark'
import { Button, IconButton, type StudioProps } from '../ui'
import type { Snapshot, Table } from './types'
import './library.css'

const names: Record<string, string> = {
  ...Object.fromEntries(databaseEngines.map(([key, name]) => [key, name])),
  google: 'Google Cloud SQL',
  tencent: '腾讯云数据库',
  aliyun: '阿里云 RDS',
  s3: 'Amazon S3',
  gcs: 'Google Cloud Storage',
  oss: '阿里云 OSS',
  cos: '腾讯云 COS',
  warehouse: 'BigQuery',
  hive: 'Hive',
  file: '本地文件',
  excel: 'Excel',
  projection: '已登记数据库',
  movielens: 'MovieLens',
  personal_sql: '数据库',
}

type Entry = {
  snapshot: string
  version: number
  tables: Table[]
  source: string
  label: string
  title: string
  hive: boolean
  key: string
}

// Snapshots are immutable. A source may appear in many association revisions.
// Keep distinct contents and origins, and never split a sealed Hive batch.
export function sourceEntries(snapshots: Snapshot[]) {
  const result: Entry[] = []
  const seen = new Set<string>()
  snapshots.forEach((snapshot, i) => {
    const hive = snapshot.tables.some((t) => t.source === 'hive')
    const groups = hive ? [snapshot.tables] : snapshot.tables.map((t) => [t])
    for (const tables of groups) {
      const first = tables[0]
      const source = first.origin || (first.sheet ? 'excel' : first.source)
      const key = JSON.stringify(
        tables.map((t) => [
          t.name,
          t.source,
          t.origin,
          t.sheet,
          t.digest,
          t.grant?.grant_digest,
          t.grant?.batch_id,
          t.grant?.source_id,
          t.grant?.relation,
          t.hive?.database,
          t.hive?.table,
          t.hive?.partition,
          t.hive?.digest,
        ]),
      )
      if (seen.has(key)) continue
      seen.add(key)
      result.push({
        key,
        snapshot: snapshot.id,
        version: snapshots.length - i,
        tables,
        hive,
        source,
        label: names[source] ?? '项目数据',
        title: tables.length === 1 ? first.name : first.name + ' 等 ' + tables.length + ' 张表',
      })
    }
  })
  return result
}

function Logo({ entry }: { entry: Entry }) {
  return (
    <span className="sl-logo">
      {markFor(entry.source) ?? (entry.source === 'file' ? <FileSpreadsheet /> : <Database />)}
    </span>
  )
}

export function Library({
  snapshots,
  api,
  go,
  notice,
  refresh,
}: StudioProps & { snapshots: Snapshot[]; refresh: () => void }) {
  const root = useRef<HTMLDivElement>(null)
  const entries = useMemo(() => sourceEntries(snapshots), [snapshots])
  const [selection, select] = useState<string[]>([])
  const [filter, search] = useState('')
  const [expanded, expand] = useState('')
  const [busy, wait] = useState(false)
  const [error, fail] = useState('')
  const head = snapshots[0]
  const chosen = selection.map((k) => entries.find((e) => e.key === k)).filter((e): e is Entry => !!e)
  const visible = entries.filter((e) =>
    [e.label, e.title, ...e.tables.flatMap((t) => [t.name, ...t.columns])].some((x) =>
      x.toLowerCase().includes(filter.trim().toLowerCase()),
    ),
  )
  function change(keys: string[]) {
    fail('')
    select(keys)
  }
  function reason(entry: Entry) {
    if (!chosen.length || chosen.includes(entry)) return ''
    if (chosen[0].hive || entry.hive) return 'Hive 按原授权批次整组使用，请先清空已选来源。'
    if (chosen.length >= 12) return '每次最多选择 12 张表。'
    if (chosen.some((e) => e.tables[0].name.toLowerCase() === entry.tables[0].name.toLowerCase()))
      return '已选同名表，请先移除再切换版本。'
    return ''
  }
  async function compose() {
    if (!chosen.length || busy) return
    const tables = chosen.flatMap((e) => e.tables.map((t) => ({ snapshot_id: e.snapshot, name: t.name })))
    wait(true)
    fail('')
    try {
      const next = await api<Snapshot>('/snapshots/compose', { parent_id: head.id, tables })
      if (!root.current) return
      notice('已选用 ' + next.tables.length + ' 张表，主表为 ' + next.base)
      go('data', next.id)
    } catch (e) {
      fail((e as Error).message)
    } finally {
      wait(false)
    }
  }
  return (
    <div className="sl-scroll" ref={root}>
      <section className="sl">
        <header>
          <div>
            <h1>项目数据源</h1>
            <p>
              {head
                ? '选择已导入的表来建模。添加新来源会保留之前的数据和关联。'
                : '从本地文件、数据库或云服务接入数据，之后可以随时添加更多来源。'}
            </p>
          </div>
          <Button primary disabled={busy} onClick={() => go('data', 'connect')}>
            <Plus />
            添加数据源
          </Button>
        </header>
        {head && (
          <div className="sl-body">
            <section className="sl-entries">
              <div className="row">
                <h2>
                  已导入 <small>{entries.length}</small>
                </h2>
                <span className="spacer" />
                <label className="sl-search">
                  <Search size={15} />
                  <input
                    type="search"
                    aria-label="查找数据源"
                    placeholder="搜表、来源或字段"
                    value={filter}
                    onChange={(e) => search(e.target.value)}
                  />
                </label>
              </div>
              {visible.map((e) => {
                const first = e.tables[0]
                const selected = chosen.includes(e)
                const blocked = reason(e)
                return (
                  <article key={e.key} data-selected={selected}>
                    <div className="sl-entry">
                      <label>
                        <input
                          type="checkbox"
                          aria-label={'选用 ' + e.title + ' · v' + e.version}
                          checked={selected}
                          disabled={busy || !!blocked}
                          onChange={() =>
                            change(selected ? selection.filter((k) => k !== e.key) : [...selection, e.key])
                          }
                        />
                        <Logo entry={e} />
                        <span>
                          <b>{e.title}</b>
                          <small>
                            {e.label} · v{e.version}
                            {first.sheet ? ' · ' + first.sheet : ''}
                          </small>
                        </span>
                      </label>
                      <span>
                        {e.hive && e.tables.length > 1
                          ? '整批使用'
                          : first.rows.toLocaleString('zh-CN') + ' 行'}
                      </span>
                      <Button
                        aria-expanded={expanded === e.key}
                        onClick={() => expand(expanded === e.key ? '' : e.key)}
                      >
                        {e.tables.length === 1 ? first.columns.length + ' 列' : '字段'}
                        <ChevronDown />
                      </Button>
                    </div>
                    {blocked && <small className="sl-reason">{blocked}</small>}
                    {expanded === e.key && (
                      <div className="sl-columns">
                        {e.tables.map((t) => (
                          <div key={t.name}>
                            <b>{t.hive ? t.hive.database + '.' + t.hive.table : t.name}</b>
                            {t.hive && (
                              <small>
                                {Object.entries(t.hive.partition)
                                  .map(([k, v]) => k + '=' + v)
                                  .join(' · ')}
                              </small>
                            )}
                            <div>
                              {t.columns.map((name, i) => (
                                <span key={name}>
                                  {name} <small>{t.kinds[i]}</small>
                                </span>
                              ))}
                            </div>
                          </div>
                        ))}
                        <Button disabled={busy} onClick={() => go('data', e.snapshot)}>
                          查看所在快照 v{e.version}
                        </Button>
                      </div>
                    )}
                  </article>
                )
              })}
              {!visible.length && (
                <p>
                  没有匹配的表或字段。<Button onClick={() => search('')}>清除搜索</Button>
                </p>
              )}
            </section>
            <aside className="sl-compose">
              {chosen.length === 0 ? (
                <>
                  <small>当前建模输入 · v{snapshots.length}</small>
                  <h2>
                    <Table2 />
                    {head.base}
                  </h2>
                  <p>
                    {head.tables.length} 张表 · {head.joins.length} 组关联
                  </p>
                  <Button primary disabled={busy} onClick={() => go('data', head.id)}>
                    <ActionLabel>继续编辑关联</ActionLabel>
                  </Button>
                  <p>勾选左侧数据源可重新组合。只选一张表就能开始，选多张时可指定主表。</p>
                </>
              ) : (
                <>
                  <div className="row">
                    <h2>本次建模输入</h2>
                    <span className="spacer" />
                    <Button disabled={busy} onClick={() => change([])}>
                      清空
                    </Button>
                  </div>
                  <div className="sl-order">
                    {chosen.map((entry, i) => (
                      <div key={entry.key}>
                        <Logo entry={entry} />
                        <span>
                          {entry.title}
                          <small>
                            {i === 0 ? '主表' : '待关联'} · v{entry.version}
                          </small>
                        </span>
                        {i > 0 && (
                          <IconButton
                            label={'设 ' + entry.title + ' 为主表'}
                            disabled={busy}
                            onClick={() => change([entry.key, ...selection.filter((k) => k !== entry.key)])}
                          >
                            <ArrowUp />
                          </IconButton>
                        )}
                        <IconButton
                          label={'移除 ' + entry.title}
                          disabled={busy}
                          onClick={() => change(selection.filter((k) => k !== entry.key))}
                        >
                          <X />
                        </IconButton>
                      </div>
                    ))}
                  </div>
                  <p>
                    {chosen[0].hive
                      ? 'Hive 按授权批次整组使用，首表为主表。'
                      : '使用已导入的数据创建独立快照，原有关联和模型保持不变。'}
                  </p>
                  <Button primary busy={busy} onClick={compose}>
                    <ActionLabel>
                      {chosen.length === 1 && chosen[0].tables.length === 1 ? '使用这张表' : '配置表关联'}
                    </ActionLabel>
                  </Button>
                  {error && (
                    <div role="alert">
                      {error} <Button onClick={refresh}>刷新来源</Button>
                    </div>
                  )}
                </>
              )}
            </aside>
          </div>
        )}
        <section className="sl-connect">
          <h2>{head ? '接入其他来源' : '接入第一份数据'}</h2>
          <div>
            {[
              ['upload', '本地文件', 'CSV、Excel、TSV 或 TXT', 'excel'],
              ...databaseEngines.map(([key, name, hint]) => [key, name, hint, key]),
              ['cloud', '云托管', '谷歌云、阿里云、腾讯云', 'google'],
              ['warehouse', '云数仓', 'Google BigQuery', 'warehouse'],
              ['object', '对象存储', 'OSS、COS、GCS、S3', 's3'],
              ['hive', 'Hive 数仓', '经 SSH 提交服务器访问集群', 'hive'],
            ].map(([key, title, detail, mark]) => (
              <Button key={key} disabled={busy} onClick={() => go('data', key)}>
                {markFor(mark)}
                <span>
                  <b>{title}</b>
                  <small>{detail}</small>
                </span>
                <Plus />
              </Button>
            ))}
          </div>
        </section>
      </section>
    </div>
  )
}
