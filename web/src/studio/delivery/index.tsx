import { Choice } from '../../shared/Choice'
import { useEffect, useRef, useState, type RefObject } from 'react'
import {
  CircleCheck,
  Cpu,
  Database,
  File,
  GripVertical,
  Plus,
  Redo2,
  Search,
  Shuffle,
  Undo2,
  Cable,
  ArrowRight,
  BookOpenCheck,
  Layers,
} from 'lucide-react'
import {
  Button,
  Field,
  IconButton,
  Modal,
  Panel,
  useResource,
  type InspectorHandle,
  type StudioProps,
} from '../ui'
import type { Run } from '../trainer/types'
import { Graph, glyphs } from './graph'
import { ClusterDelivery, DeliveryMode, ModelPicker } from './ModelPicker'
import { ActionLabel, Indicator } from '../Motion'
import { blank, algorithms, editable, tasks, type Plan, type Release, type Releases } from './types'
import { Publication, Preview } from './publication'
import './delivery.css'
export { Reports } from './reports'

type Edit = (change: Partial<Plan>) => void
function SourceLibrary({
  runs,
  plan,
  add,
  go,
}: {
  runs: Run[]
  plan: Plan
  add: (id: string) => void
  go: StudioProps['go']
}) {
  const [q, search] = useState('')
  return (
    <>
      <h2 className="side-title">节点库</h2>
      <div className="dlv-search">
        <Search size={15} />
        <input
          type="search"
          value={q}
          onChange={(e) => search(e.target.value)}
          placeholder="搜索节点"
          aria-label="搜索节点"
        />
      </div>
      <details open className="dlv-set">
        <summary>已批准本机模型</summary>
        {runs.length === 0 && <p className="muted">暂无可用版本</p>}
        {runs
          .filter((x) =>
            (x.name + x.version_name + algorithms[x.algorithm]).toLowerCase().includes(q.toLowerCase()),
          )
          .map((x) => {
            const Icon = glyphs[x.algorithm] || Cpu
            return (
              <button
                type="button"
                key={x.id}
                className={'dlv-pick ' + (plan.run_ids.includes(x.id) ? 'exists' : '')}
                draggable
                onDragStart={(e) => {
                  e.dataTransfer.setData('application/readyrec-version', x.id)
                  e.dataTransfer.effectAllowed = 'copy'
                }}
                title={x.name + ' · ' + x.version_name}
                onClick={() => add(x.id)}
              >
                <GripVertical size={14} />
                <Icon size={16} />
                <span>
                  {x.name} · {x.version_name}
                </span>
              </button>
            )
          })}
        <button type="button" className="dlv-pick" onClick={() => go('versions')}>
          <BookOpenCheck size={16} />
          模型仓库
          <ArrowRight size={14} />
        </button>
      </details>
      {[
        {
          name: '排序与策略',
          nodes: [
            ['merge', '候选合并', Layers],
            ['mmr', '多样性重排', Shuffle],
          ] as const,
        },
        {
          name: '输出',
          nodes: [
            ['file', '文件', File],
            ['api', 'API 服务', Cable],
            ['hive', 'Hive 表', Database],
          ] as const,
        },
      ].map(({ name, nodes }) => (
        <details open className="dlv-set" key={name}>
          <summary>{name}</summary>
          {nodes
            .filter(([, title]) => title.includes(q))
            .map(([id, title, Icon]) => (
              <button
                key={id}
                type="button"
                className="dlv-pick"
                draggable={id !== 'hive'}
                onDragStart={(e) => {
                  e.dataTransfer.setData('application/readyrec-version', id)
                  e.dataTransfer.effectAllowed = 'copy'
                }}
                onClick={() => add(id)}
              >
                {id !== 'hive' && <GripVertical size={14} />}
                <Icon size={16} />
                {title}
                {id === 'hive' && <ArrowRight size={14} />}
              </button>
            ))}
        </details>
      ))}
    </>
  )
}

function RangeControl({ value, onChange }: { value: number; onChange: (v: number) => void }) {
  return (
    <div className="dlv-weight">
      <div>
        <input
          type="range"
          style={{ '--fill': value * 100 + '%' } as React.CSSProperties}
          aria-label="多样性权重"
          min={0}
          max={1}
          step={0.01}
          value={value}
          onChange={(e) => onChange(+e.target.value)}
        />
        <output style={{ left: 'clamp(22px,' + value * 100 + '%,calc(100% - 22px))' }}>
          {value.toFixed(2)}
        </output>
      </div>
      <span>{value.toFixed(2)}</span>
    </div>
  )
}
function Inspector({
  heading,
  selected,
  plan,
  runs,
  all,
  set,
  pick,
  go,
  preview,
  busy,
}: {
  heading: RefObject<HTMLHeadingElement | null>
  selected: string
  plan: Plan
  runs: Run[]
  all: Run[]
  set: Edit
  pick: (s: string) => void
  go: StudioProps['go']
  preview: () => void
  busy: boolean
}) {
  const [io, showIO] = useState(false)
  const run = runs.find((x) => x.id === selected)
  const title =
    run?.name ||
    (
      {
        mmr: '多样性重排',
        file: '文件输出',
        api: 'API 服务',
        merge: '候选合并',
        hive: 'Hive 表',
        parts: '候选合并',
      } as Record<string, string>
    )[selected] ||
    algorithms[selected.slice(5)] ||
    '发布设置'
  const Icon = glyphs[run?.algorithm || selected] || Cpu
  const rec = runs[0]?.task === 'recommendation'
  if (selected === 'hive') {
    return (
      <>
        <h2 className="side-title" tabIndex={-1} ref={heading}>
          <Database size={16} /> Hive 表
        </h2>
        <div className="pad stack">
          <p>Hive 交付在原集群任务中完成。本机画布只处理文件和在线查询，草稿会保留在浏览器中。</p>
          <Button primary onClick={() => go('deploy', 'cluster')}>
            <ActionLabel>选择集群任务</ActionLabel>
          </Button>
          <strong>还没有集群模型？</strong>
          <small>
            可用「{runs[0].feature_name || runs[0].feature_version}」配置 Spark 训练，再审批和推理。
          </small>
          <Button onClick={() => go('spark', 'graph-feature-' + runs[0].feature_version)}>
            用当前特征配置集群训练
          </Button>
          <Button onClick={() => pick('file')}>返回本机文件设置</Button>
        </div>
      </>
    )
  }
  return (
    <>
      <h2 className="side-title" tabIndex={-1} ref={heading}>
        <Icon size={16} />
        {title}
      </h2>
      <div className="tabs dlv-tabs">
        <Indicator value={Number(io)} />
        <button aria-pressed={!io} className={!io ? 'active' : ''} onClick={() => showIO(false)}>
          参数设置
        </button>
        <button aria-pressed={io} className={io ? 'active' : ''} onClick={() => showIO(true)}>
          输入输出
        </button>
      </div>
      <div className="pad stack">
        {io ? (
          <>
            <strong>输入模型</strong>
            {runs.map((x) => (
              <div className="stack dlv-detail" key={x.id}>
                <span>
                  {x.name} · {x.version_name}
                </span>
                <small>
                  {x.feature_name} · {tasks[x.task]}
                </small>
              </div>
            ))}
            <strong>输出契约</strong>
            <p>
              {rec ? '按主体和排名输出唯一物品、分数、推荐理由。' : '按样本编号输出分值、算法与发布代次。'}
            </p>
            <p className="muted">应用训练时冻结的预测快照。需要新数据时，请先在模型仓库回放和核对。</p>
            <Button onClick={preview} busy={busy}>
              运行批次并预览
            </Button>
          </>
        ) : (
          <>
            {selected === 'mmr' && rec ? (
              <>
                <Field label="上游模型">
                  <Choice
                    value={runs.length > 1 ? 'merge' : runs[0].id}
                    onValueChange={(choice) => set({ run_ids: [choice] })}
                  >
                    {runs.length > 1 && (
                      <option value="merge" disabled>
                        候选合并 · {runs.length} 路
                      </option>
                    )}
                    {all
                      .filter((x) => x.task === 'recommendation')
                      .map((x) => (
                        <option key={x.id} value={x.id}>
                          {x.name} · {x.version_name}
                        </option>
                      ))}
                  </Choice>
                </Field>
                <Field label="返回数量 Top K">
                  <input
                    type="number"
                    min={1}
                    max={100}
                    value={plan.top_k}
                    onChange={(e) => set({ top_k: +e.target.value })}
                  />
                </Field>
                <span>多样性权重</span>
                <RangeControl value={plan.diversity} onChange={(diversity) => set({ diversity })} />
                <Field label="每类上限" hint="0 权重保持原有排序，只执行去重和分组限制。">
                  <input
                    type="number"
                    min={1}
                    max={100}
                    value={plan.group_limit}
                    onChange={(e) => set({ group_limit: +e.target.value })}
                  />
                </Field>
              </>
            ) : selected === 'file' ? (
              <>
                <Field label="文件格式">
                  <Choice
                    value={plan.format}
                    onValueChange={(choice) => set({ format: choice as Plan['format'] })}
                  >
                    {['csv', 'xlsx', 'parquet', 'txt'].map((f) => (
                      <option value={f} key={f}>
                        {f.toUpperCase()}
                        {f === 'txt' ? ' · 制表符' : ''}
                      </option>
                    ))}
                  </Choice>
                </Field>
                <Field label="文件名" hint={plan.filename + '.' + plan.format}>
                  <input
                    value={plan.filename}
                    maxLength={80}
                    onChange={(e) => set({ filename: e.target.value })}
                  />
                </Field>
                <p className="muted">每次交付保留独立回执。请在发布后确认写入，再下载文件。</p>
              </>
            ) : selected === 'api' ? (
              <p className="muted">发布后可生成服务密钥，在本机按主体查询或订阅 SSE 事件。</p>
            ) : selected === 'merge' ? (
              <>
                <p>将多个相同特征版本的候选按物品合并，按各路倒数排名之和排序。</p>
                {runs.map((x) => (
                  <button type="button" className="dlv-pick" key={x.id} onClick={() => pick(x.id)}>
                    {x.name} · {x.version_name}
                  </button>
                ))}
                {runs.length < 2 && <p className="muted">从左侧拖入第二个推荐模型即可自动融合。</p>}
              </>
            ) : run ? (
              <>
                <Field label="模型版本">
                  <Choice
                    value={run.id}
                    onValueChange={(next) => {
                      set({ run_ids: plan.run_ids.map((id) => (id === run.id ? next : id)) })
                      pick(next)
                    }}
                  >
                    {all
                      .filter(
                        (x) =>
                          x.id === run.id ||
                          (!plan.run_ids.includes(x.id) &&
                            x.task === run.task &&
                            x.feature_version === run.feature_version),
                      )
                      .map((x) => (
                        <option key={x.id} value={x.id}>
                          {x.name} · {x.version_name}
                        </option>
                      ))}
                  </Choice>
                </Field>
                <p>
                  {algorithms[run.algorithm]} · {run.feature_name}
                </p>
                <Button onClick={() => go('versions', run.id)}>查看模型版本</Button>
                {runs.length > 1 && (
                  <Button
                    onClick={() => {
                      set({ run_ids: plan.run_ids.filter((x) => x !== run.id) })
                      pick('mmr')
                    }}
                  >
                    移除此分支
                  </Button>
                )}
              </>
            ) : (
              <p className="muted">该节点属于已批准模型的固定策略。修改后需要重新训练和审批。</p>
            )}
            <strong>发布设置</strong>
            <Field label="名称">
              <input maxLength={100} value={plan.name} onChange={(e) => set({ name: e.target.value })} />
            </Field>
            <Field label="场景">
              <input maxLength={40} value={plan.scene} onChange={(e) => set({ scene: e.target.value })} />
            </Field>
            <div className="dlv-output-options" role="group" aria-label="推理结果交付方式">
              <Indicator value={Number(plan.online)} />
              <button
                type="button"
                aria-pressed={!plan.online}
                onClick={() => {
                  if (plan.online) set({ online: false })
                  if (selected === 'api') pick('file')
                }}
              >
                仅离线文件
              </button>
              <button
                type="button"
                aria-pressed={plan.online}
                onClick={() => {
                  if (!plan.online) set({ online: true })
                }}
              >
                离线文件 + 在线查询
              </button>
            </div>
            <small className="muted">
              {plan.online
                ? 'HTTP 和 SSE 读取本次离线批量推理的预计算结果。发布后需单独生成服务密钥。'
                : '发布后点击「交付文件」写入项目目录，核对回执后即可下载。'}
            </small>
            <button className="dlv-pick" onClick={() => pick('file')}>
              <File size={15} />
              <span>
                {plan.filename}.{plan.format}
              </span>
              <ArrowRight size={14} />
            </button>
            <Button onClick={preview} busy={busy}>
              预检并预览
            </Button>
          </>
        )}
      </div>
    </>
  )
}

function draft(key: string, all: Run[], forced: string) {
  const latest = all.find((x) => x.id === forced) || all[0]
  try {
    const value: Plan = JSON.parse(localStorage.getItem(key) || 'null')
    if (
      value &&
      Array.isArray(value.run_ids) &&
      value.run_ids.length &&
      value.run_ids.every((id) => all.some((x) => x.id === id)) &&
      (!forced || value.run_ids.includes(forced))
    )
      return value
  } catch {
    /* Discard unreadable browser-only drafts. */
  }
  return blank(latest)
}

function Workspace(props: StudioProps & { versions: Run[]; releases: Releases; refresh: () => void }) {
  const { versions: all, go, api, notice, project, releases, refresh, id } = props
  const key = 'rr.pub.draft.' + project
  const [plan, setPlan] = useState<Plan>(() => draft(key, all, all.some((run) => run.id === id) ? id : ''))
  const [saved, changeSave] = useState(true)
  const inspector = useRef<InspectorHandle>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  const [history, setHistory] = useState<Plan[]>([])
  const [future, setFuture] = useState<Plan[]>([])
  const runs = plan.run_ids.flatMap((id) => all.filter((v) => v.id === id))
  const [selected, pick] = useState(runs[0]?.task === 'recommendation' ? 'mmr' : 'file')
  const [modal, open] = useState<'' | 'add' | 'batch'>('')
  const [created, validated] = useState<Release>()
  const [current, view] = useState<string>(() =>
    all.some((x) => x.id === id) || releases.items.length === 0
      ? ''
      : releases.items.find((x) => x.id === id)?.id || releases.items[0].id,
  )
  const [busy, setBusy] = useState(false)
  const actual =
    releases.items.find((x) => x.id === current) || (created?.id === current ? created : undefined)
  const [error, setError] = useState('')
  function inspectRelease(releaseId: string) {
    view(releaseId)
    if (releaseId !== id) go('deploy', releaseId)
  }
  function inspectNode(node: string) {
    pick(node)
    if (window.innerWidth >= 1024) return
    inspector.current?.revealCanvas()
    window.requestAnimationFrame(() => {
      if (heading.current) inspector.current?.focus(heading.current)
    })
  }
  useEffect(() => {
    if (!plan.run_ids.length) return
    try {
      localStorage.setItem(key, JSON.stringify(plan))
      changeSave(true)
    } catch {
      changeSave(false)
    }
  }, [key, plan])
  useEffect(() => {
    if (actual || modal || busy) return
    function keydown(e: KeyboardEvent) {
      const focused = e.target
      if (
        e.isComposing ||
        !(e.metaKey || e.ctrlKey) ||
        e.altKey ||
        e.key.toLowerCase() !== 'z' ||
        (focused instanceof HTMLElement &&
          focused.closest('input, textarea, [role=combobox], [role=option], [contenteditable=true], dialog'))
      )
        return
      e.preventDefault()
      if (e.shiftKey && future.length) {
        setHistory([...history, plan])
        setPlan(future[0])
        setFuture(future.slice(1))
      } else if (!e.shiftKey && history.length) {
        setFuture([plan, ...future])
        setPlan(history[history.length - 1])
        setHistory(history.slice(0, -1))
      }
    }
    window.addEventListener('keydown', keydown)
    return () => window.removeEventListener('keydown', keydown)
  }, [actual, modal, busy, future, history, plan])
  function change(v: Partial<Plan>) {
    setHistory((prev) => [...prev.slice(-49), plan])
    setFuture([])
    setPlan({ ...plan, ...v })
    setError('')
  }
  function add(item: string) {
    open('')
    if (['file', 'mmr', 'api', 'merge', 'hive'].includes(item)) {
      if (item === 'api' && !plan.online) change({ online: true })
      if (!['mmr', 'merge'].includes(item) || runs[0]?.task === 'recommendation') inspectNode(item)
      else notice('该策略需要推荐模型')
      return
    }
    const model = all.find((x) => x.id === item)
    if (!model) return
    if (!plan.run_ids.includes(item)) {
      if (!runs.length) {
        change(blank(model))
      } else if (
        model.feature_version !== runs[0].feature_version ||
        model.task !== 'recommendation' ||
        runs[0].task !== 'recommendation'
      ) {
        notice('仅可合并相同特征版本的推荐模型。切换其他模型请点击“选择模型版本”。')
        return
      } else if (runs.length >= 6) {
        notice('最多合并 6 路候选')
        return
      } else change({ run_ids: [...plan.run_ids, item] })
    }
    inspectNode(item)
  }
  async function batch(previewOnly: boolean) {
    if (
      !plan.name.trim() ||
      !/^[a-zA-Z][a-zA-Z0-9_-]{0,39}$/.test(plan.scene) ||
      !/^[a-zA-Z0-9一-龥][a-zA-Z0-9一-龥_-]{0,79}$/.test(plan.filename) ||
      plan.top_k < 1 ||
      plan.top_k > 100 ||
      plan.group_limit < 1 ||
      plan.group_limit > 100 ||
      runs.length !== plan.run_ids.length ||
      !runs.length
    ) {
      setError('请确认名称、场景、文件、模型与策略参数。场景以英文字母开头，文件名不含扩展名。')
      return
    }
    if (previewOnly) {
      notice('配置完整，发布预检将核验工件、实际名次和覆盖情况。')
      return
    }
    setBusy(true)
    setError('')
    try {
      const draft = await api<Release>('/releases', plan)
      const result = await api<Release>('/releases/' + draft.id + '/validate', {})
      validated(result)
      open('batch')
    } catch (e) {
      setError((e as Error).message)
    } finally {
      refresh()
      setBusy(false)
    }
  }
  const list = <SourceLibrary runs={all} add={add} plan={plan} go={go} />
  const modelPicker = (
    <ModelPicker
      api={api}
      go={go}
      runs={all}
      selected={plan.run_ids}
      inline={!actual && !runs.length}
      choose={(run) => {
        if (!plan.run_ids.includes(run.id)) change(blank(run))
        view('')
        pick(run.id)
      }}
    />
  )
  const picker = (
    <>
      <DeliveryMode go={go} />
      {modelPicker}
    </>
  )
  if (actual)
    return (
      <Publication
        {...props}
        picker={picker}
        versions={all}
        release={actual}
        select={inspectRelease}
        edit={(x) => {
          if (x) {
            change(editable(x))
            pick(x.sources?.[0]?.task === 'recommendation' ? 'mmr' : 'file')
          }
          view('')
        }}
      />
    )
  if (!runs.length)
    return (
      <Panel toolbar={<DeliveryMode go={go} />}>
        <div className="dlv-content stack dlv-entry">
          <h2>选择已批准的模型版本</h2>
          {modelPicker}
        </div>
      </Panel>
    )
  return (
    <Panel
      className="dlv-page"
      inspectorRef={inspector}
      sidebar={list}
      toolbar={
        <>
          {picker}
          <Button onClick={() => open('add')}>
            <Plus size={15} />
            添加节点
          </Button>
          <IconButton
            label="撤销"
            disabled={!history.length}
            onClick={() => {
              setFuture([plan, ...future])
              setPlan(history[history.length - 1])
              setHistory(history.slice(0, -1))
            }}
          >
            <Undo2 />
          </IconButton>
          <IconButton
            label="重做"
            disabled={!future.length}
            onClick={() => {
              setHistory([...history, plan])
              setPlan(future[0])
              setFuture(future.slice(1))
            }}
          >
            <Redo2 />
          </IconButton>
          <span className="muted row dlv-save">
            <CircleCheck size={14} />
            {saved ? '本机草稿' : '待保存'}
          </span>
          <span className="spacer" />
          {releases.items.length > 0 && (
            <Button onClick={() => inspectRelease(releases.items[0].id)}>发布记录</Button>
          )}
          {selected === 'hive' ? (
            <Button primary onClick={() => go('deploy', 'cluster')}>
              <ActionLabel>打开集群待办</ActionLabel>
            </Button>
          ) : (
            <>
              <Button onClick={() => batch(true)}>检查配置</Button>
              <Button primary busy={busy} onClick={() => batch(false)}>
                <ActionLabel>发布预检</ActionLabel>
              </Button>
            </>
          )}
        </>
      }
      inspector={
        <Inspector
          heading={heading}
          key={selected}
          selected={selected}
          runs={runs}
          all={all}
          plan={plan}
          set={change}
          pick={pick}
          go={go}
          preview={() => batch(false)}
          busy={busy}
        />
      }
    >
      {error && (
        <div className="dlv-alert" role="alert">
          {error}
        </div>
      )}
      <Graph plan={plan} runs={runs} selected={selected} pick={inspectNode} onAdd={add} project={project} />
      {modal === 'add' && (
        <Modal title="添加节点" close={() => open('')}>
          {list}
        </Modal>
      )}
      {modal === 'batch' && created && (
        <Modal title="发布预检通过" close={() => open('')} wide>
          <div className="stack">
            <p>
              {created.name} · {created.subjects} 个主体 · {created.rows} 行 · 空结果 {created.empty} 个
            </p>
            <Preview api={api} path={'/releases/' + created.id + '/preview'} />
            <p className="muted">本次推理结果已封存。下一步提交审核，批准后再确认发布和交付文件。</p>
            <div className="row">
              <Button onClick={() => open('')}>返回编辑</Button>
              <span className="spacer" />
              <Button
                primary
                onClick={() => {
                  open('')
                  inspectRelease(created.id)
                }}
              >
                核对与发布 <ArrowRight size={14} />
              </Button>
            </div>
          </div>
        </Modal>
      )}
    </Panel>
  )
}

export function Deploy(props: StudioProps) {
  if (props.id === 'cluster') return <ClusterDelivery {...props} />
  return <LocalDelivery {...props} />
}

function LocalDelivery(props: StudioProps) {
  const runs = useResource<{ items: Run[] }>(props.api, '/runs', 10000)
  const releases = useResource<Releases>(props.api, '/releases', 5000)
  if (runs.error || releases.error)
    return (
      <div className="pad stack" role="alert">
        {runs.error || releases.error}
        <Button onClick={() => props.go('deploy', 'cluster')}>查看集群待办</Button>
        <Button
          onClick={() => {
            runs.refresh()
            releases.refresh()
          }}
        >
          重试
        </Button>
      </div>
    )
  if (!runs.data || !releases.data)
    return (
      <div className="pad muted" role="status">
        正在核对版本…
      </div>
    )
  const versions = runs.data.items.filter(
    (x) => x.approved && x.state === 'succeeded' && x.task !== 'selection',
  )
  if (
    props.id &&
    !versions.some((v) => v.id === props.id) &&
    !releases.data.items.some((v) => v.id === props.id)
  ) {
    const run = runs.data.items.find((item) => item.id === props.id)
    return (
      <Panel toolbar={<DeliveryMode go={props.go} />}>
        <div className="dlv-content stack dlv-entry">
          <h2>无法打开指定版本</h2>
          <p role="alert">
            {!run
              ? '当前项目中找不到指定的模型或发布记录。'
              : run.task === 'selection'
                ? '筛选任务只输出字段报告，无法交付预测结果。'
                : run.state !== 'succeeded'
                  ? '训练尚未成功，请先查看实验状态。'
                  : '该模型当前没有发布授权，请在模型仓库核对审批状态。'}
          </p>
          <div className="row">
            {run && (
              <Button
                primary
                onClick={() => props.go(run.state === 'succeeded' ? 'versions' : 'experiments', run.id)}
              >
                {run.name} · {run.version_name}
              </Button>
            )}
            <Button onClick={() => props.go('deploy')}>返回部署与推理</Button>
          </div>
        </div>
      </Panel>
    )
  }
  return (
    <Workspace
      {...props}
      key={props.project + props.id}
      versions={versions}
      releases={releases.data}
      refresh={releases.refresh}
    />
  )
}
