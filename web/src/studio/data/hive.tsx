import { Choice } from '../../shared/Choice'
import { useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowRight,
  Check,
  ChevronRight,
  Cpu,
  Database,
  Eye,
  Layers,
  LoaderCircle,
  Monitor,
  Plus,
  RefreshCw,
  Search,
  Server,
  Settings,
  Table2,
  Trash2,
} from 'lucide-react'
import { Button, Field, IconButton, useResource, type StudioProps } from '../ui'
import { DataTable, usePreview } from './common'
import type {
  HiveAccess,
  HiveInput,
  HiveList,
  HiveTable,
  HiveSample,
  HivePartition,
  HiveProjection,
  Snapshot,
} from './types'
import './hive.css'

type Props = Pick<StudioProps, 'api' | 'go'> & {
  current?: Snapshot
  busy: boolean
  lock: (locked: boolean) => void
  onDone: (snap: Snapshot) => void
}
const maxTables = 8,
  maxColumns = 64
const partitionText = (p: HivePartition) =>
  Object.entries(p)
    .map(([k, v]) => k + '=' + v)
    .join(' / ') || '未分区'
const aliasOK = (s: string) => /^[a-zA-Z_][a-zA-Z0-9_]{0,63}$/.test(s) && s.toLowerCase() !== '__rr_id'
const sameColumns = (a: string[], b: string[]) =>
  Array.isArray(a) && a.length === b.length && a.every((v, i) => v === b[i])
function samePartition(a: HivePartition, b: HivePartition) {
  return (
    Object.keys(a ?? {}).length === Object.keys(b).length && Object.entries(b).every(([k, v]) => a?.[k] === v)
  )
}

// The gateway returns a single HIVE status for both the physical-read
// budget and the projected data budget. Only the latter depends on columns.
function rangeKey({ database, table, partition }: HiveProjection) {
  return JSON.stringify([
    database,
    table,
    Object.keys(partition)
      .sort()
      .map((k) => [k, partition[k]]),
  ])
}
function projectionKey(input: HiveProjection) {
  return JSON.stringify([rangeKey(input), input.columns])
}
function overLimit(message: string) {
  if (message.startsWith('所选表或分区超过 64 MiB 或 2048 个文件')) return 'range'
  if (message.startsWith('超过行列或大小上限')) return 'projection'
}
function Loading({ children }: { children: string }) {
  const [seconds, elapsed] = useState(0)
  useEffect(() => {
    const start = performance.now()
    const timer = setInterval(() => elapsed(Math.floor((performance.now() - start) / 1000)), 1000)
    return () => clearInterval(timer)
  }, [])
  return (
    <div className="hc-loading">
      <LoaderCircle size={15} className="spin" aria-hidden />
      <small role="status">
        {children}
        {seconds >= 30 && <span>仍在等待集群响应，请保持页面打开。</span>}
      </small>
      <small role="timer" aria-label="已等待">
        {String(Math.floor(seconds / 60)).padStart(2, '0')}:{String(seconds % 60).padStart(2, '0')}
      </small>
    </div>
  )
}
function Failure({ msg, retry }: { msg: string; retry?: () => void }) {
  return (
    <div className="row ds-error" role="alert">
      {msg}
      {retry && (
        <Button onClick={retry}>
          <RefreshCw />
          重试
        </Button>
      )}
    </div>
  )
}

function HivePath({ access, go, busy }: { access?: HiveAccess; go: Props['go']; busy: boolean }) {
  const steps = [
    [Monitor, '本机', 'ReadyRec'],
    [Server, 'SSH 提交服务器', access?.cluster || '待配置'],
    [Cpu, 'Spark / YARN', access?.queue ? access.queue + ' 队列' : '待核对队列'],
    [Database, 'Hive 数据源', access?.enabled ? '按授权读取' : '待核对权限'],
  ] as const
  return (
    <div className="hc-path">
      <ol aria-label="Hive 访问路径">
        {steps.map(([Icon, label, detail]) => (
          <li key={label}>
            <Icon size={17} aria-hidden />
            <div>
              <b>{label}</b>
              <small title={detail}>{detail}</small>
            </div>
          </li>
        ))}
      </ol>
      <Button disabled={busy} onClick={() => go('settings')}>
        <Settings />
        计算与设置
      </Button>
    </div>
  )
}

function Picker({
  label,
  list,
  value,
  choose,
  search,
  term,
  only = false,
}: {
  label: string
  list: ReturnType<typeof usePreview<HiveList>>
  value: string
  choose: (v: string) => void
  search: (s: string) => void
  term: string
  only?: boolean
}) {
  const [text, edit] = useState(term)
  const waiting = !list.data && !list.error
  const submit = () => {
    if (!waiting) search(text.trim())
  }
  return (
    <div className="stack hc-picker">
      <div className="row hc-label">
        <b>{label}</b>
        {list.data && <small>{only ? '已自动选择' : (list.data.items?.length ?? 0) + ' 项'}</small>}
      </div>
      <Choice
        aria-label={label}
        value={value}
        title={value || undefined}
        disabled={only || !list.data?.items?.length}
        onValueChange={choose}
      >
        <option value="">
          {waiting ? '正在读取…' : list.data?.items?.length ? '请选择' + label : '无可用' + label}
        </option>
        {list.data?.items?.map((n) => (
          <option key={n} value={n}>
            {n}
          </option>
        ))}
      </Choice>
      {!only && (
        <div className="row">
          <input
            type="search"
            aria-label={'检索' + label}
            maxLength={128}
            placeholder={'检索' + label}
            value={text}
            onChange={(e) => edit(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                e.preventDefault()
                submit()
              }
            }}
          />
          <IconButton label={'搜索' + label} disabled={waiting} onClick={submit}>
            <Search />
          </IconButton>
        </div>
      )}
      {waiting ? (
        <Loading>{'正在读取' + label + '列表'}</Loading>
      ) : list.error ? (
        <Failure msg={list.error} retry={list.refresh} />
      ) : (
        (term || list.data?.truncated) && (
          <small>
            {term ? '检索「' + term + '」' : ''}
            {list.data?.truncated ? ' 仅显示部分结果，请缩小检索范围。' : ''}
          </small>
        )
      )}
    </div>
  )
}

function Projection({
  api,
  lock,
  database,
  table,
  schema,
  inputs,
  append,
  limitFor,
  report,
}: {
  api: StudioProps['api']
  lock: Props['lock']
  database: string
  table: string
  schema: HiveTable
  inputs: HiveInput[]
  append: (v: HiveInput) => void
  limitFor: (input: HiveProjection) => string | undefined
  report: (input: HiveProjection, message: string) => void
}) {
  const [partitionIndex, pick] = useState('')
  const [partitionFilter, filterParts] = useState('')
  const [alias, rename] = useState(aliasOK(table) ? table : '')
  const [names, project] = useState<string[]>([])
  const [text, filter] = useState('')
  const [sample, setSample] = useState<HiveSample>()
  const [error, fail] = useState('')
  const [reading, wait] = useState(false)
  const columns = schema.columns ?? []
  const parts = schema.partitions ?? []
  const partOptions = parts
    .map((value, index) => ({ index, text: partitionText(value) }))
    .filter((p) => p.text.toLowerCase().includes(partitionFilter.trim().toLowerCase()))
  const keys = columns.filter((c) => c.partition)
  const partition = keys.length ? (partitionIndex ? parts[Number(partitionIndex)] : undefined) : {}
  const visible = columns.filter((c) => c.name.toLowerCase().includes(text.trim().toLowerCase()))
  const eligible = visible.filter((c) => c.selectable)
  const allSelected = eligible.length > 0 && eligible.every((c) => names.includes(c.name))
  const selected = columns.filter((c) => names.includes(c.name)).map((c) => c.name)
  const selectionOK =
    partition &&
    Object.keys(partition).length === keys.length &&
    keys.every((c) => Object.hasOwn(partition, c.name)) &&
    selected.length > 0 &&
    selected.length <= maxColumns
  const blocked = !aliasOK(alias)
    ? '请输入不超过 64 位的字母、数字、下划线别名，以字母或下划线开头。'
    : inputs.some((i) => i.name.toLowerCase() === alias.toLowerCase())
      ? '此别名已在清单中，请更换。'
      : inputs.length >= maxTables
        ? '每份快照最多选择 8 张表。'
        : ''
  function invalidate() {
    fail('')
    setSample(undefined)
  }
  function select(next: string[]) {
    invalidate()
    project(next)
  }
  function toggleAll() {
    const set = new Set(names)
    eligible.forEach((c) => {
      if (allSelected) set.delete(c.name)
      else set.add(c.name)
    })
    if (set.size > maxColumns) {
      fail('每张表最多选择 64 列，请先缩小字段筛选范围。')
      return
    }
    select([...set])
  }
  const input = { database, table, columns: selected, partition: partition ?? {} }
  const limit = partition && limitFor(input)
  const next = !partition
    ? '请选择完整分区，再勾选要读取的字段。'
    : !selected.length
      ? '请至少选择一个字段，再预览样例或加入清单。'
      : !sample
        ? '建议先预览样例，核对字段后再加入清单。'
        : ''
  async function preview() {
    if (!selectionOK || reading) return
    invalidate()
    wait(true)
    lock(true)
    try {
      const data = await api<HiveSample>('/hive/preview', input)
      if (
        !sameColumns(data.columns, selected) ||
        !Array.isArray(data.rows) ||
        data.rows.length > 50 ||
        !Number.isSafeInteger(data.bytes) ||
        data.bytes < 0 ||
        data.rows.some(
          (r) => !Array.isArray(r) || r.length !== selected.length || r.some((v) => typeof v !== 'string'),
        )
      )
        throw Error('返回的样例与当前字段不匹配，请重新读取。')
      report(input, '')
      setSample(data)
    } catch (e) {
      const message = (e as Error).message
      if (overLimit(message)) report(input, message)
      else fail(message)
    } finally {
      wait(false)
      lock(false)
    }
  }
  return (
    <div className="stack hc-projection">
      <div className="ds-form-grid hc-binding">
        <Field label="本机表别名">
          <input
            maxLength={64}
            value={alias}
            placeholder="如 events"
            onChange={(e) => rename(e.target.value)}
          />
        </Field>
        {keys.length ? (
          <div className="stack hc-picker">
            {parts.length > 12 && (
              <input
                type="search"
                aria-label="筛选已列出的分区"
                placeholder="按分区键或值筛选"
                value={partitionFilter}
                onChange={(e) => {
                  filterParts(e.target.value)
                  pick('')
                  invalidate()
                }}
              />
            )}
            <Field label="读取分区">
              <Choice
                disabled={!partOptions.length}
                value={partitionIndex}
                onValueChange={(choice) => {
                  pick(choice)
                  invalidate()
                }}
              >
                <option value="">{partOptions.length ? '请选择完整分区' : '无匹配分区'}</option>
                {partOptions.map((part) => (
                  <option key={part.index} value={part.index}>
                    {part.text}
                  </option>
                ))}
              </Choice>
            </Field>
          </div>
        ) : (
          <div className="hc-nopart">
            <small>读取范围</small>
            <span>未分区表</span>
          </div>
        )}
      </div>
      {keys.length > 0 && partition && <small className="hc-partition">{partitionText(partition)}</small>}
      {keys.length > 0 && !parts.length && <Failure msg="没有获准读取的完整分区，请选择其他表。" />}
      {schema.truncated && <small>目录结果已截断，仅能选择当前列出的授权分区。</small>}
      <div className="row hc-field-tools">
        <b>
          选择字段{' '}
          <small>
            {selected.length} / {maxColumns}
          </small>
        </b>
        <span className="spacer" />
        <input
          type="search"
          aria-label="筛选字段"
          placeholder="筛选字段"
          value={text}
          onChange={(e) => filter(e.target.value)}
        />
        <Button disabled={!eligible.length} onClick={toggleAll}>
          {allSelected ? '取消全选' : '全选可用字段'}
        </Button>
      </div>
      <div className="hc-fields" role="group" aria-label="Hive 投影字段">
        {visible.map((c) => (
          <label key={c.name} title={c.name + ' · ' + c.type}>
            <input
              type="checkbox"
              aria-label={c.name}
              checked={names.includes(c.name)}
              disabled={!c.selectable || (!names.includes(c.name) && selected.length >= maxColumns)}
              onChange={(e) =>
                select(e.target.checked ? [...names, c.name] : names.filter((n) => n !== c.name))
              }
            />
            <span>{c.name}</span>
            <small>
              {c.type}
              {c.partition ? ' · 分区' : ''}
              {!c.selectable ? ' · 不可选' : ''}
            </small>
          </label>
        ))}
        {!visible.length && <small className="pad">没有匹配的字段。</small>}
      </div>
      {error && <Failure msg={error} />}
      {limit ? (
        <Failure msg={limit} />
      ) : blocked ? (
        <small className="ds-error">{blocked}</small>
      ) : (
        !reading &&
        next && (
          <small role="status" className="hc-next" key={next}>
            <ChevronRight size={14} />
            {next}
          </small>
        )
      )}
      <div className="row">
        <Button disabled={!selectionOK} busy={reading} onClick={preview}>
          <Eye />
          预览样例
        </Button>
        <span className="spacer" />
        <Button
          primary
          disabled={!selectionOK || !!blocked || !!limit}
          onClick={() => append({ ...input, name: alias })}
        >
          <Plus />
          加入清单
        </Button>
      </div>
      {reading && <Loading>正在核对读取范围并获取样例</Loading>}
      {sample && (
        <>
          <small role="status">
            抽查 {sample.rows.length} 行 · {sample.bytes.toLocaleString()} B
            {sample.truncated ? ' · 仅展示部分数据' : ''}
          </small>
          <div className="hc-preview" role="region" tabIndex={0} aria-label="Hive 样例">
            <DataTable columns={sample.columns} rows={sample.rows} />
          </div>
        </>
      )}
    </div>
  )
}

function validImport(s: Snapshot, parent: string, tables: HiveInput[]) {
  return (
    !!s?.id &&
    s.parent_id === parent &&
    s.base === tables[0].name &&
    Array.isArray(s.tables) &&
    s.tables.length === tables.length &&
    s.tables.reduce((sum, t) => sum + t.rows * (t.columns?.length ?? 0), 0) <= 1800000 &&
    tables.every((v) => {
      const t = s.tables.find((t) => t.name === v.name)
      return (
        t?.source === 'hive' &&
        t.hive?.database === v.database &&
        t.hive.table === v.table &&
        samePartition(t.hive.partition, v.partition) &&
        sameColumns(t.columns, v.columns) &&
        !!t.hive.digest &&
        Number.isSafeInteger(t.rows) &&
        t.rows > 0 &&
        t.rows <= 100000
      )
    })
  )
}

function Browser({ access, api, lock, busy, current, onDone }: Props & { access: HiveAccess }) {
  const [chosen, chooseDB] = useState('')
  const [table, chooseTable] = useState('')
  const [dbFind, searchDB] = useState('')
  const [tableFind, searchTable] = useState('')
  const [inputs, stage] = useState<HiveInput[]>([])
  const [review, confirm] = useState(false)
  const [error, fail] = useState('')
  const [importing, wait] = useState(false)
  const [limits, setLimits] = useState(new Map<string, string>())
  const manifest = useRef<HTMLElement>(null)
  const databases = usePreview<HiveList>(
    api,
    '/hive/catalog',
    useMemo(() => (dbFind ? { search: dbFind } : {}), [dbFind]),
  )
  const single =
    !dbFind && databases.data?.truncated === false && databases.data.items?.length === 1
      ? databases.data.items[0]
      : undefined
  const db = single ?? chosen
  const tables = usePreview<HiveList>(
    api,
    '/hive/catalog',
    useMemo(
      () => (db ? { database: db, ...(tableFind ? { search: tableFind } : {}) } : undefined),
      [db, tableFind],
    ),
  )
  const schema = usePreview<HiveTable>(
    api,
    '/hive/catalog',
    useMemo(() => (db && table ? { database: db, table } : undefined), [db, table]),
  )
  const prior = current?.tables.filter((t) => t.source === 'hive' && t.hive) ?? []
  const limitFor = (input: HiveProjection) => limits.get(rangeKey(input)) ?? limits.get(projectionKey(input))
  const oversized = inputs.some((input) => !!limitFor(input))
  function report(input: HiveProjection, message: string) {
    setLimits((previous) => {
      const next = new Map(previous)
      if (!message) {
        next.delete(rangeKey(input))
        next.delete(projectionKey(input))
      } else if (overLimit(message) === 'range') {
        next.set(rangeKey(input), message + '。请选择更小的完整分区或其他表，减少字段无法缩小物理范围。')
      } else {
        next.set(projectionKey(input), message + '。请更改字段或分区后重新预览。')
      }
      return next
    })
  }
  function changeDB(s: string) {
    schema.refresh()
    tables.refresh()
    chooseDB(s)
    searchTable('')
    chooseTable('')
  }
  function change(inputs: HiveInput[]) {
    stage(inputs)
    fail('')
  }
  async function submit() {
    if (!review || !inputs.length || busy || error || oversized) return
    wait(true)
    lock(true)
    fail('')
    try {
      const parent_id = current?.id ?? ''
      const result = await api<Snapshot>('/hive/import', { parent_id, tables: inputs })
      if (!validImport(result, parent_id, inputs)) throw Error('返回的快照与清单不一致，请先核对快照历史。')
      if (manifest.current) onDone(result)
    } catch (e) {
      fail((e as Error).message)
    } finally {
      wait(false)
      lock(false)
    }
  }
  const list = (
    <div className="hc-list" role="list" aria-label="待导入的表">
      {inputs.map((v, i) => (
        <div className="hc-item" key={v.name} role="listitem">
          <div className="row hc-alias">
            <Table2 size={15} />
            <strong>{v.name}</strong>
            {i === 0 && <small>主表</small>}
            {!review && (
              <IconButton label={'移除 ' + v.name} onClick={() => change(inputs.filter((x) => x !== v))}>
                <Trash2 />
              </IconButton>
            )}
          </div>
          <small>
            {v.database}.{v.table}
          </small>
          <small>{partitionText(v.partition)}</small>
          {limitFor(v) && <small className="ds-error">超过读取上限，请移除此项或重新预览。</small>}
          <div className="hc-item-actions">
            <details open={review}>
              <summary>{v.columns.length} 个字段</summary>
              <div>
                {v.columns.map((c) => (
                  <span key={c}>{c}</span>
                ))}
              </div>
            </details>
            {!review && i > 0 && (
              <Button
                aria-label={'将 ' + v.name + ' 设为主表'}
                onClick={() => change([v, ...inputs.filter((x) => x !== v)])}
              >
                设为主表
              </Button>
            )}
          </div>
        </div>
      ))}
    </div>
  )
  return (
    <div className="stack hc-body">
      <fieldset className="hc-input" disabled={busy}>
        <div className="hc-layout">
          <section className="stack hc-source" aria-label={review ? '待确认数据表' : 'Hive 来源'}>
            <b className="hc-heading">{review ? '确认表与字段' : '选择表与分区'}</b>
            {review ? (
              <>
                <small>以下表将一次性导入。第一张表作为主表，导入后可在画布中添加关联。</small>
                {list}
              </>
            ) : (
              <>
                <small className="hc-range">
                  每张表或完整分区的物理大小上限为 <b>64 MiB</b>，最多 <b>2048 个文件</b>
                  。减少字段不会降低物理读取量。
                </small>
                <div className="ds-form-grid hc-catalog" data-single={!!single}>
                  <Picker
                    label="授权数据库"
                    only={!!single}
                    term={dbFind}
                    list={databases}
                    value={db}
                    choose={changeDB}
                    search={(s) => {
                      changeDB('')
                      searchDB(s)
                      if (s === dbFind) databases.refresh()
                    }}
                  />
                  {db && (
                    <Picker
                      key={db}
                      label="数据表"
                      term={tableFind}
                      list={tables}
                      value={table}
                      choose={(s) => {
                        schema.refresh()
                        chooseTable(s)
                      }}
                      search={(s) => {
                        chooseTable('')
                        searchTable(s)
                        if (s === tableFind) tables.refresh()
                      }}
                    />
                  )}
                </div>
                {table &&
                  (schema.error ? (
                    <Failure msg={schema.error} retry={schema.refresh} />
                  ) : schema.data ? (
                    <Projection
                      key={db + '.' + table}
                      schema={schema.data}
                      database={db}
                      table={table}
                      api={api}
                      lock={lock}
                      inputs={inputs}
                      report={report}
                      limitFor={limitFor}
                      append={(v) => {
                        change([...inputs, v])
                        chooseTable('')
                      }}
                    />
                  ) : (
                    <Loading>正在核对字段和授权分区…</Loading>
                  ))}

                {!table && db && !!tables.data?.items?.length && (
                  <small className="hc-next">
                    <ChevronRight size={14} />
                    {inputs.length ? '继续添加数据表，或核对已选清单。' : '先选择数据表，再指定分区和字段。'}
                  </small>
                )}
              </>
            )}
          </section>
          <aside className="stack hc-manifest" aria-label="导入清单" ref={manifest}>
            <div className="row hc-heading">
              <Layers size={16} />
              <b>{review ? '核对导入' : '导入清单'}</b>
              <span className="spacer" />
              <small>
                {inputs.length} / {maxTables} 张表
              </small>
            </div>
            {!review && !inputs.length && (
              <>
                <small>加入清单后可核对分区和字段。首张表默认为主表，导入前可以调整。</small>
                {prior.length > 0 && (
                  <Button
                    onClick={() =>
                      change(
                        prior.map((t) => ({
                          name: t.name,
                          database: t.hive!.database,
                          table: t.hive!.table,
                          partition: t.hive!.partition ?? {},
                          columns: t.columns,
                        })),
                      )
                    }
                  >
                    沿用当前 Hive 清单
                  </Button>
                )}
              </>
            )}
            {!review && !!inputs.length && list}
            {review && (
              <div className="hc-facts">
                <span>
                  主表 <b>{inputs[0].name}</b>
                </span>
                <span>
                  已选字段 <b>{inputs.reduce((n, v) => n + v.columns.length, 0)} 列</b>
                </span>
              </div>
            )}
            <div className="hc-budget">
              <b>本机导入上限</b>
              <small>
                每表 {access.max_rows.toLocaleString()} 行、64 列，每格 4096 字节。全部表合计 180 万个单元格、
                {+(access.max_bytes / 1048576).toFixed(2)} MiB。
              </small>
            </div>
            {review && (
              <small>
                集群将冻结所选数据，并将副本保存到本机项目目录。
                {current && '新快照独立保存，已有快照保持不变。'}
              </small>
            )}
            {error && <Failure msg={error + ' 请核对快照历史或返回修改清单。'} />}
            {importing && <Loading>正在读取并校验数据，可能需要几分钟</Loading>}
            {review ? (
              <>
                <Button primary busy={importing} disabled={!!error || oversized} onClick={submit}>
                  <Check /> 确认导入并关联
                </Button>
                <Button
                  onClick={() => {
                    confirm(false)
                    fail('')
                  }}
                >
                  返回修改
                </Button>
              </>
            ) : (
              <Button primary disabled={!inputs.length || oversized} onClick={() => confirm(true)}>
                核对清单 <ArrowRight />
              </Button>
            )}
          </aside>
        </div>
      </fieldset>
    </div>
  )
}

export function HiveConnect(props: Props) {
  const access = useResource<HiveAccess>(props.api, '/hive')
  return (
    <div className="stack hc">
      {!access.loading && <HivePath access={access.data} go={props.go} busy={props.busy} />}
      {access.loading ? (
        <Loading>正在读取集群设置…</Loading>
      ) : access.error ? (
        <Failure msg={access.error} retry={access.refresh} />
      ) : !access.data?.enabled ? (
        <div className="stack">
          <div className="row">
            <Database size={15} />
            <b>Hive 目录未连接</b>
          </div>
          <p>{access.data?.reason || '请在受信提交端登记 Hive 读取权限。'}</p>
          <div>
            <Button onClick={access.refresh}>
              <RefreshCw />
              重新连接
            </Button>
          </div>
          <div className="row">
            <small>已有特征版本或公开样例？</small>
            <span className="spacer" />
            <Button disabled={props.busy} onClick={() => props.go('spark', 'graph')}>
              打开 Spark 工作区
              <ArrowRight />
            </Button>
          </div>
        </div>
      ) : (
        <Browser {...props} access={access.data} />
      )}
    </div>
  )
}
