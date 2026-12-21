import { Indicator } from '../Motion'
import { databaseEngines } from './engines'
import { markFor, MarkGroup } from '../SourceMark'
import { Choice } from '../../shared/Choice'
import { useRef, useState } from 'react'
import {
  ArrowLeft,
  ArrowRight,
  Cloud,
  Database,
  FileUp,
  FileCheck2,
  FileSpreadsheet,
  Film,
  KeyRound,
  Server,
  Star,
  Table2,
  UsersRound,
} from 'lucide-react'
import { Button, Field, Modal, type StudioProps, useResource } from '../ui'
import type { PreparationGoal } from './preparation'
import type { Snapshot, UpdatePlan, WorkbookChoice } from './types'
import { HiveConnect } from './hive'
import { DatabaseImport } from './DatabaseImport'
import { CloudImport } from './CloudImport'
import { prepareUpload } from './upload'

type Props = StudioProps & {
  current?: Snapshot
  close?: () => void
  initial?: string
  update?: string
  goal?: PreparationGoal
}
type Relation = { driver: string; source_id: string; relation: string; columns: string[] }

function suggest(name: string) {
  return name
    .replace(/\.[^.]+$/, '')
    .replace(/[.\\/]/g, '_')
    .trim()
}

// Mirror the projected schema and the default left joins. This preview is
// local so displaying it never reads the archive before confirmation.
const movieTables = [
  ['users', UsersRound, '943', '位用户', ['user_id', 'interest_a', 'interest_b']],
  ['ratings', Star, '100,000', '次评分', ['user_id', 'movie_id', 'rating', 'timestamp']],
  ['movies', Film, '1,682', '部电影', ['movie_id', 'title', 'genre', 'tags']],
] as const

function KeyLink({ field }: { field: string }) {
  return (
    <div className={'ds-key-link ' + field} aria-hidden="true">
      <svg viewBox="0 0 120 60" preserveAspectRatio="none" fill="none" stroke="currentColor">
        {[-40, -26, -13, 0, 13, 26, 40].map((offset, index) => {
          const d = `M0 10 C${62 + offset} 10 ${58 + offset} 50 120 50`
          return (
            <g key={offset}>
              <path d={d} opacity={offset ? 0.23 : 0.76} />
              {index % 2 === 1 && <path d={d} pathLength="100" className="ds-flow-dot" />}
            </g>
          )
        })}
      </svg>
    </div>
  )
}

function MoviePreview({ existing }: { existing: boolean }) {
  return (
    <figure className="ds-movie">
      <figcaption>
        <h3>MovieLens 100K</h3>
        <small>3 张表 · 2 组关联</small>
      </figcaption>
      <div
        className="ds-diagram"
        role="group"
        aria-label="评分表通过 user_id 关联用户表，通过 movie_id 关联电影表"
      >
        {movieTables.map(([name, Icon, total, unit, fields]) => (
          <div key={name} className={'ds-entity ' + name}>
            <div className="ds-caption">
              <div>
                <Icon size={15} aria-hidden />
                {name}
              </div>
              <span>
                <b>{total}</b> {unit}
              </span>
            </div>
            {fields.map((field) => (
              <code key={field} className={field.endsWith('_id') ? 'ds-key ' + field : ''}>
                {field.endsWith('_id') && <KeyRound size={12} aria-hidden />}
                {field}
              </code>
            ))}
          </div>
        ))}
        <KeyLink field="user_id" />
        <KeyLink field="movie_id" />
      </div>
      <p className="muted">
        本机载入，用户使用固定假名，兴趣标签为模拟值。
        {existing && '载入后会生成独立快照，保留历史数据。'}
      </p>
    </figure>
  )
}

function FileStack() {
  return (
    <span aria-hidden className="ds-paper">
      <FileSpreadsheet />
      <FileUp />
    </span>
  )
}

const groups = [
  { key: 'upload', label: '本地文件', detail: 'CSV、TSV、TXT 或 Excel', Icon: FileUp },
  { key: 'mysql', label: '数据库', detail: 'MySQL、PostgreSQL、ClickHouse、DuckDB、Flink', Icon: Database },
  { key: 'cloud', label: '云端服务', detail: '云托管、云数仓与对象存储', Icon: Cloud },
  { key: 'hive', label: 'Hive 数仓', detail: '授权库表与分区', Icon: Server },
  { key: 'movies', label: '公开样例', detail: 'MovieLens 100K', Icon: Film },
] as const
const databases = [...databaseEngines, ['database', '已登记来源']] as const
const clouds = [
  ['cloud', '云托管'],
  ['warehouse', '云数仓'],
  ['object', '对象存储'],
] as const

export function Connect(props: Props) {
  const { api, go, notice, close, current, update } = props
  const view = useRef<HTMLDivElement>(null)
  const [kind, setKind] = useState(update ? 'upload' : props.initial || 'connect')
  const start = kind === 'connect'
  const independent = !!current && !close && !update
  const route = kind === 'ssh' ? 'mysql' : kind
  const options = databases.some(([key]) => key === route)
    ? databases
    : clouds.some(([key]) => key === kind)
      ? clouds
      : undefined
  const registered = kind === 'database' || start
  const [file, setFile] = useState<File>()
  const [dragging, drag] = useState(false)
  function dropFiles(list: FileList) {
    drag(false)
    if (busy) return
    if (list.length !== 1) {
      setError('请一次拖入一个文件。')
      return
    }
    if (!/\.(csv|tsv|txt|xlsx)$/i.test(list[0].name)) {
      setError('请选择 CSV、TSV、TXT 或 XLSX 文件。')
      return
    }
    if (start) changeSource('upload')
    chooseFile(list[0])
  }
  const [workbook, setWorkbook] = useState<WorkbookChoice>()
  const [sheet, setSheet] = useState('')
  function chooseFile(f?: File) {
    setFile(f)
    setSheet('')
    setWorkbook(undefined)
    setError('')
    if (f && !update) setTable(suggest(f.name))
    setDelimiter('')
  }
  const [table, setTable] = useState(update ?? '')
  const [delimiter, setDelimiter] = useState('')
  const [mode, setMode] = useState('replace')
  const [key, setKey] = useState('')
  const [secondKey, setSecondKey] = useState('')
  const [progress, setProgress] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [plan, setPlan] = useState<UpdatePlan>()
  const catalog = useResource<{ items: Relation[] }>(api, registered ? '/connections' : '')
  const [relation, setRelation] = useState(0)
  const selected = catalog.data?.items[relation]
  const [excluded, setExcluded] = useState<string[]>([])
  const projected = selected?.columns.filter((c) => !excluded.includes(c)) ?? []
  const [batch, setBatch] = useState('')
  const prior = independent ? undefined : current?.tables.find((t) => t.name === table && t.source !== 'hive')
  const onDone = (snap: Snapshot) => {
    // A completed write must not navigate away from a newer workspace.
    if (!view.current) return
    notice('已打开 ' + snap.name)
    close?.()
    go('data', snap.id)
  }
  async function submit() {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const parent_id = current?.id ?? ''
      if (plan) {
        onDone(await api<Snapshot>('/snapshots', { plan_id: plan.plan_id, digest: plan.digest }))
      } else if (kind === 'movies') {
        onDone(await api<Snapshot>('/connections', { driver: 'movielens', parent_id }))
      } else if (kind === 'upload' && file) {
        const response = await prepareUpload(
          api,
          file,
          {
            table,
            ...(independent ? { independent: true } : {}),
            mode: prior ? mode : 'replace',
            key: prior ? key : '',
            ...(prior && key && secondKey ? { second_key: secondKey } : {}),
            delimiter,
            parent_id,
          },
          setProgress,
          workbook ? { sheet, sha256: workbook.sha256 } : undefined,
        )
        if ('sheets' in response) {
          setWorkbook(response)
          setSheet('')
        } else setPlan(response)
      } else if (registered && selected) {
        const { source_id, relation } = selected
        setPlan(
          await api<UpdatePlan>('/snapshots/plan', {
            table: table || relation,
            source_id,
            relation,
            columns: projected,
            batch_id: batch,
            ...(independent ? { independent: true } : {}),
            parent_id,
          }),
        )
      }
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setProgress('')
      setBusy(false)
    }
  }
  function changeSource(next: string) {
    if (kind === next || busy) return
    chooseFile()
    setKind(next)
    setTable(next === 'upload' ? (update ?? '') : '')
    setMode('replace')
    setKey('')
    setSecondKey('')
    setRelation(0)
    setExcluded([])
    setBatch('')
  }
  const content = (
    <div className="stack ds-connect" ref={view}>
      {!plan && (
        <div className={start ? 'ds-source-grid' : 'ds-source-options'} role="group" aria-label="数据来源">
          {!start && <Indicator value={options?.[0][0] ?? kind} />}
          {groups.map(({ key, label, detail, Icon }) => {
            const active = key === (options?.[0][0] ?? kind)
            return (
              <Button
                key={key}
                disabled={busy}
                onDragOver={
                  start && key === 'upload'
                    ? (event) => {
                        event.preventDefault()
                        drag(true)
                      }
                    : undefined
                }
                onDragLeave={() => drag(false)}
                onDrop={
                  start && key === 'upload'
                    ? (event) => {
                        event.preventDefault()
                        dropFiles(event.dataTransfer.files)
                      }
                    : undefined
                }
                data-dragging={(start && key === 'upload' && dragging) || undefined}
                aria-label={label}
                aria-pressed={active}
                className={active ? 'active' : ''}
                onClick={() => {
                  if (!active) changeSource(key)
                }}
              >
                {key === 'hive' ? markFor(key) : start && key === 'upload' ? <FileStack /> : <Icon />}
                <span>
                  {label}
                  {start && (
                    <small>{key === 'upload' ? '将 CSV、TSV、TXT 或 Excel 文件拖到这里' : detail}</small>
                  )}
                </span>
                {start && ['mysql', 'cloud'].includes(key) && <MarkGroup kind={key} />}
                {start && key === 'upload' && (
                  <b className="ds-import-label">{dragging ? '松开以添加' : '导入文件'}</b>
                )}
                {start && <ArrowRight />}
              </Button>
            )
          })}
        </div>
      )}
      {!plan && options && (
        <div className="row ds-source-types" role="group" aria-label="接入方式">
          <Indicator value={route} />
          {options.map(([key, label]) => (
            <Button key={key} disabled={busy} aria-pressed={route === key} onClick={() => changeSource(key)}>
              {markFor(key)}
              {label}
            </Button>
          ))}
        </div>
      )}
      {current?.tables.some((t) => t.source === 'hive') && kind !== 'hive' && (
        <small>本机来源会创建独立快照，不沿用 Hive 数据表。原快照保持不变。</small>
      )}
      {plan ? (
        <div className="stack ds-source-body" key="plan">
          <div>
            <h3 className="row">
              {markFor(plan.origin || (plan.sheet ? 'excel' : ''))}
              {independent || !current ? '核对新数据源' : '核对更新'} · {plan.table}
            </h3>
            {plan.sheet && (
              <div className="row ds-sheet-note">
                <Table2 size={14} />
                工作表「{plan.sheet}」<ArrowRight size={14} />
                {plan.table}
              </div>
            )}
            <p className="muted">
              {independent || !current
                ? '单独保存到项目数据源，可在数据源库选择要关联的表'
                : plan.key
                  ? '按 ' + [plan.key, plan.second_key].filter(Boolean).join(' + ') + ' 比对'
                  : '整表替换，按物理行计算增减'}
              。已有快照和模型保持不变。
            </p>
          </div>
          <table>
            <thead>
              <tr>
                <th>新增</th>
                <th>更新</th>
                <th>移除</th>
                <th>保留</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                {[plan.delta.inserted, plan.delta.changed, plan.delta.removed, plan.delta.kept].map(
                  (n, i) => (
                    <td key={i}>{n.toLocaleString()}</td>
                  ),
                )}
              </tr>
            </tbody>
          </table>
          {plan.delta.new_columns && (
            <div className="ds-wrap">新增列 {plan.delta.new_columns.join('、')}</div>
          )}
          {plan.delta.omitted && (
            <div className="ds-wrap">
              文件未提供 {plan.delta.omitted.join('、')}。匹配行保留原值，新增行留空。
            </div>
          )}
          {plan.delta.dropped && (
            <div className="ds-wrap">移除列 {plan.delta.dropped.join('、')}。请重新确认关联。</div>
          )}
          {plan.affected && <div className="ds-wrap">引用旧快照的特征版本 {plan.affected.join('、')}</div>}
          <small>内容摘要 {plan.original.slice(0, 20)}…</small>
        </div>
      ) : kind === 'movies' ? (
        <MoviePreview existing={!!current} />
      ) : kind === 'upload' ? (
        <div className="stack ds-source-body" key="upload">
          <label
            className="ds-drop"
            data-dragging={dragging || undefined}
            onDragOver={(e) => {
              e.preventDefault()
              if (!busy) drag(true)
            }}
            onDragLeave={() => drag(false)}
            onDrop={(e) => {
              e.preventDefault()
              dropFiles(e.dataTransfer.files)
            }}
          >
            <input
              aria-label="文件"
              type="file"
              accept=".csv,.tsv,.txt,.xlsx"
              disabled={busy}
              onChange={(e) => {
                if (e.target.files?.length) dropFiles(e.target.files)
                e.target.value = ''
              }}
            />
            {file ? <FileCheck2 className="ds-file-ready" /> : <FileStack />}
            <span>
              <b>{dragging ? '松开以添加文件' : file?.name || '选择或拖入文件'}</b>
              <small>
                {file
                  ? (file.size / 1024).toLocaleString('zh-CN', { maximumFractionDigits: 1 }) +
                    ' KiB · 核对前可重新选择'
                  : 'CSV、TSV、TXT 或 Excel · 最大 10 MiB'}
              </small>
            </span>
            <span className="ds-import-label">{file ? '重新选择' : '选择文件'}</span>
          </label>
          <small>UTF-8 文本最多 10 万行，XLSX 最多 1 万行。编号请设为文本。</small>
          {workbook && (
            <div className="stack ds-sheet-choice">
              <div className="row">
                <Table2 size={15} />
                <b>选择工作表</b>
                <span className="spacer" />
                <small>{workbook.sheets.length} 张可见</small>
              </div>
              <Field label="允许导入的工作表" hint="一次只导入选中的工作表，核对差异后再生成快照。">
                <Choice
                  autoFocus
                  disabled={busy}
                  value={sheet}
                  onValueChange={(choice) => {
                    setSheet(choice)
                    setError('')
                  }}
                >
                  <option value="">请选择工作表</option>
                  {workbook.sheets.map((name) => (
                    <option key={name} value={name}>
                      {name}
                    </option>
                  ))}
                </Choice>
              </Field>
              {prior?.sheet && <small>上次导入「{prior.sheet}」</small>}
            </div>
          )}
          <div className={file?.name.toLowerCase().endsWith('.xlsx') ? '' : 'ds-form-grid'}>
            <Field label="表名">
              <input
                disabled={busy}
                placeholder="例如 ratings"
                value={table}
                onChange={(e) => {
                  setTable(e.target.value)
                  setKey('')
                  setSecondKey('')
                  setMode('replace')
                }}
              />
            </Field>
            {!file?.name.toLowerCase().endsWith('.xlsx') && (
              <Field label="列分隔符">
                <Choice disabled={busy} value={delimiter} onValueChange={setDelimiter}>
                  <option value="">根据扩展名</option>
                  <option value="comma">逗号</option>
                  <option value="tab">制表符</option>
                  <option value="pipe">竖线</option>
                  <option value="semicolon">分号</option>
                </Choice>
              </Field>
            )}
          </div>
          {prior && (
            <div className="ds-form-grid">
              <Field label="更新方式">
                <Choice disabled={busy} value={mode} onValueChange={setMode}>
                  <option value="replace">整表替换</option>
                  <option disabled={prior.source === 'projection'} value="append">
                    去重追加
                  </option>
                  <option disabled={prior.source === 'projection'} value="merge">
                    按主键合并
                  </option>
                  <option disabled={prior.source === 'projection'} value="patch">
                    按列补录
                  </option>
                </Choice>
              </Field>
              <Field label="唯一键">
                <Choice
                  disabled={busy}
                  value={key}
                  onValueChange={(value) => {
                    setKey(value)
                    setSecondKey('')
                  }}
                >
                  <option value="">{mode === 'replace' ? '不指定' : '请选择'}</option>
                  {prior.columns.map((c) => (
                    <option key={c}>{c}</option>
                  ))}
                </Choice>
              </Field>
              {key && prior.columns.length > 1 && (
                <Field label="联合键第二列（可选）" hint="例如客户编号与统计日共同确定一条记录。">
                  <Choice disabled={busy} value={secondKey} onValueChange={setSecondKey}>
                    <option value="">仅使用第一列</option>
                    {prior.columns
                      .filter((c) => c !== key)
                      .map((c) => (
                        <option key={c}>{c}</option>
                      ))}
                  </Choice>
                </Field>
              )}
            </div>
          )}
          {prior && mode === 'patch' && (
            <small>按唯一键更新文件中提供的列，空单元格会清空旧值。未提供的列保留原值，新行留空。</small>
          )}
          <small>
            第一行作为列名。
            {file?.name.toLowerCase().endsWith('.xlsx')
              ? '整个工作簿不得含公式、宏或外部链接。多表文件先列出可见工作表。'
              : ''}
            超过 1 MiB 的文件会分片校验，中断后按相同配置重新选择原文件即可续传。
          </small>
        </div>
      ) : registered ? (
        <div className="stack ds-source-body" key="db">
          {start && !!selected && <h3>已登记来源</h3>}
          {catalog.error ? (
            <div role="alert">{catalog.error}</div>
          ) : !selected ? (
            !start && (
              <p className="muted">
                {catalog.loading
                  ? '正在读取授权目录…'
                  : '尚未登记本机读取权限。请在启动器配置 RR_STUDIO_SOURCES，可接入 MySQL、PostgreSQL、HTTP 与登记的数仓批次。'}
              </p>
            )
          ) : (
            <>
              <Field label="授权来源与关系">
                <Choice
                  value={relation}
                  renderMark={(id) => markFor(catalog.data?.items[Number(id)]?.driver ?? '')}
                  onValueChange={(choice) => {
                    setRelation(+choice)
                    setExcluded([])
                    setTable('')
                    setBatch('')
                  }}
                >
                  {catalog.data?.items.map((t, i) => (
                    <option key={i} value={i}>
                      {t.driver} · {t.source_id} / {t.relation}
                    </option>
                  ))}
                </Choice>
              </Field>
              <div className="row">
                <span>
                  读取字段 · {projected.length} / {selected.columns.length}
                </span>
                <span className="spacer" />
                <Button disabled={busy} onClick={() => setExcluded(projected.length ? selected.columns : [])}>
                  {projected.length ? '清空' : '全选'}
                </Button>
              </div>
              <div className="ds-projection" role="group" aria-label="读取字段">
                {selected.columns.map((c) => (
                  <label className="row" key={c} title={c}>
                    <input
                      type="checkbox"
                      disabled={busy}
                      checked={!excluded.includes(c)}
                      onChange={(e) =>
                        setExcluded(e.target.checked ? excluded.filter((v) => v !== c) : [...excluded, c])
                      }
                    />
                    <span>{c}</span>
                  </label>
                ))}
              </div>
              <Field label="本机表名">
                <input
                  value={table}
                  placeholder={selected.relation}
                  onChange={(e) => setTable(e.target.value)}
                />
              </Field>
              {!['postgres', 'mysql', 'http_json'].includes(selected.driver) && (
                <Field label="封存批次号">
                  <input value={batch} onChange={(e) => setBatch(e.target.value)} />
                </Field>
              )}
              <small>本次操作会读取最多 1 万行授权投影并保存到项目私有目录。超限将拒绝，不自动截断。</small>
            </>
          )}
        </div>
      ) : kind === 'warehouse' || kind === 'object' ? (
        <CloudImport
          busy={busy}
          lock={setBusy}
          api={api}
          kind={kind}
          parent={current?.id ?? ''}
          independent={independent}
          onPlan={setPlan}
        />
      ) : kind !== 'hive' ? (
        <DatabaseImport
          key={kind}
          api={api}
          kind={kind}
          parent={current?.id ?? ''}
          independent={independent}
          busy={busy}
          lock={setBusy}
          onPlan={setPlan}
        />
      ) : (
        <div className="ds-source-body" key="hive">
          <HiveConnect api={api} go={go} current={current} busy={busy} lock={setBusy} onDone={onDone} />
        </div>
      )}
      {progress && <small role="status">{progress}</small>}
      {error && (
        <div className="ds-error" role="alert">
          {error}
        </div>
      )}
      {(plan || kind === 'movies' || kind === 'upload' || (registered && !!selected)) && (
        <div className="row ds-source-footer">
          {kind === 'movies' && <span>下一步在画布核对关联，再配置特征。</span>}
          <span className="spacer" />
          {plan && (
            <Button
              disabled={busy}
              onClick={() => {
                setPlan(undefined)
                setError('')
                chooseFile()
              }}
            >
              重新选择
            </Button>
          )}
          <Button
            primary
            busy={busy}
            disabled={
              !plan &&
              ((registered && (!selected || !projected.length)) ||
                (kind === 'upload' &&
                  (!file || !table || (!!workbook && !sheet) || (!!prior && mode !== 'replace' && !key))))
            }
            onClick={submit}
          >
            {plan
              ? independent
                ? '添加到项目'
                : current
                  ? '确认更新'
                  : '确认导入'
              : kind === 'movies'
                ? '载入 MovieLens'
                : kind === 'upload'
                  ? workbook
                    ? '授权读取并核对'
                    : '核对文件'
                  : '读取并核对'}
            <ArrowRight />
          </Button>
        </div>
      )}
    </div>
  )
  return close ? (
    <Modal
      title={update ? '更新 ' + update : '添加数据表'}
      close={() => {
        if (!busy) close()
      }}
      wide
    >
      {content}
    </Modal>
  ) : (
    <div className={kind === 'hive' ? 'ds-entry hc-entry' : 'ds-entry'}>
      <div>
        <div className="row ds-entry-heading">
          <h2>
            {start
              ? '添加数据源'
              : kind === 'hive'
                ? '选择 Hive 数据'
                : kind === 'upload'
                  ? '导入文件'
                  : kind === 'movies'
                    ? '预览样例'
                    : '连接数据源'}
          </h2>
          <span className="spacer" />
          {current && (
            <Button disabled={busy} onClick={() => go('data', 'library')}>
              <ArrowLeft />
              项目数据源
            </Button>
          )}
        </div>
        {props.goal && (
          <p className="muted">
            <b>{props.goal.title}</b> · {props.goal.fields}
          </p>
        )}
        {content}
      </div>
    </div>
  )
}
