import { Choice } from '../../shared/Choice'
import { databaseEngines } from './engines'
import { useState } from 'react'
import {
  ArrowRight,
  Check,
  ChevronDown,
  ChevronRight,
  Database,
  Eye,
  FileUp,
  History,
  Link2,
  Plus,
  Redo2,
  Search,
  Trash2,
  Undo2,
} from 'lucide-react'
import { Button, Field, IconButton, Modal, Panel, type StudioProps, useResource } from '../ui'
import { TableMark } from '../SourceMark'
import { Library } from './Library'
import { prepareTask } from './preparation'
import { Connect } from './source'
import { Kind, RelationCanvas } from './canvas'
import { DataTable, StatTable, Tabs, usePreview } from './common'
import type { Flow, Join, Preview, Snapshot, Table } from './types'
import { useAutosave, useHistoryKeys, type Draft } from './draft'
import './data.css'
export { Features } from './features'

const sources = [
  'movies',
  'upload',
  'connect',
  'database',
  'hive',
  ...databaseEngines.map(([key]) => key),
  'cloud',
  'ssh',
  'warehouse',
  'object',
]
export function Data(input: StudioProps) {
  const props = prepareTask(input)
  const q = useResource<{ items: Snapshot[] }>(props.api, '/snapshots')
  const list = q.data?.items
  const latest = list?.[0]
  const selected = list?.find((s) => s.id === props.id) ?? latest
  const draft = useResource<Draft>(
    props.api,
    selected && props.id !== 'library' && selected.id === latest?.id && !sources.includes(props.id)
      ? '/flows/data-' + selected.id + '/draft'
      : '',
  )
  if (q.error)
    return (
      <div className="pad ds-error" role="alert">
        {q.error}
        <Button onClick={q.refresh}>重试</Button>
      </div>
    )
  if (!list) return <div className="pad muted">正在读取快照…</div>
  if (props.id === 'library') return <Library {...props} snapshots={list} refresh={q.refresh} />
  if (!selected || sources.includes(props.id))
    return (
      <Connect
        key={props.id}
        {...props}
        initial={sources.includes(props.id) ? props.id : 'connect'}
        current={latest}
      />
    )
  if (draft.loading) return <div className="pad muted">恢复草稿…</div>
  return <Workspace draft={draft.data} key={selected.id} {...props} snap={selected} history={list} />
}

function Workspace(props: StudioProps & { snap: Snapshot; history: Snapshot[]; draft?: Draft }) {
  const { snap, history, api, notice, go } = props
  const [stack, setStack] = useState<Flow[]>([
    props.draft?.flow ?? { snapshot_id: snap.id, base: snap.base, joins: snap.joins },
  ])
  const [at, jump] = useState(0)
  const flow = stack[at]
  const [selection, setEdge] = useState(flow.joins.length ? 0 : -1)
  const [inspect, setInspect] = useState('')
  const [add, setAdd] = useState<string>()
  const [past, setPast] = useState(false)
  const [tab, setTab] = useState(0)
  const [busy, setBusy] = useState(false)
  const q = usePreview<Preview>(api, '/previews', flow)
  const data = q.data
  const selected = flow.joins[selection]
  const check = data?.checks[selection]
  const latest = history[0].id === snap.id
  const draftState = useAutosave(api, props.draft, flow, latest)
  useHistoryKeys(
    (n) => {
      jump(n)
      setEdge(0)
    },
    at,
    stack.length,
  )
  const get = (name: string) => snap.tables.find((t) => t.name === name)!
  const choose = (n: number) => {
    setEdge(n)
    setInspect('')
  }
  function change(next: Flow, index: number) {
    const nextStack = [...stack.slice(0, at + 1), next].slice(-64)
    setStack(nextStack)
    jump(nextStack.length - 1)
    choose(index)
  }
  function addEdge(left: string, key: string, right: string, foreign: string) {
    const existing = flow.joins.findIndex((j) => j.right === right)
    const edge: Join = { left, key, right, foreign, kind: 'left' }
    const joins = [...flow.joins]
    if (existing >= 0) joins[existing] = edge
    else joins.push(edge)
    change({ ...flow, joins }, existing >= 0 ? existing : joins.length - 1)
  }
  function changeEdge(patch: Partial<Join>) {
    change(
      { ...flow, joins: flow.joins.map((j, i) => (i === selection ? { ...j, ...patch } : j)) },
      selection,
    )
  }
  function remove() {
    const bound = new Set([flow.base])
    const joins = flow.joins.filter((j, i) => {
      if (i === selection || !bound.has(j.left)) return false
      bound.add(j.right)
      return true
    })
    change({ ...flow, joins }, joins.length - 1)
  }
  function link(a: { table: string; column: string }, b: { table: string; column: string }) {
    const bound = [flow.base, ...flow.joins.map((j) => j.right)]
    if (!bound.includes(a.table) || b.table === flow.base) [a, b] = [b, a]
    if (a.table === b.table || !bound.includes(a.table)) {
      notice('请从主表或已关联的表连接到另一张表')
      return
    }
    addEdge(a.table, a.column, b.table, b.column)
  }
  const unbound = snap.tables.find((t) => t.name !== flow.base && !flow.joins.some((j) => j.right === t.name))
  function suggestJoin(table: Table) {
    const base = get(flow.base)
    const common = base.columns.find((c) => table.columns.includes(c))
    addEdge(base.name, common ?? base.columns[0], table.name, common ?? table.columns[0])
  }
  async function save() {
    if (!latest) {
      go('features', snap.id)
      return
    }
    setBusy(true)
    try {
      const v = await api<Snapshot>('/flows', flow)
      notice('已确认关联，可配置标签与特征')
      go('features', v.id)
    } catch (e) {
      notice((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  const table = get(inspect)
  const sidebar = <Catalog snap={snap} inspect={setInspect} selected={inspect || flow.base} />
  const tool = (
    <>
      <Button onClick={() => go('data', 'library')}>
        <Database />
        项目数据源
      </Button>
      <Button onClick={() => setAdd('')} disabled={!latest}>
        <Plus />
        添加表
      </Button>
      <IconButton
        label="撤销"
        disabled={!at}
        onClick={() => {
          jump(at - 1)
          choose(0)
        }}
      >
        <Undo2 />
      </IconButton>
      <IconButton
        label="重做"
        disabled={at === stack.length - 1}
        onClick={() => {
          jump(at + 1)
          choose(0)
        }}
      >
        <Redo2 />
      </IconButton>
      <IconButton label="快照历史" onClick={() => setPast(true)}>
        <History />
      </IconButton>
      <span className="spacer" />
      <small className="row ds-status" title={draftState}>
        {!latest ? '历史快照' : draftState || '已保存'}
        {!at && <Check size={14} />}
      </small>
      <span className="spacer" />
      <Button
        onClick={() => {
          q.refresh()
          setTab(0)
        }}
      >
        <Eye />
        预览
      </Button>
      <Button primary busy={busy} disabled={!data || (!latest && !!at)} onClick={save}>
        {latest ? '确认关联' : '使用此快照'}
        <ChevronRight />
      </Button>
    </>
  )
  const bottom = (
    <>
      <Tabs
        items={['数据预览', '字段统计']}
        change={setTab}
        value={tab}
        detail={
          data
            ? data.total.toLocaleString() + ' 行 · ' + (tab ? '全量统计' : '前 ' + data.rows.length + ' 行')
            : ''
        }
      />
      {q.error ? (
        <div className="pad ds-error" role="alert">
          {q.error}
        </div>
      ) : data ? (
        tab ? (
          <StatTable stats={data.stats} total={data.total} />
        ) : (
          <DataTable columns={data.columns} rows={data.rows} />
        )
      ) : (
        <div className="pad muted">正在校验关联…</div>
      )}
    </>
  )
  const inspector = (
    <div className="stack pad ds-properties">
      <h2>{selected ? '关联设置' : '数据设置'}</h2>
      {selected ? (
        <>
          <div className="row">
            <b>{selected.left}</b>
            <ArrowRight size={15} />
            <b>{selected.right}</b>
            <span className="spacer" />
            <IconButton label="移除关联及下游" onClick={remove}>
              <Trash2 />
            </IconButton>
          </div>
          <Field label="关联方式">
            <Choice
              value={selected.kind}
              onValueChange={(choice) => changeEdge({ kind: choice as Join['kind'] })}
            >
              <option value="left">左连接</option>
              <option value="inner">内连接</option>
            </Choice>
          </Field>
          <Field label="左表字段">
            <Choice value={selected.key} onValueChange={(choice) => changeEdge({ key: choice })}>
              {get(selected.left).columns.map((c) => (
                <option key={c}>{c}</option>
              ))}
            </Choice>
          </Field>
          <Field label="右表字段">
            <Choice value={selected.foreign} onValueChange={(choice) => changeEdge({ foreign: choice })}>
              {get(selected.right).columns.map((c) => (
                <option key={c}>{c}</option>
              ))}
            </Choice>
          </Field>
          <div className="row">
            基数
            <span className="spacer" />
            多对一
          </div>
          {check && (
            <div className="stack ds-checks">
              <div className="row">
                匹配率
                <span className="spacer" />
                <b>{+((100 * check.matched) / check.input).toFixed(2)}%</b>
              </div>
              <div className="row">
                行数变化
                <span className="spacer" />
                <b>{(check.output / check.input).toFixed(2)}×</b>
              </div>
              <small>
                左表空键 {check.null_keys} · 右表空键 {check.right_null_keys} · 未命中{' '}
                {(check.input - check.matched).toLocaleString()}
              </small>
            </div>
          )}
        </>
      ) : (
        <>
          <small>
            {snap.tables.length === 1
              ? '确认关联后配置特征。需要合并数据时，先添加表。'
              : '拖动端口或依次点选两列建立关联，确认后配置特征。'}
          </small>
        </>
      )}
      {q.error && <small className="ds-error">{q.error}</small>}
      {snap.tables.length > 1 && (
        <>
          <Field label="主表" hint="更换主表会清空当前关联，可撤销。">
            <Choice
              value={flow.base}
              onValueChange={(choice) => change({ ...flow, base: choice, joins: [] }, -1)}
            >
              {snap.tables.map((t) => (
                <option key={t.name}>{t.name}</option>
              ))}
            </Choice>
          </Field>
          <div className="ds-links">
            {flow.joins.map((j, i) => (
              <Button className={i === selection ? 'active' : ''} key={j.right} onClick={() => choose(i)}>
                <Link2 />
                {j.right}
              </Button>
            ))}
            {unbound && (
              <Button onClick={() => suggestJoin(unbound)}>
                <Plus />
                关联 {unbound.name}
              </Button>
            )}
          </div>
        </>
      )}
      <Button disabled={!latest} onClick={() => setAdd(snap.tables.some((t) => t.hive) ? '' : flow.base)}>
        <FileUp />
        更新 {flow.base}
      </Button>
    </div>
  )
  return (
    <>
      <Panel sidebar={sidebar} toolbar={tool} bottom={bottom} inspector={inspector}>
        <RelationCanvas
          snap={snap}
          flow={flow}
          selection={selection}
          setSelection={choose}
          inspect={setInspect}
          link={link}
        />
      </Panel>
      {past && (
        <Modal close={() => setPast(false)} title="快照历史">
          <div className="stack ds-history">
            {history.map((s, i) => (
              <Button
                key={s.id}
                onClick={() => {
                  go('data', s.id)
                  setPast(false)
                }}
              >
                {s.name} · v{history.length - i}
                <span className="spacer" />
                {s.tables.length} 张表 {s.base}
                {s.id === snap.id && <Check />}
              </Button>
            ))}
          </div>
        </Modal>
      )}
      {table && (
        <Inspect
          api={api}
          table={table}
          snap={snap}
          close={() => setInspect('')}
          update={
            latest && table.source !== 'hive'
              ? () => {
                  setInspect('')
                  setAdd(table.name)
                }
              : undefined
          }
        />
      )}
      {add !== undefined && (
        <Connect
          {...props}
          current={snap}
          initial={snap.tables.some((t) => t.source === 'hive') ? 'hive' : add ? 'upload' : 'connect'}
          update={add}
          close={() => setAdd(undefined)}
        />
      )}
    </>
  )
}

function Catalog({
  snap,
  inspect,
  selected,
}: {
  snap: Snapshot
  inspect: (name: string) => void
  selected: string
}) {
  const [term, set] = useState('')
  const [hidden, toggle] = useState<string[]>([])
  const matches = (s: string) => s.toLowerCase().includes(term.toLowerCase())
  return (
    <>
      <div className="side-title">
        数据表 <small>{snap.tables.length}</small>
      </div>
      <div className="pad ds-search">
        <Search />
        <input
          aria-label="搜索数据表或字段"
          placeholder="搜索数据表"
          value={term}
          onChange={(e) => set(e.target.value)}
        />
      </div>
      <div className="ds-list">
        <div className="row ds-root">
          <Database size={15} />
          <b>{snap.name}</b>
        </div>
        {snap.tables
          .filter((t) => matches(t.name) || t.columns.some(matches))
          .map((t) => {
            const isHidden = hidden.includes(t.name)
            return (
              <div key={t.name}>
                <div className={'row ds-table-name ' + (t.name === selected ? 'active' : '')}>
                  <IconButton
                    label={(isHidden ? '展开 ' : '收起 ') + t.name}
                    onClick={() =>
                      toggle(isHidden ? hidden.filter((h) => h !== t.name) : [...hidden, t.name])
                    }
                  >
                    {isHidden ? <ChevronRight /> : <ChevronDown />}
                  </IconButton>
                  <button className="row ds-link" onClick={() => inspect(t.name)}>
                    <TableMark table={t} />
                    <b>{t.name}</b>
                  </button>
                </div>
                {!isHidden &&
                  t.columns.map(
                    (c, i) =>
                      (matches(t.name) || matches(c)) && (
                        <button
                          className="row ds-field-link"
                          key={c}
                          title={c}
                          onClick={() => inspect(t.name)}
                        >
                          <Kind type={t.kinds[i]} column={c} />
                          <span>{c}</span>
                          <small>{t.kinds[i]}</small>
                        </button>
                      ),
                  )}
              </div>
            )
          })}
      </div>
    </>
  )
}

function Inspect({
  api,
  snap,
  table,
  close,
  update,
}: {
  api: StudioProps['api']
  snap: Snapshot
  table: Table
  close: () => void
  update?: () => void
}) {
  const [flow] = useState<Flow>({ snapshot_id: snap.id, base: table.name, joins: [] })
  const q = usePreview<Preview>(api, '/previews', flow)
  const [tab, set] = useState(0)
  return (
    <Modal wide title={table.name} close={close}>
      <div className="stack ds-inspect">
        <div className="row">
          <TableMark table={table} />
          <small>
            {table.columns.length} 列 · {table.rows.toLocaleString()} 行 ·{' '}
            {table.source === 'movielens'
              ? '公开样例，用户已假名化，兴趣为模拟值'
              : table.source === 'file'
                ? table.sheet
                  ? 'Excel 工作表「' + table.sheet + '」'
                  : '本机文件'
                : table.source === 'hive' && table.hive
                  ? 'Hive · ' +
                    table.hive.database +
                    '.' +
                    table.hive.table +
                    ' · ' +
                    (Object.entries(table.hive.partition ?? {})
                      .map(([k, v]) => k + '=' + v)
                      .join(' / ') || '未分区')
                  : table.source === 'personal_sql'
                    ? '数据库快照'
                    : table.source === 'object'
                      ? '对象存储快照'
                      : table.source === 'warehouse'
                        ? 'BigQuery 快照'
                        : '授权投影'}
          </small>
          <span className="spacer" />
          {update && (
            <Button onClick={update}>
              <FileUp />
              更新数据
            </Button>
          )}
        </div>
        <div className="ds-scroll">
          <Tabs items={['前 50 行', '字段统计']} value={tab} change={set} />
          {q.error ? (
            <p className="ds-error">{q.error}</p>
          ) : q.data ? (
            tab ? (
              <StatTable stats={q.data.stats} total={q.data.total} />
            ) : (
              <DataTable columns={q.data.columns} rows={q.data.rows} />
            )
          ) : (
            <div className="pad muted">正在读取快照…</div>
          )}
        </div>
      </div>
    </Modal>
  )
}
