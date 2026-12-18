import { Choice } from '../../shared/Choice'
import { useRef, useState } from 'react'
import { ArrowLeft, FolderOpen, Play, Plus, Save, Trash2, Undo2, Workflow } from 'lucide-react'
import type { FeatureVersion } from '../data/types'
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
import { SparkHistory } from '../spark/History'
import { GPUStatus } from '../spark/GPUStatus'
import { CapacityFields, ConfirmSpark, MovieLensSize } from '../spark/Submission'
import {
  draftRoute,
  matchesDraft,
  matchesPlan,
  quantity,
  root,
  route,
  usesGPU,
  type Graph,
  type Job,
  type Plan,
  type SparkDraft,
} from '../spark/model'
import { ModelLibrary } from './ModelLibrary'
import { Structure, useLayerInspector } from './Structure'
import { structure } from './architecture'
import { Settings } from './Settings'
import { TorchSettings } from './TorchSettings'
import { isTorch, sceneOnlyAtOutput } from './torch'
import { algorithm } from './catalog'
import {
  allowed,
  before,
  bindFeature,
  build,
  changeStage,
  compatibleStage,
  defaultModel,
  editEdge,
  type Transfer,
  gpuCount,
  inputRows,
  insert,
  layout,
  makeNode,
  output,
  remove,
  replaceModel,
  scope,
  shortName,
  stages,
  template,
  title,
  validateFlow,
  type Stage,
  type Step,
  type Flow,
} from './cascade'
import { CascadeCanvas } from './CascadeCanvas'
import './cascade.css'

type Props = Pick<StudioProps, 'api' | 'go' | 'notice'> & {
  initial: FeatureVersion
  versions: FeatureVersion[]
  preset?: Plan | SparkDraft
  converted?: Transfer
  back: () => void
}
type Picker = { stage: Stage; replace?: Step; model?: string }
function initialize(initial: FeatureVersion, preset?: Plan | SparkDraft): Flow {
  if (preset?.cascade) {
    const { name, version_name, feature_version } = preset.config
    return {
      name,
      feature_version,
      publicRows: preset.hive ? undefined : preset.rows,
      version_name: 'created_at' in preset ? version_name : version_name.slice(0, 24) + '-copy',
      nodes: preset.cascade.nodes,
    }
  }
  return { name: '多路推荐', version_name: 'v1', feature_version: initial.id, nodes: template(initial, true) }
}
export function CascadeEditor({ api, go, notice, initial, versions, preset, converted, back }: Props) {
  const [flow, set] = useState(() => converted?.flow ?? initialize(initial, preset))
  const [previous, keep] = useState<Flow[]>([])
  const [id, select] = useState(converted?.id ?? '')
  const [picker, choose] = useState<Picker | undefined>(() => {
    if (!converted?.pickBranch) return
    const replace = flow.nodes.find((n) => n.id === converted?.id)
    if (replace) return { stage: replace.stage, replace }
  })
  const [error, fail] = useState('')
  const [mode, wait] = useState('')
  const [plan, confirm] = useState<Plan>()
  const [library, browse] = useState(false)
  const [exit, leave] = useState(false)
  const form = useRef<HTMLFormElement>(null)
  const inspector = useRef<InspectorHandle>(null)
  const layers = useLayerInspector(form, inspector)
  const graph = useResource<Graph>(api, root, 30000)
  const drafts = useResource<{ items: SparkDraft[] }>(api, library ? root + '/drafts' : '')
  const { nodes } = flow
  const feature = versions.find((v) => v.id === flow.feature_version) ?? initial
  const current = nodes.find((n) => n.id === id)
  const last = output(nodes)
  const gpu = gpuCount(nodes)
  const busy = !!mode
  const rows = inputRows(flow, feature)
  const changed = previous.length > 0
  const hasVersion = (v: string) =>
    graph.data?.items?.some(
      (j) => j.plan.config.name === flow.name.trim() && j.plan.config.version_name === v.trim(),
    )
  let next = 1
  while (hasVersion('v' + next)) next++
  const duplicate = hasVersion(flow.version_name)
  const issue = validateFlow(flow, feature)
  function change(delta: Partial<Flow>, track = true) {
    if (busy || plan) return
    if (track) keep((v) => [...v.slice(-29), flow])
    set({ ...flow, ...delta })
    fail('')
  }
  function inspect(key: string) {
    select(key)
    window.requestAnimationFrame(() => {
      const el = form.current?.querySelector<HTMLElement>('[data-first]')
      if (el) inspector.current?.focus(el)
    })
  }
  function insertNode(stage: Stage, key: string) {
    if (nodes.length >= 12) return fail('最多可添加 12 个模型节点。')
    const n = makeNode(feature, stage, key, nodes)
    change({ nodes: insert(nodes, n) })
    inspect(n.id)
  }
  function update(n: Step, delta: Partial<Step>) {
    const replacement = { ...n, ...delta }
    if (n === last) replacement.limit = replacement.config.params.top_k
    change({ nodes: nodes.map((s) => (s === n ? replacement : s)) })
  }
  function removeNode(n: Step) {
    if (nodes.length === 1) return fail('请保留一个节点，或从编排设置重建模板。')
    change({ nodes: remove(nodes, n) })
    if (id === n.id) select('')
  }
  function replace(n: Step, key: string) {
    const updated = replaceModel(n, key, feature)
    if (updated !== n) update(n, updated)
    inspect(n.id)
  }
  function modelRule(key: string, node?: Step, stage?: Stage) {
    if (sceneOnlyAtOutput(key)) {
      if (node && node !== last) return '多场景模型仅限最终节点。请点选末节点替换。'
      if (!node && stage && nodes.some((n) => !before(n.stage, stage)))
        return '多场景模型需单独位于最后一层。请替换末节点。'
      if (!node && !stage && !last) return '请先将全部分支接入同一个最终节点。'
    }
    return allowed(key, feature)
  }
  function openModel(key: string, n?: Step) {
    const why = modelRule(key, n)
    if (why) return fail(why)
    if (n) replace(n, key)
    else if (sceneOnlyAtOutput(key) && last) choose({ model: key, stage: last.stage, replace: last })
    else choose({ model: key, stage: compatibleStage(key) })
  }
  function undo() {
    const prior = previous.at(-1)
    if (!prior) return
    set(prior)
    keep(previous.slice(0, -1))
    fail('')
  }
  async function action(kind: 'plan' | 'submit' | 'save') {
    if (busy) return
    if (!plan && !form.current?.reportValidity()) return
    wait(kind)
    fail('')
    try {
      if (kind === 'submit' && plan) {
        if (!(Date.parse(plan.expires) > Date.now())) throw Error('训练计划已过期，请返回重新预检。')
        const job = await api<Job>(root + '/runs', { plan_id: plan.id, digest: plan.digest })
        if (
          !job.id ||
          job.plan?.id !== plan.id ||
          job.plan.digest !== plan.digest ||
          !matchesPlan(job.plan, plan, feature)
        )
          throw Error('返回的任务与编排不一致，请先核对任务记录。')
        notice('混合编排已提交，可按节点查看运行状态与指标。')
        go('spark', route(job.id))
        return
      }
      const body = build(flow, feature)
      if (kind === 'save') {
        const draft = await api<SparkDraft>(root + '/drafts', body)
        if (!draft.created_at || !matchesDraft(draft, body, feature))
          throw Error('草稿与节点配置不一致，请核对已保存的编排。')
        notice('已保存混合编排草稿。')
        go('spark', draftRoute(draft.id))
        return
      }
      if (duplicate) throw Error('编排版本已存在，请在编排设置中更换版本名。')
      if (!graph.data?.enabled || graph.error)
        throw Error(graph.error || graph.data?.reason || '请检查 Spark 提交端。')
      if (gpu && !graph.data.torch?.enabled) throw Error(graph.data.torch?.reason || '请检查 GPU 运行环境。')
      const p = await api<Plan>(root + '/plans', body)
      if (!matchesPlan(p, body, feature)) throw Error('预检返回的连线、资源或模型与当前编排不一致。')
      confirm(p)
    } catch (e) {
      fail((e as Error).message)
    } finally {
      wait('')
    }
  }
  const sidebar = (
    <>
      <div className="side-title">模型库</div>
      <ModelLibrary
        current={current?.config.algorithm ?? ''}
        busy={busy}
        scope={scope}
        rule={(key) => modelRule(key, current)}
        choose={(key) => openModel(key, current)}
      />
    </>
  )
  const toolbar = (
    <>
      <IconButton label="返回单模型" onClick={() => (changed ? leave(true) : back())} disabled={busy}>
        <ArrowLeft />
      </IconButton>
      <Button disabled={busy} aria-pressed={!current} onClick={() => inspect('')}>
        <Workflow />
        编排设置
      </Button>
      <div className="fit-tools">
        <SparkHistory go={go} api={api} />
        <IconButton label="打开编排草稿" disabled={busy} onClick={() => browse(true)}>
          <FolderOpen />
        </IconButton>
        <span className="spacer" />
        <IconButton label="撤销上次编辑" disabled={busy || !changed} onClick={undo}>
          <Undo2 />
        </IconButton>
        <Button disabled={busy} busy={mode === 'save'} onClick={() => void action('save')}>
          <Save />
          保存草稿
        </Button>
      </div>
      <Button primary disabled={busy} busy={mode === 'plan'} onClick={() => void action('plan')}>
        <Play />
        Spark 预检
      </Button>
    </>
  )
  const config = current?.config
  const linked = !!current && current.stage !== 'recall'
  const edit =
    current && config
      ? {
          config,
          feature,
          linked,
          intermediate: current !== last,
          update: (delta: Partial<Step['config']['params']>) =>
            update(current, { config: { ...config, params: { ...config.params, ...delta } } }),
        }
      : undefined
  const details = (
    <form
      ref={form}
      onFocusCapture={(event) => layers.onFocus(event.target)}
      className="stack pad fit-fields"
      onSubmit={(e) => {
        e.preventDefault()
        void action('plan')
      }}
    >
      <fieldset disabled={busy}>
        {current && config && edit ? (
          <>
            <div className="row">
              <strong>
                {title[current.stage]} · {id}
              </strong>
              <span className="spacer" />
              <IconButton
                label="删除当前节点"
                disabled={nodes.length === 1}
                onClick={() => removeNode(current)}
              >
                <Trash2 />
              </IconButton>
            </div>
            <Field label="节点模型" hint={algorithm(config.algorithm).detail}>
              <Choice
                data-first
                value={config.algorithm}
                onValueChange={(choice) => replace(current, choice)}
              >
                {scope.map((g) => (
                  <optgroup key={g.key} label={g.title}>
                    {g.items.map((a) => (
                      <option value={a.key} key={a.key} disabled={!!modelRule(a.key, current)}>
                        {shortName(a.key)} · {isTorch(a.key) ? 'GPU' : 'Spark'}
                      </option>
                    ))}
                  </optgroup>
                ))}
              </Choice>
            </Field>
            <details key={current.id + config.algorithm + '-diagram'} className="fit-inspect-structure" open>
              <summary>模型结构</summary>
              <Structure
                rows={structure(config, !!feature.recipe.group)}
                selected={layers.selected}
                edit={layers.edit}
                busy={busy}
              />
            </details>
            <Field label="节点名称">
              <input
                value={config.name}
                maxLength={40}
                required
                onChange={(e) => update(current, { config: { ...config, name: e.target.value } })}
              />
            </Field>
            <div className="fit-pair">
              <Field label="节点环节">
                <Choice
                  title="更改后自动衔接相邻环节，可撤销"
                  value={current.stage}
                  onValueChange={(choice) => change({ nodes: changeStage(nodes, current, choice as Stage) })}
                >
                  {stages.map((s) => (
                    <option
                      value={s}
                      key={s}
                      disabled={
                        sceneOnlyAtOutput(config.algorithm) &&
                        nodes.some((n) => n !== current && !before(n.stage, s))
                      }
                    >
                      {title[s]}
                    </option>
                  ))}
                </Choice>
              </Field>
              <Field label="节点版本">
                <input
                  value={config.version_name}
                  maxLength={32}
                  required
                  onChange={(e) => update(current, { config: { ...config, version_name: e.target.value } })}
                />
              </Field>
            </div>
            {linked && (
              <div className="fit-checks">
                <strong>上游候选</strong>
                {nodes
                  .filter((s) => before(s.stage, current.stage))
                  .map((s) => (
                    <label key={s.id}>
                      <input
                        type="checkbox"
                        checked={current.inputs.includes(s.id)}
                        onChange={(e) =>
                          change({ nodes: editEdge(nodes, s.id, current.id, e.target.checked) })
                        }
                      />
                      {title[s.stage]} · {s.id} · {shortName(s.config.algorithm)}
                    </label>
                  ))}
                <small>
                  {current.inputs.length
                    ? '推理时按各路权重融合名次并去重，再截取候选池。'
                    : '请连接至少一个上游节点。'}
                </small>
              </div>
            )}
            {current === last ? (
              <>
                <b>最终输出 · Top {current.limit}</b>
                <Field
                  label="多样性系数"
                  hint={
                    feature.recipe.group
                      ? '0 不调整排序，越大越偏向不同物品组。'
                      : '未配置物品分组，不能启用多样性。'
                  }
                >
                  <input
                    type="number"
                    min={0}
                    max={1}
                    step="any"
                    required
                    disabled={!feature.recipe.group}
                    value={Number.isFinite(current.diversity) ? current.diversity : ''}
                    onChange={(e) => update(current, { diversity: e.target.valueAsNumber })}
                  />
                </Field>
              </>
            ) : (
              <>
                <div className="fit-pair">
                  <Field label="输出候选上限">
                    <input
                      type="number"
                      required
                      min={1}
                      max={config.params.pool}
                      value={Number.isFinite(current.limit) ? current.limit : ''}
                      onChange={(e) => update(current, { limit: e.target.valueAsNumber })}
                    />
                  </Field>
                  <Field label="融合权重">
                    <input
                      type="number"
                      required
                      min={0.01}
                      max={100}
                      step="any"
                      value={Number.isFinite(current.weight) ? current.weight : ''}
                      onChange={(e) => update(current, { weight: e.target.valueAsNumber })}
                    />
                  </Field>
                </div>
                <small>输出候选数用于下游推理。评估 Top K 和每类上限只用于此节点的独立评估。</small>
              </>
            )}
            <details key={current.id + '-budget'} open>
              <summary>训练资源</summary>
              {isTorch(config.algorithm) && (
                <GPUStatus
                  graph={graph.data}
                  error={graph.error}
                  refresh={graph.refresh}
                  llm={config.algorithm === 'torch_llm4rec'}
                />
              )}
              <CapacityFields
                resources={{
                  rows,
                  executors: current.executors,
                  cores: current.cores,
                  memory_mb: current.memory_mb,
                }}
                hive={!!feature.hive}
                torch={isTorch(config.algorithm)}
                fixed
                change={({ executors, cores, memory_mb }) => update(current, { executors, cores, memory_mb })}
                graph={graph.data}
                error={graph.error}
                go={go}
              />
            </details>
            {isTorch(config.algorithm) ? (
              <TorchSettings key={id + config.algorithm} {...edit} versions={versions} />
            ) : (
              <Settings key={id + config.algorithm} {...edit} spark />
            )}
          </>
        ) : (
          <>
            <h2>
              <Workflow size={16} />
              混合编排
            </h2>
            <Field label="编排名称">
              <input
                data-first
                required
                maxLength={40}
                value={flow.name}
                onChange={(e) => change({ name: e.target.value })}
              />
            </Field>
            <Field label="编排版本名">
              <input
                required
                maxLength={32}
                value={flow.version_name}
                onChange={(e) => change({ version_name: e.target.value })}
              />
            </Field>
            {duplicate && (
              <div className="row">
                <small>该版本已存在</small>
                <Button onClick={() => change({ version_name: 'v' + next })}>使用 v{next}</Button>
              </div>
            )}
            <Field
              label="特征版本"
              hint={quantity(rows) + ' 行 · ' + feature.columns.length + ' 列 · 各节点独立拟合'}
            >
              <Choice
                value={feature.id}
                onValueChange={(choice) => {
                  const next = versions.find((v) => v.id === choice)
                  if (next) change({ feature_version: next.id, nodes: bindFeature(nodes, next) })
                }}
              >
                {versions.map((v) => (
                  <option key={v.id} value={v.id} disabled={!v.recommendation}>
                    {v.name}
                    {v.recommendation ? '' : ' · 缺少推荐字段'}
                  </option>
                ))}
              </Choice>
            </Field>
            {!feature.recommendation && (
              <Button onClick={() => go('features', feature.id)}>配置推荐特征</Button>
            )}
            {!feature.hive &&
              (gpu ? (
                <small>含 GPU 模型时仅使用原始 10 万行 MovieLens 数据。</small>
              ) : (
                <MovieLensSize rows={rows} change={(publicRows) => change({ publicRows })} />
              ))}
            <div className="fit-checks">
              <b>执行顺序 · {nodes.length} 个节点</b>
              {nodes.map((n) => (
                <Button key={n.id} className="flow-index" onClick={() => inspect(n.id)}>
                  <span>
                    {title[n.stage]} · {n.id}
                  </span>{' '}
                  {shortName(n.config.algorithm)}
                  <span className="spacer" />
                  <small>{isTorch(n.config.algorithm) ? 'GPU' : 'Spark'}</small>
                </Button>
              ))}
            </div>
            {gpu > 0 && (
              <GPUStatus
                graph={graph.data}
                error={graph.error}
                refresh={graph.refresh}
                llm={nodes.some((n) => n.config.algorithm === 'torch_llm4rec')}
              />
            )}
            <small>
              各节点在同一批特征上独立训练。审批后，候选按画布连线依次传递，最终输出可发布和交付至 Hive。
            </small>
            <div className="row">
              <Button onClick={() => change({ nodes: template(feature, true) })}>混合模板</Button>
              <Button onClick={() => change({ nodes: template(feature, false) })}>纯 Spark 模板</Button>
            </div>
            <small>应用模板将替换全部节点和连线，可撤销。</small>
          </>
        )}
        {issue && <small role="status">{issue}</small>}
      </fieldset>
    </form>
  )
  return (
    <Panel
      className="fit-panel"
      sidebar={sidebar}
      toolbar={toolbar}
      inspector={details}
      inspectorRef={inspector}
    >
      {error && !plan && (
        <div className="fit-alert" role="alert">
          {error}
          <Button onClick={() => fail('')}>关闭</Button>
        </div>
      )}
      <CascadeCanvas
        steps={nodes}
        feature={feature.name}
        selected={current}
        inspect={inspect}
        busy={busy}
        add={(stage) => choose({ stage })}
        pick={(n) => choose({ stage: n.stage, replace: n })}
        drop={openModel}
        change={(nodes, track) => change({ nodes }, track)}
        issue={fail}
        remove={removeNode}
        reset={() => change({ nodes: layout(nodes) })}
      />
      {picker && (
        <Modal title={picker.replace ? '选择节点模型' : '添加模型节点'} wide close={() => choose(undefined)}>
          <div className="fit-picker">
            {picker.model && picker.replace ? (
              <div className="stack">
                <h3>替换最终节点</h3>
                <p>
                  {picker.replace.config.name} → {shortName(picker.model)}
                </p>
                <small>{algorithm(picker.model).detail}</small>
                <Button
                  primary
                  onClick={() => {
                    replace(picker.replace!, picker.model!)
                    choose(undefined)
                  }}
                >
                  替换并配置
                </Button>
              </div>
            ) : picker.model ? (
              <div className="stack">
                <h3>{shortName(picker.model)}</h3>
                <Field label="加入环节">
                  <Choice
                    value={picker.stage}
                    onValueChange={(choice) => choose({ ...picker, stage: choice as Stage })}
                  >
                    {stages.map((s) => (
                      <option value={s} key={s}>
                        {title[s]}
                      </option>
                    ))}
                  </Choice>
                </Field>
                <Button
                  primary
                  onClick={() => {
                    insertNode(picker.stage, picker.model!)
                    choose(undefined)
                  }}
                >
                  <Plus />
                  添加节点
                </Button>
              </div>
            ) : (
              <>
                <b>
                  {title[picker.stage]}
                  {picker.replace ? ' · ' + picker.replace.id : ' · 选择模型'}
                </b>
                <small>节点只在推理时接收上游候选。更换模型保留节点资源、版本和连线。</small>
                <ModelLibrary
                  current={picker.replace?.config.algorithm ?? defaultModel[picker.stage]}
                  dialog
                  busy={busy}
                  scope={scope}
                  rule={(key) => modelRule(key, picker.replace, picker.stage)}
                  choose={(key) => {
                    if (picker.replace) replace(picker.replace, key)
                    else insertNode(picker.stage, key)
                    choose(undefined)
                  }}
                />
              </>
            )}
          </div>
        </Modal>
      )}
      {library && (
        <Modal title="混合编排草稿" close={() => browse(false)}>
          <div className="stack">
            {drafts.error && <p role="alert">{drafts.error}</p>}
            {drafts.loading ? (
              <small>正在加载…</small>
            ) : (
              !drafts.data?.items?.some((d) => d.cascade) && <small>尚未保存编排。</small>
            )}
            {drafts.data?.items
              ?.filter((d) => d.cascade)
              .map((d) => (
                <Button
                  key={d.id}
                  onClick={() => {
                    browse(false)
                    go('spark', draftRoute(d.id))
                  }}
                >
                  {d.config.name} · {d.config.version_name} · {d.cascade?.nodes.length} 个节点
                  {usesGPU(d) && ' · GPU'}
                  <span className="spacer" />
                  {new Date(d.created_at).toLocaleString()}
                </Button>
              ))}
          </div>
        </Modal>
      )}
      {exit && (
        <Modal title="返回单模型" close={() => leave(false)}>
          <div className="stack">
            <p>离开后将丢弃未保存的编排修改。</p>
            <div className="row">
              <Button onClick={() => leave(false)}>继续编辑</Button>
              <Button danger onClick={back}>
                放弃修改并返回
              </Button>
            </div>
          </div>
        </Modal>
      )}
      {plan && (
        <ConfirmSpark
          plan={plan}
          jobs={graph.data?.items}
          error={error}
          busy={busy}
          submit={() => void action('submit')}
          close={() => {
            confirm(undefined)
            fail('')
          }}
        />
      )}
    </Panel>
  )
}
