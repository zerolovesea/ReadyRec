import { Choice } from '../shared/Choice'
import { useConfirmation } from '../shared/Confirm'
import { useState, type Dispatch } from 'react'
import {
  CloudUpload,
  FileSpreadsheet,
  Database,
  ArrowRight,
  PanelsTopLeft,
  Tags,
  ListOrdered,
  UsersRound,
} from 'lucide-react'
import { type Client, type Discovery, type Workspace, type V1 } from '../api/client'
import * as schema from '../api/check-v1'
import { type Draft, reducer, type Goal } from './reducer'
import { Failure, Grid, JsonEditor, Select, display, localTime, NumberInput } from '../shared/ui'
import { useAction } from '../shared/hooks'
import { Join } from './Join'
import audio from '../../../docs/reference/examples/multi_table/dataset.json'

type Spec = V1['DatasetSpec']
type Table = V1['Import']
type Role = 'catalog' | 'subjects' | 'events' | 'links' | 'topics'
type Editable = { state: Draft; dispatch: Dispatch<Parameters<typeof reducer>[1]> }
const names = {
  catalog: '内容目录',
  subjects: '人员与兴趣',
  events: '匿名行为',
  links: '内容与主题关系',
  topics: '主题字典',
}
const goals: Record<Goal, string> = {
  related: '推荐相似内容',
  interest: '按兴趣推荐',
  next: '预测下一条',
  people: '只整理人员兴趣',
}
const types = {
  item_id: '内容编号',
  title: '标题',
  category_id: '栏目',
  is_active: '上架状态',
  group_id: '展示组',
  event_id: '行为编号',
  session_id: '会话',
  event_time: '发生时间',
}
const featureLabels = { tags: '标签', category: '类别', number: '数值', time: '时间', vector: '向量' }

function replace<T>(items: T[], index: number, item: T) {
  return items.map((v, i) => (i === index ? item : v))
}

function suggest(table: Table | undefined, columns: string[], key: keyof typeof types, pattern: RegExp) {
  return table?.columns.find((c) => c.suggested === key)?.name ?? columns.find((c) => pattern.test(c)) ?? ''
}

function mapRole(spec: Spec, role: Role, input: V1['DatasetInput'], table?: Table): Spec {
  const columns = 'columns' in input ? input.columns : (table?.columns.map((c) => c.name) ?? [])
  const inputs = [...spec.inputs.filter((i) => i.name !== input.name), input]
  const outputs = { ...spec.outputs }
  const item_id = suggest(table, columns, 'item_id', /^(内容|商品|资源|音频|课程)?(编号|号)$|^item_id$/i)
  const title = suggest(table, columns, 'title', /标题|名称|^title$/i)
  const category_id = suggest(table, columns, 'category_id', /栏目|类别|分类|^category/i)
  const group_id = suggest(table, columns, 'group_id', /展示组|分组|^group_id$/i)
  const current = outputs[role === 'subjects' ? 'subjects' : role === 'events' ? 'events' : 'catalog']
  // 换表保留经确认的列名。缺少旧列时让操作者显式重绑，不按新列位置改写。
  if (current && 'from' in current && current.from === input.name) return { ...spec, inputs }
  if (role === 'catalog')
    outputs.catalog = {
      from: input.name,
      mapping: {
        item_id,
        title: title || undefined,
        category_id: category_id || undefined,
        group_id: group_id || undefined,
        availability: {
          column: suggest(table, columns, 'is_active', /上架|在播|上线|状态|^is_active$/i),
          active: '是',
          inactive: '否',
        },
      },
    }
  if (role === 'subjects')
    outputs.subjects = {
      from: input.name,
      subject_id: columns.find((c) => /访客|用户|会员|user|subject/.test(c)) ?? '',
      column: columns.find((c) => /兴趣|标签|tags/.test(c)) ?? '',
      extract: { mode: 'single', on_unmapped: 'keep' },
    }
  if (role === 'events')
    outputs.events = {
      from: input.name,
      mapping: {
        item_id,
        event_id: suggest(table, columns, 'event_id', /事件|行为|event_id/),
        session_id: suggest(table, columns, 'session_id', /会话|session/),
        event_time: suggest(table, columns, 'event_time', /时间|event_time/),
      },
    }
  return { ...spec, inputs, outputs }
}

function FeatureFields({
  features,
  columns,
  vector,
  onChange,
}: {
  features: V1['Feature'][]
  columns: string[]
  vector: boolean
  onChange: (v?: V1['Feature'][]) => void
}) {
  const [column, setColumn] = useState('')
  const [kind, setKind] = useState<V1['Feature']['kind']>('tags')
  const [key, setKey] = useState('topics')
  const [separator, setSeparator] = useState('|')
  const [mode, setMode] = useState<V1['TagRule']['mode']>('split')
  const [encoder, setEncoder] = useState('')
  const [dimension, setDimension] = useState(64)
  const kinds: V1['Feature']['kind'][] = ['tags', 'category', 'number', 'time']
  if (vector) kinds.push('vector')
  return (
    <details open={features.length > 0}>
      <summary>附加匹配列与业务分 · {features.length}</summary>
      {features.map((feat, i) => (
        <div className="row" key={feat.key}>
          <b>{feat.column}</b>
          {featureLabels[feat.kind]} · {feat.key}
          <button
            type="button"
            onClick={() => onChange(features.length === 1 ? undefined : features.filter((_, j) => i !== j))}
          >
            移除
          </button>
        </div>
      ))}
      <div className="fields">
        <Select label="原始列" value={column} items={columns} empty="选择一列" onChange={setColumn} />
        <Select label="用途" value={kind} items={kinds} labels={featureLabels} onChange={setKind} />
        <label>
          特征键
          <input value={key} onChange={(e) => setKey(e.target.value)} />
        </label>
        {kind === 'tags' && (
          <Select
            label="提取方式"
            items={['split', 'single', 'json_array'] as const}
            value={mode}
            labels={{ split: '按分隔符拆分', single: '每行一个标签', json_array: 'JSON 数组' }}
            onChange={setMode}
          />
        )}
        {kind === 'tags' && mode === 'split' && (
          <label>
            单字符分隔符
            <input maxLength={1} value={separator} onChange={(e) => setSeparator(e.target.value)} />
          </label>
        )}
        {kind === 'vector' && (
          <>
            <label>
              编码器版本
              <input value={encoder} onChange={(e) => setEncoder(e.target.value)} />
            </label>
            <NumberInput label="维度" max={2048} value={dimension} onChange={setDimension} />
          </>
        )}
      </div>
      <button
        type="button"
        disabled={
          !column ||
          (kind === 'tags' && mode === 'split' && !separator) ||
          !/^[a-z][a-z0-9_]{0,31}$/.test(key) ||
          features.some((f) => f.key === key) ||
          (kind === 'vector' && !encoder) ||
          features.length >= 16
        }
        onClick={() => {
          const feat: V1['Feature'] =
            kind === 'tags'
              ? {
                  key,
                  column,
                  kind,
                  extract:
                    mode === 'split'
                      ? { mode, separators: [separator], on_unmapped: 'keep' }
                      : { mode, on_unmapped: 'keep' },
                }
              : kind === 'vector'
                ? { key, column, kind, dimension, encoder }
                : { key, column, kind }
          onChange([...features, feat])
          setKey('feature_' + (features.length + 2))
        }}
      >
        添加匹配列
      </button>
    </details>
  )
}

function Mapping({
  spec,
  columns,
  vector,
  update,
}: {
  spec: Spec
  columns: (name: string) => string[]
  vector: boolean
  update: (value: Spec) => void
}) {
  const { catalog, subjects, events } = spec.outputs ?? {}
  const output = (outputs: V1['DatasetOutputs']) =>
    update({ ...spec, outputs: { ...spec.outputs, ...outputs } })
  const field = (
    label: string,
    from: string,
    value: string | undefined,
    set: (value: string) => void,
    optional = false,
  ) => {
    const choices = columns(from)
    const stale = value && !choices.includes(value)
    return choices.length ? (
      <label>
        {label}
        <Choice required={!optional} value={stale ? '' : (value ?? '')} onValueChange={set}>
          <option value="">{stale ? '请重绑 ' + value : optional ? '不使用' : '请选择'}</option>
          {choices.map((c) => (
            <option key={c}>{c}</option>
          ))}
        </Choice>
      </label>
    ) : (
      <label>
        {label}
        <input value={value ?? ''} required={!optional} onChange={(e) => set(e.target.value)} />
      </label>
    )
  }
  function catalogFields() {
    if (!catalog || !('mapping' in catalog)) return null
    const { mapping, from } = catalog
    const availability = mapping.availability
    function change(patch: Partial<V1['Mapping']>) {
      output({ catalog: { from, mapping: { ...mapping, ...patch } } })
    }
    return (
      <>
        <h3>确认内容目录</h3>
        <p>每行对应一条内容。编号按文本读取，保留前导零。</p>
        <div className="fields">
          {field('内容编号', from, mapping.item_id, (v) => change({ item_id: v }))}
          {field('标题', from, mapping.title, (v) => change({ title: v || undefined }), true)}
          {field('栏目', from, mapping.category_id, (v) => change({ category_id: v || undefined }), true)}
          {field('展示组', from, mapping.group_id, (v) => change({ group_id: v || undefined }), true)}
        </div>
        {'column' in availability && (
          <div className="fields">
            {field('上架状态', from, availability.column, (v) =>
              change({ availability: { ...availability, column: v } }),
            )}
            <label>
              允许展示的值
              <input
                required
                value={availability.active}
                onChange={(e) => change({ availability: { ...availability, active: e.target.value } })}
              />
            </label>
            <label>
              禁止展示的值
              <input
                required
                value={availability.inactive}
                onChange={(e) => change({ availability: { ...availability, inactive: e.target.value } })}
              />
            </label>
          </div>
        )}
        <label className="check">
          <input
            type="checkbox"
            checked={'all_public' in availability}
            onChange={(e) =>
              change({
                availability: e.target.checked
                  ? { all_public: true }
                  : { column: '', active: '是', inactive: '否' },
              })
            }
          />
          整张表都允许展示，忽略状态列
        </label>
        <FeatureFields
          features={mapping.features ?? []}
          columns={columns(from)}
          vector={vector}
          onChange={(features) => change({ features })}
        />
      </>
    )
  }
  return (
    <>
      {catalogFields()}
      {subjects && 'from' in subjects && (
        <>
          <h3>归集人员兴趣</h3>
          <div className="fields">
            {field('人员编号', subjects.from, subjects.subject_id, (v) =>
              output({ subjects: { ...subjects, subject_id: v } }),
            )}
            {field('兴趣', subjects.from, subjects.column, (v) =>
              output({ subjects: { ...subjects, column: v } }),
            )}
            <label>
              分隔符（留空不拆）
              <input
                maxLength={1}
                value={subjects.extract.separators?.[0] ?? ''}
                onChange={(e) =>
                  output({
                    subjects: {
                      ...subjects,
                      extract: {
                        ...subjects.extract,
                        mode: e.target.value ? 'split' : 'single',
                        separators: e.target.value ? [e.target.value] : undefined,
                      },
                    },
                  })
                }
              />
            </label>
          </div>
        </>
      )}
      {events && 'from' in events && (
        <>
          <h3>确认匿名行为</h3>
          <div className="fields">
            {(['event_id', 'session_id', 'item_id', 'event_time'] as const).map((k) => (
              <div key={k}>
                {field(types[k], events.from, events.mapping[k], (v) =>
                  output({ events: { ...events, mapping: { ...events.mapping, [k]: v } } }),
                )}
              </div>
            ))}
          </div>
        </>
      )}
    </>
  )
}

/** 多表与单表共用数据集草稿。原始值始终留在服务器，界面只显示统计。 */
export function Source({
  state,
  dispatch,
  client,
  workspace,
  discovery,
  prepare,
  busy,
  refresh,
}: Editable & {
  client: Client
  workspace: Workspace
  discovery: Discovery
  prepare: (spec: Spec) => void
  busy: boolean
  refresh: () => void
}) {
  const { spec, goal, imports } = state
  const caps = workspace.capabilities ?? []
  const roles: Role[] =
    goal === 'related'
      ? ['catalog']
      : goal === 'next'
        ? ['catalog', 'events']
        : goal === 'people'
          ? ['subjects']
          : ['catalog', 'subjects', 'links', 'topics']
  const [selected, setSelected] = useState<Role>('catalog')
  const role = roles.includes(selected) ? selected : roles[0]
  const upload = useAction()
  const [batch, setBatch] = useState('')
  const tables = [
    ...imports,
    ...workspace.pending_tables.filter((t) => !imports.some((i) => i.import_id === t.import_id)),
  ]
  const table = (input: V1['DatasetInput']) =>
    'import_id' in input ? tables.find((t) => t.import_id === input.import_id) : undefined
  function columns(name: string, depth = 0): string[] {
    if (depth > 16) return []
    const input = spec.inputs.find((i) => i.name === name)
    if (input) return 'columns' in input ? input.columns : (table(input)?.columns.map((c) => c.name) ?? [])
    const step = spec.steps?.find((s) => s.name === name)
    if (!step) return []
    return [...columns(step.left, depth + 1), ...('as' in step ? [step.as] : [])]
  }
  const edit = (spec: Spec) => dispatch({ type: 'edit', spec })
  const alias =
    role === 'subjects' && spec.inputs.some((i) => i.name === 'people')
      ? 'people'
      : role === 'catalog' && spec.inputs.some((i) => i.name === 'items')
        ? 'items'
        : role
  const attach = (item: Table) =>
    dispatch({
      type: 'edit',
      table: item,
      spec: mapRole(spec, role, { name: alias, import_id: item.import_id }, item),
    })
  const ask = useConfirmation()
  const formats = caps.includes('xlsx') ? '.csv,.txt,.tsv,.xlsx' : '.csv,.txt,.tsv'
  const sources = discovery.sources.filter((s) => s.driver !== 'feedback' || role === 'events')
  const allowed: Goal[] = ['related']
  if (caps.includes('subject_match')) allowed.push('interest', 'people')
  if (caps.includes('transition_count') || caps.includes('next_item_v1')) allowed.push('next')
  function preset() {
    const next = {
      ...audio,
      observed_at: spec.observed_at,
      valid_until: spec.valid_until,
      inputs: audio.inputs.map((input) => {
        const current = spec.inputs.find(
          (i) => i.name === input.name || (input.name === 'people' && i.name === 'subjects'),
        )
        return { ...current, name: input.name }
      }),
    }
    if (schema.DatasetSpec(next)) edit(next)
  }
  const required = roles.filter((r) => !['topics', 'links'].includes(r))
  const complete = required.every((r) => r in (spec.outputs ?? {}))
  return (
    <fieldset disabled={busy || upload.busy}>
      <h2>你要给谁推荐什么？</h2>
      <div className="choices goals">
        {allowed.map((g) => (
          <button
            key={g}
            aria-pressed={goal === g}
            onClick={async () => {
              if (g === goal) return
              if (
                spec.inputs.length &&
                !(await ask({
                  title: '切换推荐目标？',
                  message: '当前配方会被清空，已上传的表可以重新选择。',
                  label: '切换目标',
                  danger: true,
                }))
              )
                return
              setSelected(g === 'people' ? 'subjects' : 'catalog')
              dispatch({
                type: 'edit',
                goal: g,
                spec: { ...spec, inputs: [], outputs: undefined, steps: undefined },
              })
            }}
          >
            {g === 'related' ? (
              <PanelsTopLeft size={23} />
            ) : g === 'interest' ? (
              <Tags size={23} />
            ) : g === 'next' ? (
              <ListOrdered size={23} />
            ) : (
              <UsersRound size={23} />
            )}
            {goals[g]}
          </button>
        ))}
      </div>
      {roles.length > 1 && (
        <Select label="本次添加" value={role} items={roles} labels={names} onChange={setSelected} />
      )}
      <label className="upload">
        <CloudUpload size={26} />
        <strong>{upload.busy ? '正在读取…' : '选择或拖入' + names[role]}</strong>
        <span>CSV、制表符 TXT{caps.includes('xlsx') ? '、单表 XLSX' : ''} · 最多 1 万行，10 MiB</span>
        <input
          type="file"
          aria-label="上传文件"
          accept={formats}
          onChange={(e) => {
            const file = e.target.files?.[0]
            e.target.value = ''
            if (!file) return
            const form = new FormData()
            form.set('kind', 'table')
            form.set('file', file)
            void upload.run(async (signal) => {
              try {
                return await client.request('/v1/imports', schema.Import, {
                  method: 'POST',
                  body: form,
                  signal,
                })
              } finally {
                refresh()
              }
            }, attach)
          }}
        />
      </label>
      <Failure error={upload.error} />
      {tables.length > 0 && (
        <details>
          <summary>从近期上传或推送中选择 · {tables.length}</summary>
          {tables.map((t) => (
            <button className="list" key={t.import_id} onClick={() => attach(t)}>
              <FileSpreadsheet size={16} />
              <span>
                {t.columns
                  .slice(0, 4)
                  .map((c) => c.name)
                  .join(' / ')}{' '}
                · {t.rows} 行
                <small>
                  {t.import_id} · {display(t.expires_at)} 到期
                </small>
              </span>
            </button>
          ))}
        </details>
      )}
      {sources.length > 0 && (
        <details>
          <summary>选择授权关系</summary>
          <label>
            已封存批次（数仓必填）
            <input value={batch} onChange={(e) => setBatch(e.target.value)} />
          </label>
          {sources.map((s) => {
            const warehouse = ['hdfs', 'hive', 'spark_sql'].includes(s.driver)
            return (
              <button
                className="list"
                key={s.source_id + '/' + s.relation}
                disabled={warehouse && !batch}
                onClick={() =>
                  edit(
                    mapRole(spec, role, {
                      name: alias,
                      source_id: s.source_id,
                      relation: s.relation,
                      columns: s.columns,
                      batch_id: warehouse ? batch : undefined,
                    }),
                  )
                }
              >
                <Database size={16} />
                {s.driver} · {s.relation} · {s.columns.length} 列
              </button>
            )
          })}
        </details>
      )}
      {spec.inputs.map((input, i) => {
        const t = table(input)
        return (
          <details key={input.name} open={spec.inputs.length === 1}>
            <summary>
              {input.name} ·{' '}
              {t
                ? t.rows + ' 行 / ' + t.columns.length + ' 列'
                : 'relation' in input
                  ? input.relation
                  : input.import_id}
            </summary>
            {t && (
              <Grid
                adjustable
                labels={['原始列名', '建议用途', '空值', '重复', '依据']}
                rows={t.columns.map((c) => [
                  c.name,
                  c.suggested ? types[c.suggested] : c.feature_hint ? featureLabels[c.feature_hint] : '—',
                  c.missing,
                  c.duplicates,
                  c.hint_reason,
                ])}
              />
            )}
            {'import_id' in input && tables.length > 0 && (
              <label>
                替换来源，保留映射
                <Choice
                  value={input.import_id}
                  onValueChange={(choice) =>
                    edit({
                      ...spec,
                      inputs: replace(spec.inputs, i, { ...input, import_id: choice }),
                    })
                  }
                >
                  {!t && <option value={input.import_id}>请补传原表</option>}
                  {tables.map((t) => (
                    <option key={t.import_id} value={t.import_id}>
                      {t.columns
                        .slice(0, 3)
                        .map((c) => c.name)
                        .join(' / ')}{' '}
                      · {t.import_id}
                    </option>
                  ))}
                </Choice>
              </label>
            )}
          </details>
        )
      })}
      {goal === 'interest' && spec.inputs.length === 4 && (
        <button onClick={preset}>套用四表样例 · 查询主题码并按资源号归集</button>
      )}
      {spec.inputs.length > 1 && <Join spec={spec} columns={columns} change={edit} />}
      {spec.inputs.length > 0 && (
        <>
          <button onClick={() => prepare({ mode: 'profile', inputs: spec.inputs })}>检查源表结构</button>
          <form
            onSubmit={(e) => {
              e.preventDefault()
              prepare({ ...spec, mode: 'materialize' })
            }}
          >
            <Mapping spec={spec} columns={columns} vector={caps.includes('vector')} update={edit} />
            {spec.outputs?.catalog &&
              'mapping' in spec.outputs.catalog &&
              spec.outputs.catalog.mapping.features?.some((f) => f.kind === 'tags') && (
                <p>点击「预演配方」检查标签覆盖、空值和待核对行数。多表模式不展示原始标签。</p>
              )}
            <h3>有效范围</h3>
            <div className="fields">
              {(['observed_at', 'valid_until'] as const).map((k) => (
                <label key={k}>
                  {k === 'observed_at' ? '采集时间' : '失效时间'}（本地）
                  <input
                    type="datetime-local"
                    required
                    value={spec[k] ? localTime(spec[k]) : ''}
                    onChange={(e) =>
                      edit({
                        ...spec,
                        [k]: e.target.value ? new Date(e.target.value).toISOString() : undefined,
                      })
                    }
                  />
                </label>
              ))}
            </div>
            <JsonEditor
              label="高级配方 · 关联、追加、词典与复用"
              value={spec}
              check={schema.DatasetSpec}
              onChange={edit}
            />
            {!complete && <p>请补齐目标所需的表。关系表和主题字典可按需添加。</p>}
            <div className="actions">
              <button
                type="button"
                disabled={!complete}
                onClick={() => prepare({ ...spec, mode: 'preview' })}
              >
                预演配方
              </button>
              <button className="primary" type="submit" disabled={!complete}>
                确认映射并保存数据 <ArrowRight size={16} />
              </button>
            </div>
          </form>
        </>
      )}
    </fieldset>
  )
}
