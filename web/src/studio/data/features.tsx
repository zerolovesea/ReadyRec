import { Choice } from '../../shared/Choice'
import { FeatureGraph } from './FeatureGraph'
import { SampleSettings, SplitSummary } from './SampleSettings'
import {
  ops,
  isWindow,
  numericInput,
  isID,
  depends,
  conflicts,
  node,
  defaults,
  sparkIssue,
} from './featureRecipe'
import { prepareTask, type PreparationGoal } from './preparation'
import { useMemo, useRef, useState } from 'react'
import {
  ArrowDown,
  ArrowRight,
  ArrowUp,
  ChevronRight,
  Copy,
  Database,
  Eye,
  GripVertical,
  Layers,
  Play,
  Plus,
  Redo2,
  Save,
  Server,
  Split,
  Tags,
  Trash2,
  Undo2,
} from 'lucide-react'
import { Button, IconButton, Field, Panel, type StudioProps, type InspectorHandle, useResource } from '../ui'
import { DataTable, StatTable, Tabs, usePreview } from './common'
import type {
  FeatureVersion,
  FeatureNode,
  Recipe,
  Snapshot,
  Preview,
  FeatureSummary,
  Operator,
  Flow,
} from './types'
import { ScalarEditor, initialSQL } from './sql'
import { useAutosave, useHistoryKeys, type Draft } from './draft'
import './features.css'

const exclusions: Record<string, string> = {
  missing_label: '缺少标签',
  missing_ready: '缺少完整时间',
  missing_arrival: '缺少可知时间',
  late_payload: '决策时字段尚未到达',
  outside_cutoff: '截止水位及以后',
  immature_train: '训练标签未成熟',
  immature_valid: '验证标签未成熟',
  immature_test: '测试标签未成熟',
}
export function Features(input: StudioProps) {
  const props = prepareTask(input)
  const snapshots = useResource<{ items: Snapshot[] }>(props.api, '/snapshots')
  const history = useResource<{ items: FeatureVersion[] }>(props.api, '/feature-versions')
  if (snapshots.error || history.error)
    return (
      <div className="ds-error pad" role="alert">
        {snapshots.error || history.error}
      </div>
    )
  if (!snapshots.data || !history.data) return <div className="pad muted">读取版本…</div>
  const list = snapshots.data.items
  const initial = history.data.items.find((v) => v.id === props.id)
  const snap = props.id ? list.find((s) => s.id === (initial?.snapshot_id ?? props.id)) : list[0]
  if (props.id && (!snap || (initial && initial.recipe.snapshot_id !== snap.id)))
    return (
      <Panel>
        <div className="pad stack">
          <p role="alert">当前项目中找不到指定的特征版本或对应快照。</p>
          <div>
            <Button onClick={() => props.go('features')}>重新选择输入</Button>
          </div>
        </div>
      </Panel>
    )
  if (!snap)
    return (
      <Panel>
        <div className="pad stack">
          <h2>还没有可用的数据快照</h2>
          <p>请先载入数据并确认关联。</p>
          <div>
            <Button primary onClick={() => props.go('data')}>
              连接数据
              <ArrowRight />
            </Button>
          </div>
        </div>
      </Panel>
    )
  return (
    <FeatureInput
      key={[props.project, snap.id, initial?.id, props.goal?.key].join('/')}
      {...props}
      snap={snap}
      initial={initial}
      history={history.data.items}
      snapshots={list}
    />
  )
}
type InputProps = StudioProps & {
  goal?: PreparationGoal
  snap: Snapshot
  initial?: FeatureVersion
  history: FeatureVersion[]
  snapshots: Snapshot[]
}
function FeatureInput(props: InputProps) {
  const { snap, api, go } = props
  const [flow] = useState<Flow>({ snapshot_id: snap.id, base: snap.base, joins: snap.joins })
  const draft = useResource<Draft>(api, props.initial ? '' : '/flows/features-' + snap.id + '/draft')
  const q = usePreview<Preview>(api, '/previews', flow, 0)
  const issue =
    q.error ||
    draft.error ||
    (draft.data?.recipe && draft.data.recipe.snapshot_id !== snap.id
      ? '草稿与当前快照不一致，请重新选择输入。'
      : '')
  if (issue)
    return (
      <div role="alert" className="pad stack ds-error">
        {issue}
        <Button onClick={() => go('data', snap.id)}>返回关联</Button>
      </div>
    )
  if (!q.data || draft.loading) return <div className="pad muted">正在核验输入字段…</div>
  return <Builder draft={draft.data} {...props} source={q.data} />
}

function Builder({
  draft,
  goal,
  snap,
  project,
  initial,
  history,
  snapshots,
  source,
  api,
  go,
  notice,
}: InputProps & { source: Preview; draft?: Draft }) {
  const nextName = () => {
    let i = history.length + 1
    while (history.some((v) => v.name === 'features-v' + i)) i++
    return 'features-v' + i
  }
  const [versions, setVersions] = useState<Recipe[]>(() => {
    const base: Recipe = initial
      ? { ...initial.recipe, name: nextName() }
      : draft?.recipe
        ? {
            ...draft.recipe,
            name: history.some((v) => v.name === draft.recipe?.name) ? nextName() : draft.recipe.name,
          }
        : defaults(snap, source, nextName())
    // Preserve saved versions and active drafts. Only seed the new working copy.
    if (!goal || draft?.recipe) return [base]
    if (goal.key === 'regression') return [{ ...base, label_kind: 'regression' }]
    if (['clustering', 'anomaly', 'selection'].includes(goal.key))
      return [{ ...base, label_kind: 'none', label: '', label_ready: '', label_window_hours: 0 }]
    return [{ ...base, label_kind: 'binary' }]
  })
  const [pos, jump] = useState(0)
  const [active, focus] = useState(-1)
  const [tab, select] = useState(() =>
    !versions[0].nodes.length || (versions[0].label_kind === 'none' && !initial && !draft?.recipe) ? 3 : 0,
  )
  const [section, show] = useState<'save' | 'versions' | ''>('')
  const inspectorRef = useRef<InspectorHandle>(null)
  const properties = useRef<HTMLDivElement>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const recipe = versions[pos]
  const train = recipe.train_percent ?? 80
  const valid = recipe.valid_percent ?? 10
  const nodes = recipe.nodes,
    current = nodes[active]
  const hive = snap.tables.length > 0 && snap.tables.every((t) => t.source === 'hive')
  function inspect(index: number, destination: typeof section = '') {
    if (busy) return
    focus(index)
    show(destination)
    if (properties.current) {
      const container = properties.current.parentElement
      if (container) container.scrollTop = 0
      inspectorRef.current?.focus(properties.current)
    }
  }
  // Names belong to the draft but do not affect the feature calculation.
  const [versionName, rename] = useState<string>()
  const definition = useMemo(
    () => (versionName === undefined ? recipe : { ...recipe, name: versionName }),
    [recipe, versionName],
  )
  const draftState = useAutosave(api, draft, definition, !initial)
  useHistoryKeys(
    (n) => {
      if (busy) return
      jump(n)
      focus(-1)
      show('')
    },
    pos,
    versions.length,
  )
  const blocked = conflicts(recipe)
  const localIssue = blocked.size
    ? '标签和标签完整时间不能作为当行输入。请更换输入或移除受影响的特征。'
    : recipe.label_kind !== 'none' && !recipe.label
      ? '请为当前目标选择标签字段，也可在「来源字段」中指定。'
      : !nodes.length
        ? '还没有输出。请添加算子，或从「来源字段」生成特征。'
        : train + valid >= 100 || train <= 0 || valid <= 0
          ? '训练、验证和测试需各占至少 1%。请调整切分比例。'
          : ''
  const result = usePreview<FeatureSummary>(api, '/feature-previews', localIssue ? undefined : recipe, 300)
  const issue = localIssue || result.error
  const data = result.data
  const columns = source.columns
  const update = (patch: Partial<Recipe>, idx = active) => {
    if (busy) return
    if (patch.name !== undefined) rename(undefined)
    const next = [...versions.slice(0, pos + 1), { ...recipe, ...patch }].slice(-65)
    setVersions(next)
    jump(next.length - 1)
    focus(idx)
    setError('')
  }
  function chooseLabel(column: string) {
    update({ label: column, label_kind: recipe.label_kind === 'none' ? 'binary' : recipe.label_kind }, -1)
    inspect(-1)
  }
  function edit(patch: Partial<FeatureNode>) {
    update({
      nodes: nodes.map((n, i) => {
        if (i === active) return { ...n, ...patch }
        if (patch.name === undefined || i < active) return n
        return {
          ...n,
          column: n.from_feature && n.column === current.name ? patch.name : n.column,
          other: n.other_feature && n.other === current.name ? patch.name : n.other,
        }
      }),
    })
  }
  function inputField(which: 'column' | 'other') {
    const from = which === 'column' ? 'from_feature' : 'other_feature'
    const value = current[which] ? (current[from] ? 'f:' : 'c:') + current[which] : ''
    const prior = nodes.slice(0, active)
    return (
      <Choice
        value={value}
        onValueChange={(choice) => edit({ [which]: choice.slice(2), [from]: choice.startsWith('f:') })}
      >
        <option value="">选择字段</option>
        {active > 0 && (
          <optgroup label="前序特征">
            {prior.map((n, i) => (
              <option key={i} value={'f:' + n.name}>
                {columns.includes(n.name) ? n.name + ' · 前序特征' : n.name}
              </option>
            ))}
          </optgroup>
        )}
        <optgroup label="数据列">
          {columns.map((c) => (
            <option
              key={c}
              value={'c:' + c}
              disabled={
                c === recipe.label_ready ||
                (c === recipe.label && !isWindow(current.op)) ||
                (numericInput(current.op) && isID(c))
              }
            >
              {prior.some((n) => n.name === c) ? c + ' · 原始列' : c}
            </option>
          ))}
        </optgroup>
      </Choice>
    )
  }
  function add(op: Operator, input?: string) {
    if (nodes.length >= 32) {
      notice('每个版本最多 32 个特征。')
      return
    }
    const available = source.stats.filter(
      (s) =>
        ![recipe.label, recipe.label_ready, recipe.available].includes(s.name) &&
        !(numericInput(op) && isID(s.name)),
    )
    const col =
      input ??
      (op === 'count'
        ? ''
        : (available.find((s) => s.numeric && !s.missing && s.name !== recipe.time)?.name ??
          available.find((s) => s.numeric)?.name ??
          available[0]?.name ??
          ''))
    let n = nodes.length + 1
    while (nodes.some((x) => x.name === op + '_' + n)) n++
    const item = node(op, col, input && !nodes.some((x) => x.name === input) ? input : op + '_' + n)
    if (op === 'sql') {
      Object.assign(item, initialSQL())
      const prior = nodes.at(-1)
      if (prior) {
        item.column = prior.name
        item.from_feature = true
      } else
        item.column =
          source.stats.find(
            (s) => s.numeric && ![recipe.label, recipe.label_ready, recipe.available].includes(s.name),
          )?.name ?? ''
    }
    if (op === 'cross') item.other = available.find((s) => s.name !== col)?.name ?? ''
    update({ nodes: [...nodes, item] }, nodes.length)
    inspect(nodes.length)
    select(0)
  }
  const usedBy = current && nodes.slice(active + 1).find((n) => depends(n, current.name))
  const upBlocked = active > 0 && depends(current, nodes[active - 1].name)
  const downBlocked = usedBy && usedBy === nodes[active + 1]
  function duplicate() {
    let name = current.name.slice(0, 118) + '_copy'
    for (let i = 2; nodes.some((n) => n.name === name); i++) name = current.name.slice(0, 118) + '_copy_' + i
    update({ nodes: [...nodes, { ...current, name }] }, nodes.length)
  }
  function move(delta: number) {
    const next = nodes.slice()
    next.splice(active, 1)
    next.splice(active + delta, 0, current)
    update({ nodes: next }, active + delta)
  }
  const clusterSnapshots = new Map(
    snapshots
      .filter(
        (s) =>
          (s.tables.length === 3 && s.tables.every((t) => t.source === 'movielens')) ||
          (s.tables.length > 0 && s.tables.every((t) => t.source === 'hive')),
      )
      .map((s) => [s.id, s]),
  )
  const missingFold = !!data && (!data.counts.valid || !data.counts.test)
  const sparkError = clusterSnapshots.has(snap.id)
    ? sparkIssue(snap, recipe) ||
      (missingFold ? '验证或测试分区没有可用样本。请检查切分比例、事件时间和标签成熟度。' : '')
    : ''
  async function save(spark = false) {
    if (busy || !data || !definition.name.trim() || (spark && sparkError)) return
    setBusy(true)
    setError('')
    try {
      const version = await api<FeatureVersion>('/feature-versions', definition)
      if (!properties.current) return
      if (!version?.id) throw Error('未取得已保存的版本编号，请刷新后检查版本列表。')
      if (
        (spark || hive) &&
        (!version.signature ||
          !!version.hive !== snap.tables.every((t) => t.source === 'hive') ||
          version.snapshot_id !== snap.id ||
          version.recipe?.snapshot_id !== snap.id ||
          version.name !== definition.name.trim() ||
          version.rows !== data?.rows ||
          version.label_kind !== recipe.label_kind ||
          version.columns?.length !== nodes.length ||
          nodes.some((n, i) => n.name !== version.columns[i]))
      )
        throw Error('返回的版本与当前输入不一致，请刷新后核对已保存版本。')
      notice('已保存特征版本 ' + version.name)
      if (spark) go('spark', 'graph-feature-' + version.id)
      else go('models', version.id)
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  const bottom = (
    <>
      <Tabs
        items={['特征统计', '样本预览', '切分', '来源字段']}
        value={tab}
        change={select}
        detail={
          tab === 3
            ? snap.base + ' · ' + columns.length + ' 列'
            : data
              ? tab === 0
                ? '训练分区 · ' + (data.counts.train ?? 0).toLocaleString() + ' 行'
                : tab === 1
                  ? '训练分区 · 前 20 行'
                  : data.rows.toLocaleString() + ' 行'
              : ''
        }
      />
      {tab === 3 ? (
        <table className="ds-table fx-fields">
          <thead>
            <tr>
              {['来源字段', '类型', '操作', '唯一值', '缺失', '最小值', '最大值'].map((t) => (
                <th key={t}>{t}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {source.stats.map((s) => {
              const role =
                s.name === recipe.label ? '当前标签' : s.name === recipe.label_ready ? '标签完整时间' : ''
              const included = nodes.some(
                (n) =>
                  n.op !== 'count' &&
                  !n.from_feature &&
                  n.column === s.name &&
                  ['hash', 'number'].includes(n.op),
              )
              return (
                <tr key={s.name}>
                  <td title={s.name}>{s.name}</td>
                  <td>{s.numeric ? '数值' : '文本'}</td>
                  <td>
                    {role || (
                      <div className="row">
                        <Button
                          aria-label={'从 ' + s.name + ' 生成特征'}
                          disabled={busy || included || nodes.length >= 32}
                          onClick={() => add(s.numeric && !s.missing ? 'number' : 'hash', s.name)}
                        >
                          {included ? '已添加' : '生成特征'}
                        </Button>
                        {s.numeric && (
                          <Button
                            disabled={
                              busy ||
                              [
                                recipe.user,
                                recipe.item,
                                recipe.time,
                                recipe.group,
                                recipe.available,
                                recipe.weight,
                              ].includes(s.name)
                            }
                            aria-label={'将 ' + s.name + ' 设为标签'}
                            onClick={() => {
                              chooseLabel(s.name)
                              select(2)
                            }}
                          >
                            设为标签
                          </Button>
                        )}
                      </div>
                    )}
                  </td>
                  <td>{s.distinct.toLocaleString()}</td>
                  <td>{s.missing.toLocaleString()}</td>
                  <td>{s.numeric ? +s.min.toPrecision(6) : '—'}</td>
                  <td>{s.numeric ? +s.max.toPrecision(6) : '—'}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      ) : issue ? (
        <div className="pad stack fx-review" role="alert">
          <b>{issue}</b>
          {blocked.size > 0 ? (
            <div className="row">
              <Button onClick={() => inspect(nodes.findIndex((n) => blocked.has(n.name)))}>
                修改 {Array.from(blocked)[0]}
              </Button>
              <Button
                onClick={() => {
                  update({ nodes: nodes.filter((n) => !blocked.has(n.name)) }, -1)
                  inspect(-1)
                }}
              >
                移除受影响的 {blocked.size} 个特征
              </Button>
            </div>
          ) : (
            <div className="row">
              <Button onClick={() => inspect(-1)}>检查标签与样本</Button>
              <Button onClick={() => select(3)}>查看来源字段</Button>
            </div>
          )}
        </div>
      ) : data ? (
        tab === 0 ? (
          <StatTable stats={data.stats} total={data.counts.train} />
        ) : tab === 1 ? (
          <DataTable columns={data.columns} rows={data.values} />
        ) : (
          <div className="pad stack fx-split">
            <SplitSummary summary={data} />
            {missingFold && (
              <small className="ds-error">验证或测试样本为空。Spark 训练要求三组样本均非空。</small>
            )}
            <div>
              {recipe.time ? '按事件时间切分，同一时刻不跨分区。' : '按当前快照顺序切分。'}目标比例为 {train}%
              / {valid}% / {100 - train - valid}%。不足 10 条时，优先保留训练行，再为验证和测试各留一行。
            </div>
            <DataTable
              columns={['训练', '验证', '测试', '排除行数', '训练正例率']}
              rows={[
                [
                  data.counts.train,
                  data.counts.valid ?? 0,
                  data.counts.test ?? 0,
                  source.total - data.rows,
                  recipe.label_kind === 'binary'
                    ? ((100 * data.positive) / data.counts.train).toFixed(2) + '%'
                    : '—',
                ],
              ]}
            />
            {data.excluded && Object.keys(data.excluded).length > 0 && (
              <small>
                {Object.entries(data.excluded)
                  .map(([reason, n]) => (exclusions[reason] ?? reason) + ' ' + n.toLocaleString() + ' 行')
                  .join(' · ')}
              </small>
            )}
            {data.cutoffs && Object.keys(data.cutoffs).length > 0 && (
              <small>
                {Object.entries({ train: '训练', valid: '验证', test: '测试' })
                  .filter(([key]) => data.cutoffs?.[key])
                  .map(([key, label]) => label + '截止 ' + data.cutoffs?.[key])
                  .join(' · ')}
              </small>
            )}
          </div>
        )
      ) : (
        <div className="pad muted fx-loading" role="status">
          正在计算特征与训练分布…
        </div>
      )}
    </>
  )
  const sidebar = (
    <>
      <div className="side-title">特征工程</div>
      <div className="ds-palette stack">
        <Button onClick={() => inspect(-1)} className={active === -1 ? 'active' : ''}>
          <Tags />
          标签与样本
        </Button>
        <b>添加算子</b>
        {(Object.keys(ops) as Operator[]).map((key) => {
          const [label, I] = ops[key]
          return (
            <Button
              key={key}
              draggable
              onDragStart={(e) => e.dataTransfer.setData('application/readyrec-feature', key)}
              onClick={() => add(key)}
            >
              <GripVertical />
              <I />
              {label}
              <span className="spacer" />
              <Plus />
            </Button>
          )
        })}
        <b>输出列 · {nodes.length}</b>
        {nodes.map((n, i) => (
          <Button key={i} title={n.name} onClick={() => inspect(i)} className={active === i ? 'active' : ''}>
            <span aria-hidden="true" className="fx-index">
              {String(i + 1).padStart(2, '0')}
            </span>
            {n.name || '未命名'}
            <span className="spacer" />
            <ChevronRight />
          </Button>
        ))}
        <b>已保存版本 · {history.length}</b>
        <small>
          {history.length ? '点名称派生新版本，点播放键用原版本配置训练。' : '保存版本后即可配置训练。'}
        </small>
        {history.map((v) => (
          <div className="row" key={v.id}>
            <Button
              className={'spacer' + (initial?.id === v.id ? ' active' : '')}
              title={v.name}
              onClick={() => go('features', v.id)}
            >
              <Layers />
              {v.name}
            </Button>
            <IconButton label={'用 ' + v.name + ' 配置模型'} onClick={() => go('models', v.id)}>
              <Play />
            </IconButton>
            {clusterSnapshots.has(v.snapshot_id) &&
              v.recipe.snapshot_id === v.snapshot_id &&
              !sparkIssue(clusterSnapshots.get(v.snapshot_id)!, v.recipe) && (
                <IconButton
                  label={'用 ' + v.name + ' 配置 Spark 训练'}
                  onClick={() => go('spark', 'graph-feature-' + v.id)}
                >
                  <Server />
                </IconButton>
              )}
          </div>
        ))}
      </div>
    </>
  )
  const toolbar = (
    <>
      <Button onClick={() => go('data', snap.id)}>
        <Database />
        数据关联
      </Button>
      <IconButton
        label="撤销"
        disabled={busy || pos === 0}
        onClick={() => {
          jump(pos - 1)
          focus(-1)
          show('')
        }}
      >
        <Undo2 />
      </IconButton>
      <IconButton
        label="重做"
        disabled={busy || pos === versions.length - 1}
        onClick={() => {
          jump(pos + 1)
          focus(-1)
          show('')
        }}
      >
        <Redo2 />
      </IconButton>
      <span className="spacer" />
      <small className="ds-status" title={draftState}>
        {initial ? '派生自 ' + initial.name : snap.name} · {draftState || '草稿'}
      </small>
      <Button aria-pressed={section === 'versions'} onClick={() => inspect(active, 'versions')}>
        <Copy />
        复用版本
      </Button>
      <Button
        onClick={() => {
          select(1)
          result.refresh()
        }}
      >
        <Eye />
        预览
      </Button>
      <Button
        primary
        disabled={!data || busy}
        aria-pressed={section === 'save'}
        onClick={() => inspect(active, 'save')}
      >
        <Save />
        保存版本
      </Button>
    </>
  )
  const stats = data?.stats[active]
  const inspector = (
    <div className="stack ds-properties fx-inspect" key={active}>
      {current ? (
        <>
          <h2>
            特征设置 · {active + 1} / {nodes.length}
          </h2>
          <div className="row">
            <IconButton label="上移" disabled={!active || !!upBlocked} onClick={() => move(-1)}>
              <ArrowUp />
            </IconButton>
            <IconButton
              label="下移"
              disabled={active === nodes.length - 1 || !!downBlocked}
              onClick={() => move(1)}
            >
              <ArrowDown />
            </IconButton>
            <span className="spacer" />
            <IconButton label="复制特征" disabled={nodes.length >= 32} onClick={duplicate}>
              <Copy />
            </IconButton>
            <IconButton
              label="删除特征"
              disabled={!!usedBy}
              onClick={() => update({ nodes: nodes.filter((_, i) => i !== active) }, -1)}
            >
              <Trash2 />
            </IconButton>
          </div>
          {(upBlocked || usedBy) && (
            <small>
              {upBlocked && '输入来自前一列，需保留在它之后。'}
              {usedBy && '被 ' + usedBy.name + ' 引用。删除前请先修改下游输入。'}
            </small>
          )}
          <Field label="输出列名">
            <input value={current.name} onChange={(e) => edit({ name: e.target.value })} />
          </Field>
          <Field label="算子">
            <Choice
              value={current.op}
              onValueChange={(choice) => {
                const op = choice as Operator
                const clear =
                  op === 'count' ||
                  (!current.from_feature &&
                    ((numericInput(op) && isID(current.column)) ||
                      (!isWindow(op) && current.column === recipe.label) ||
                      current.column === recipe.label_ready))
                edit({
                  op,
                  ...(clear ? { column: '', from_feature: false } : {}),
                  ...(op === 'cross' ? {} : { other: '', other_feature: false }),
                  ...(op === 'sql' ? initialSQL() : { expression: undefined, parameters: undefined }),
                })
              }}
            >
              {Object.entries(ops).map(([op, [name]]) => (
                <option key={op} value={op}>
                  {name}
                </option>
              ))}
            </Choice>
          </Field>
          {current.op !== 'count' && (
            <Field label={current.op === 'sql' ? '输入 X' : '输入字段'}>{inputField('column')}</Field>
          )}
          {current.op === 'sql' && (
            <>
              <Field label="输入 Y（可选）">{inputField('other')}</Field>
              <ScalarEditor
                node={current}
                edit={edit}
                plan={data?.sql_plans?.find((plan) => plan.name === current.name)}
              />
            </>
          )}
          {current.op === 'cross' && <Field label="交叉字段">{inputField('other')}</Field>}
          {current.op !== 'count' && (
            <small className="fx-helper">
              {current.from_feature
                ? '当前输入为前序特征。'
                : current.column
                  ? '当前输入为原始列。'
                  : '选择原始列或前序特征。'}
              {recipe.label &&
                (isWindow(current.op)
                  ? '标签只使用窗口内已知的历史值。'
                  : '本行标签不可用作特征，避免泄漏预测结果。')}
              {numericInput(current.op) && '编号按文本保留，可先做哈希编码。'}
            </small>
          )}
          {current.op === 'bucket' && (
            <Field label="等宽分桶宽度">
              <input
                type="number"
                min={0.01}
                value={current.width}
                onChange={(e) => edit({ width: +e.target.value })}
              />
            </Field>
          )}
          {isWindow(current.op) && (
            <Field
              label="观察窗（天）"
              hint={'按 ' + (recipe.user || '待选主体') + ' 聚合。包含窗口起点，不含当前及同秒事件。'}
            >
              <input
                type="number"
                min={1}
                max={3650}
                value={current.days}
                onChange={(e) => edit({ days: +e.target.value })}
              />
            </Field>
          )}
          {stats && (
            <div className="ds-checks stack">
              <div className="row">
                训练集唯一值
                <span className="spacer" />
                {stats.distinct}
              </div>
              <div className="row">
                均值
                <span className="spacer" />
                {+stats.mean.toPrecision(5)}
              </div>
              <small>
                P50 {+stats.p50.toPrecision(5)} · P95 {+stats.p95.toPrecision(5)}
              </small>
            </div>
          )}
          <Button onClick={() => inspect(-1)}>返回标签设置</Button>
        </>
      ) : active === -2 ? (
        <>
          <h2>特征矩阵</h2>
          <div>
            {nodes.length} 个输出 · {data?.rows.toLocaleString() ?? '核对中'} 行
          </div>
          <small>点击名称检查参数或调整输出顺序。当前版本将保留此列序。</small>
          {nodes.map((n, i) => (
            <Button key={i} onClick={() => inspect(i)}>
              {i + 1} {n.name || '未命名'}
              <span className="spacer" />
              <ChevronRight />
            </Button>
          ))}
          <Button onClick={() => select(1)}>查看样本</Button>
          <Button onClick={() => inspect(-1)}>返回标签设置</Button>
        </>
      ) : (
        <SampleSettings {...{ goal, recipe, snap, source, data, update, select }} />
      )}
      {issue && <small className="ds-error">{issue}</small>}
    </div>
  )
  const settings = (
    <div className="pad fx-settings" ref={properties} tabIndex={-1}>
      {!section ? (
        inspector
      ) : (
        <div className="stack fx-inspect" key={section}>
          <h2>{section === 'save' ? '保存特征版本' : '复用特征定义'}</h2>
          {section === 'save' ? (
            <>
              <Field label="版本名称">
                <input
                  disabled={busy}
                  maxLength={128}
                  value={definition.name}
                  onChange={(e) => {
                    rename(e.target.value)
                    setError('')
                  }}
                />
              </Field>
              <p>
                {snap.name} · {recipe.nodes.length} 个特征 · {data?.rows.toLocaleString() ?? '核对中'} 行
              </p>
              {data && <SplitSummary summary={data} />}
              <small>
                {hive && !sparkError
                  ? '选择 Spark 将沿用当前 Hive 快照，下一步核对模型和集群资源。'
                  : '保存会固定当前快照和转换参数，原有版本保持只读。'}
                保存后不会自动提交训练。
              </small>
              {sparkError && <small className="ds-error">Spark 训练 · {sparkError}</small>}
              {issue && <small className="ds-error">{issue}</small>}
              {error && (
                <p className="ds-error" role="alert">
                  {error}
                </p>
              )}
              <div className="stack fx-next">
                {clusterSnapshots.has(snap.id) && !sparkError && (
                  <Button
                    primary={hive}
                    disabled={busy || !data || !definition.name.trim()}
                    onClick={() => save(true)}
                  >
                    <Server />
                    保存并配置 Spark
                  </Button>
                )}
                <Button
                  primary={!hive || !!sparkError}
                  disabled={busy || !data || !definition.name.trim()}
                  onClick={() => save()}
                >
                  保存并配置模型
                  <ArrowRight />
                </Button>
              </div>
              {busy && <small role="status">正在保存并核对版本…</small>}
            </>
          ) : (
            <>
              <p>沿用选中版本的标签与算子，在当前快照重新检查字段。不会修改历史版本。</p>
              {!history.length && <p className="muted">还没有已保存的特征版本。</p>}
              {history.map((v) => (
                <Button
                  key={v.id}
                  onClick={() => {
                    update({ ...v.recipe, name: nextName(), snapshot_id: snap.id }, -1)
                    show('')
                  }}
                >
                  {v.name}
                  <span className="spacer" />
                  {v.columns.length} 个特征
                  <Copy />
                </Button>
              ))}
              <Field label="切换输入快照（重新打开草稿）">
                <Choice value={snap.id} onValueChange={(choice) => go('features', choice)}>
                  {snapshots.map((s, i) => (
                    <option key={s.id} value={s.id}>
                      {s.name} · v{snapshots.length - i}
                    </option>
                  ))}
                </Choice>
              </Field>
            </>
          )}
          <Button disabled={busy} onClick={() => inspect(active)}>
            返回编辑
          </Button>
        </div>
      )}
    </div>
  )
  return (
    <Panel
      className="fx-editor"
      sidebar={sidebar}
      toolbar={toolbar}
      inspector={settings}
      inspectorRef={inspectorRef}
      bottom={bottom}
    >
      <div className="fx-workspace">
        <div className="fx-guide" aria-label="特征流程">
          <Button onClick={() => inspect(-1)} className={active === -1 ? 'selected' : ''}>
            <Tags /> <span>{recipe.label_kind === 'none' ? '无标签' : recipe.label || '选择标签'}</span>
          </Button>
          <ChevronRight />
          <Button onClick={() => inspect(-2)} className={active !== -1 ? 'selected' : ''}>
            <Layers /> <span>{nodes.length} 个输出</span>
          </Button>
          <ChevronRight />
          <Button onClick={() => select(2)} className={issue ? 'fx-warn' : ''}>
            <Split />
            <span aria-live="polite">
              {issue ? '待调整' : data ? data.rows.toLocaleString() + ' 行样本' : '计算中'}
            </span>
          </Button>
        </div>
        <FeatureGraph
          recipe={recipe}
          active={active}
          focus={inspect}
          add={add}
          project={project}
          version={initial?.id}
          base={snap.base}
        />
      </div>
    </Panel>
  )
}
