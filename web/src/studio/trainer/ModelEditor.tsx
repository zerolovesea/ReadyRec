import { Choice } from '../../shared/Choice'
import { useMemo, useRef, useState } from 'react'
import {
  Copy,
  FolderOpen,
  RotateCcw,
  Save,
  Server,
  ArrowRight,
  BookOpen,
  ListFilter,
  Database,
  Layers,
  RefreshCw,
  X,
  Workflow,
} from 'lucide-react'
import { type StudioProps, type InspectorHandle, Panel, Button, IconButton, Field, useResource } from '../ui'
import { ActionLabel, Indicator } from '../Motion'
import type { FeatureVersion } from '../data/types'
import type { Config, Params, Plan, Run } from './types'
import {
  algorithm,
  catalog,
  neural,
  newConfig,
  nextVersion,
  requirements,
  routeKeys,
  multiRoute,
} from './catalog'
import { TrainingGraph, type Step } from './TrainingGraph'
import { LayerNavigator, useLayerInspector } from './Structure'
import { structure, type Parameter } from './architecture'
import { Settings } from './Settings'
import { TorchSettings } from './TorchSettings'
import { defaultTorch, isTorch } from './torch'
import { intents, modelIntentRoute, readModelIntent } from './intents'
import { ModelLibrary, NodePicker, environments, modelGroups, modelStage } from './ModelLibrary'
import { GPUStatus } from '../spark/GPUStatus'
import { CascadeEditor } from './CascadeEditor'
import { fromBranches, fromTorch, type Transfer } from './cascade'
import './trainer.css'
import { SparkHistory } from '../spark/History'
import { CapacityFields, ConfirmSpark } from '../spark/Submission'
import {
  initial as resourceDefault,
  matchesDraft,
  draftRoute,
  matchesPlan,
  proposal,
  resourceText,
  root,
  route,
  sparkConfig,
  sparkReason,
  type Graph,
  type Job,
  type Plan as SparkPlan,
  type Resources,
  type SparkDraft,
} from '../spark/model'
import { TrainingHistory } from './TrainingHistory'
import { ConfirmTraining } from './ConfirmTraining'

export type ModelProps = StudioProps & {
  cluster?: boolean
  gpu?: boolean
  mixed?: boolean
  preset?: SparkPlan | SparkDraft
}
type EditorProps = ModelProps & {
  versions: FeatureVersion[]
  runs: Run[]
  initial: FeatureVersion
}

function initialSparkModel(feature: FeatureVersion, gpu: boolean) {
  if (gpu) return defaultTorch(feature)
  // Pure recommendation inputs may have keys and labels but no saved
  // numeric columns for a learned Spark ranker.
  return feature.recommendation && !feature.columns?.length ? 'popular' : undefined
}

export function ModelEditor({
  go,
  project,
  api,
  notice,
  versions,
  runs,
  initial,
  id,
  cluster = false,
  gpu = false,
  mixed = false,
  preset,
}: EditorProps) {
  const copy = runs.find((r) => r.id === id)
  const goal = intents.find((item) => item.key === readModelIntent(id)?.intent)
  const [spark, engine] = useState(cluster)
  const [cascade, compose] = useState(mixed || !!preset?.cascade)
  const [converted, convert] = useState<Transfer>()
  const [quota, allocate] = useState<Resources>(() =>
    preset
      ? {
          rows: preset.hive ? resourceDefault.rows : preset.rows,
          cores: preset.cores,
          executors: preset.executors,
          memory_mb: preset.memory_mb,
        }
      : resourceDefault,
  )
  const [prepared, check] = useState<SparkPlan>()
  const explicitVersion = useRef(!!preset || !!copy)

  const [config, set] = useState<Config>(() =>
    preset
      ? {
          ...preset.config,
          version_name:
            'created_at' in preset
              ? preset.config.version_name
              : preset.config.version_name.slice(0, 22) + '-copy',
          params: { ...preset.config.params, routes: preset.config.params.routes ?? [] },
        }
      : cluster
        ? sparkConfig(initial, runs, goal?.start ?? initialSparkModel(initial, gpu))
        : copy
          ? {
              name: copy.name,
              version_name: nextVersion(copy.name, runs),
              algorithm: copy.algorithm,
              feature_version: copy.feature_version,
              params: { ...copy.params, routes: copy.params.routes ?? [] },
            }
          : newConfig(initial, runs, goal?.start),
  )
  const feature = versions.find((f) => f.id === config.feature_version) ?? initial
  const torch = isTorch(config.algorithm)
  const graph = useResource<Graph>(api, spark ? root : '', torch ? 30000 : 0)
  const resources = feature.hive || torch ? { ...quota, rows: feature.hive ? feature.rows : 100000 } : quota
  const [picker, pick] = useState<{ branch?: string }>()
  const canConvert = !!picker?.branch && config.algorithm.startsWith('rank_') && !sparkReason(config, feature)
  const [preferredSpark, preferSpark] = useState(cluster)
  const customLimits = useRef(new Set<keyof Params>(preset || copy ? ['top_k', 'group_limit', 'pool'] : []))
  const [plan, confirm] = useState<Plan>()
  const [busy, wait] = useState(false)
  const [prediction, view] = useState(false)
  const [active, focus] = useState<Step>('algorithm')
  const [problem, show] = useState('')
  const [help, setHelp] = useState(false)
  const [library, setLibrary] = useState(false)
  const [saving, setSaving] = useState(false)
  const form = useRef<HTMLFormElement>(null)
  const inspectorRef = useRef<InspectorHandle>(null)
  const layers = useLayerInspector(form, inspectorRef)
  const rows = useMemo(() => structure(config, !!feature.recipe.group), [config, feature.recipe.group])
  const layerIndex = rows.findIndex((row) => row.parameter === layers.selected)
  const current = algorithm(config.algorithm)
  const engines = environments(config.algorithm)
  const runtime = torch ? 'gpu' : spark ? 'spark' : 'cpu'
  const torchReady = !graph.error && graph.data?.enabled && graph.data.torch?.enabled
  const selection = current.task === 'selection'
  const showingPrediction = prediction && !selection
  const environment = torch ? 'PyTorch GPU' : spark ? 'Spark CPU' : '本机 CPU'
  const disconnected =
    spark && !graph.loading && (graph.error || !graph.data?.enabled || (torch && !torchReady))
  const sparkVersions = new Set(
    (graph.data?.items ?? [])
      .filter((j) => j.plan.config.name === config.name)
      .map((j) => j.plan.config.version_name),
  )
  const duplicate = spark && sparkVersions.has(config.version_name)
  let suggested = 1
  while (sparkVersions.has('v' + suggested)) suggested++
  const update = (delta: Partial<Config>) => {
    set({ ...config, ...delta })
    show('')
    confirm(undefined)
    check(undefined)
  }
  function updateParams(delta: Partial<Params>) {
    for (const field of ['top_k', 'group_limit', 'pool'] as const)
      if (field in delta) customLimits.current.add(field)
    update({ params: { ...config.params, ...delta } })
  }
  function renameVersion(value: string) {
    explicitVersion.current = true
    update({ version_name: value })
  }
  function changeModel(next: Config) {
    // Rebuild architecture-specific settings, but never replace a version
    // chosen by the user or restored from a saved configuration.
    if (config.name !== current.name) next.name = config.name
    if (config.name !== current.name || explicitVersion.current) next.version_name = config.version_name
    if (config.params.timeout !== (spark ? 900 : 300) && config.params.timeout >= 60)
      next.params.timeout = config.params.timeout
    if (next.params.top_k && config.params.top_k) {
      for (const field of ['top_k', 'group_limit', 'pool'] as const) {
        if (!customLimits.current.has(field)) continue
        const value = config.params[field]
        const cap =
          field === 'pool'
            ? next.algorithm === 'popular'
              ? 30
              : next.algorithm === 'content'
                ? 50
                : 100
            : 20
        if (Number.isInteger(value) && value >= 1 && value <= cap) next.params[field] = value
      }
      if (next.params.pool < next.params.top_k) next.params.pool = next.params.top_k
    } else customLimits.current.clear()
    if (multiRoute(config.algorithm) && multiRoute(next.algorithm))
      next.params.routes = [...config.params.routes]
    update(next)
    layers.clear()
    focus('algorithm')
  }
  function switchRuntime(value: string) {
    if (busy || value === runtime || !engines.includes(value)) return
    const cluster = value === 'spark'
    preferSpark(cluster)
    engine(cluster)
    if (cluster) {
      updateParams({
        timeout: config.params.timeout === 300 ? 900 : config.params.timeout,
        forest:
          config.params.forest?.trees === 200 ? { ...config.params.forest, trees: 20 } : config.params.forest,
      })
    } else update({})
  }
  function rule(key: string) {
    if (neural(key) && !feature.columns?.length) return 'Spark 神经网络至少需要一列特征'
    if (isTorch(key) && feature.hive && feature.rows > 100000)
      return 'GPU 单次输入最多 10 万行，请缩小 Hive 分区范围'
    if (preferredSpark && key.startsWith('rank_') && !feature.columns?.length)
      return 'Spark 学习精排至少需要一列特征'
    return requirements(key, feature)
  }
  function choose(key: string) {
    if (busy || key === config.algorithm || !catalog.some((a) => a.key === key)) return
    const reason = rule(key)
    if (reason) {
      show(reason)
      return
    }
    const options = environments(key)
    const cluster = !options.includes('cpu') || (preferredSpark && options.includes('spark'))
    engine(cluster)
    changeModel(cluster ? sparkConfig(feature, runs, key) : newConfig(feature, runs, key))
  }
  function chooseAndReveal(key: string) {
    choose(key)
    if (busy || inspectorRef.current?.revealCanvas() || rule(key)) return
    openStep('algorithm')
  }
  function pickRule(key: string) {
    if (picker?.branch) {
      if (!routeKeys.includes(key))
        return canConvert ? '转入混合编排可在该分支独立训练。' : '此模型需要独立训练，请改选完整模型。'
      if (key !== picker.branch && config.params.routes.includes(key)) return '此召回分支已在画布中。'
    }
    return rule(key)
  }
  function commitPick(key: string) {
    if (busy || pickRule(key)) return
    const branch = picker?.branch
    if (branch) updateParams({ routes: config.params.routes.map((r) => (r === branch ? key : r)) })
    else choose(key)
    pick(undefined)
    window.requestAnimationFrame(() => openStep(branch ? 'routes' : 'algorithm'))
  }
  function openStep(step: Step) {
    focus(step)
    if (step === 'evaluate' && (!torch || prediction)) {
      const target = {
        recommendation: 'top_k',
        classification: 'threshold',
        regression: config.params.forest ? 'min_leaf' : 'loss',
        anomaly: 'contamination',
        clustering: 'tolerance',
        selection: current.key === 'correlation' ? 'correlation' : 'variance',
      } as const
      const parameter = target[current.task as keyof typeof target]
      if (parameter) {
        layers.edit(parameter)
        return
      }
    }
    const selector = {
      feature: '#fit-feature',
      routes: '#fit-routes',
      algorithm: '#fit-algorithm',
      evaluate: '#fit-evaluate',
      output: '#fit-output',
    }[step]
    const section = form.current?.querySelector<HTMLElement>(selector)
    const control = section?.matches('input,button[role=combobox],textarea')
      ? section
      : section?.querySelector<HTMLElement>(
          'input:enabled:not([aria-hidden], [readonly]),button[role=combobox]:enabled,textarea:enabled',
        )
    const target = control ?? form.current?.querySelector<HTMLElement>('#fit-algorithm')
    if (target) inspectorRef.current?.focus(target)
  }
  function editLayer(parameter: Parameter) {
    if (showingPrediction) view(false)
    focus('algorithm')
    layers.edit(parameter)
  }
  function openResources() {
    const target = form.current?.querySelector<HTMLElement>('.sg-settings button[role="combobox"]:enabled')
    if (target) inspectorRef.current?.focus(target)
  }
  function focusVersion() {
    const target = form.current?.querySelector<HTMLInputElement>('#fit-version')
    if (target) inspectorRef.current?.focus(target)
  }
  function reportProblem(message: string) {
    // The canvas is hidden while a compact inspector is open. Make errors
    // from the toolbar visible even when they arrive after navigation.
    inspectorRef.current?.revealCanvas()
    show(message)
  }
  async function action(mode: 'plan' | 'submit' | 'save') {
    if (busy) return
    if (rule(config.algorithm)) {
      openStep('algorithm')
      return
    }
    if (!engines.includes(runtime)) {
      reportProblem('请为当前模型选择兼容的运行环境。')
      return
    }
    if ((mode === 'plan' || (spark && mode === 'save')) && form.current && !form.current.reportValidity())
      return
    if (mode === 'plan' && duplicate) {
      focusVersion()
      return
    }
    setSaving(mode === 'save')
    wait(true)
    show('')
    try {
      if (spark && mode === 'save') {
        const why = sparkReason(config, feature)
        if (why) throw Error(why)
        const input = proposal(config, resources)
        const result = await api<SparkDraft>(root + '/drafts', input)
        if (!matchesDraft(result, input, feature) || !result.created_at)
          throw Error('保存结果与当前配置不符，请核对草稿。')
        notice('已保存 Spark 草稿，可刷新继续编辑。提交训练前需重新预检。')
        go('spark', draftRoute(result.id))
      } else if (mode === 'save') {
        await api('/model-drafts', config)
        notice('草稿已保存，未占用版本名')
      } else if (spark && mode === 'plan') {
        if (torch && !torchReady)
          throw Error(graph.error || graph.data?.torch?.reason || '请先检查 GPU 运行环境。')
        const why = sparkReason(config, feature)
        if (why) throw Error(why)
        if (!graph.data?.enabled) throw Error(graph.error || graph.data?.reason || '请先连接 Spark 提交端。')
        const input = proposal(config, resources)
        const value = await api<SparkPlan>(root + '/plans', input)
        if (!matchesPlan(value, input, feature)) throw Error('返回的计划与当前配置不符，请重新预检。')
        check(value)
      } else if (spark && prepared && mode === 'submit') {
        if (!(Date.parse(prepared.expires) > Date.now())) throw Error('训练计划已过期，请返回重新预检。')
        const job = await api<Job>(root + '/runs', { plan_id: prepared.id, digest: prepared.digest })
        if (
          !job.id ||
          job.plan?.id !== prepared.id ||
          job.plan.digest !== prepared.digest ||
          !matchesPlan(job.plan, prepared, feature)
        )
          throw Error('没有收到与预检一致的任务，请先核对任务记录。')
        notice(
          torch
            ? '已提交 Spark 特征处理与 PyTorch 训练，可查看每轮指标'
            : '已提交 Spark 训练，可查看集群运行记录',
        )
        go('spark', route(job.id))
      } else if (mode === 'plan') {
        const value = await api<Plan>('/plans', config)
        confirm(value)
      } else if (plan) {
        const run = await api<Run>(plan.params.search ? '/searches' : '/runs', {
          plan_id: plan.plan_id,
          plan_digest: plan.plan_digest,
        })
        notice('训练已提交，可在实验对比跟踪进度')
        go('experiments', run.id)
      }
    } catch (error) {
      const message = (error as Error).message
      if (mode === 'submit') show(message)
      else reportProblem(message)
    } finally {
      setSaving(false)
      wait(false)
    }
  }
  function restore(c: Config) {
    if (!versions.some((v) => v.id === c.feature_version)) {
      show('已保存的输入版本不可用')
      return
    }
    engine(false)
    layers.clear()
    preferSpark(false)
    customLimits.current = new Set(['top_k', 'pool', 'group_limit'])
    explicitVersion.current = true
    const { name, version_name, algorithm, feature_version, params } = c
    update({
      name,
      version_name,
      algorithm,
      feature_version,
      params: { ...params, routes: params.routes ?? [] },
    })
    setLibrary(false)
  }
  const sidebar = (
    <>
      <div className="side-title">模型库</div>
      <ModelLibrary
        current={config.algorithm}
        rule={rule}
        choose={chooseAndReveal}
        busy={busy}
        initialGoal={goal?.key}
        onPrepare={(task) => go('features', modelIntentRoute(task, feature.id))}
      />
      <section className="fit-group">
        <button className="fit-choice" type="button" onClick={() => setLibrary(true)}>
          <Copy size={15} />
          草稿与历史实验
        </button>
        <button className="fit-choice" type="button" onClick={() => go('spark', 'graph')}>
          <Server size={15} />
          新建 Spark 任务
        </button>
      </section>
    </>
  )
  const toolbar = (
    <>
      <Button
        className="fit-mixed"
        aria-label="混合编排"
        aria-pressed={false}
        disabled={busy}
        onClick={() => {
          if (torch && current.task === 'recommendation' && feature.recommendation)
            convert(fromTorch(feature, proposal(config, resources).config, resources))
          compose(true)
        }}
        title="自由连接多路召回、粗排、精排和重排模型"
      >
        <Workflow size={15} />
        混合编排
      </Button>
      <div className="fit-tools">
        {spark && (
          <>
            <SparkHistory go={go} api={api} />
            <IconButton label="打开草稿" disabled={busy} onClick={() => setLibrary(true)}>
              <FolderOpen size={16} />
            </IconButton>
            <Button onClick={() => go('spark', 'legacy')}>模板回放</Button>
          </>
        )}
        <div className="fit-toggle">
          <Indicator value={Number(showingPrediction)} />
          {(selection ? ['训练依赖'] : ['训练依赖', '推理顺序']).map((title, i) => (
            <button
              type="button"
              key={title}
              aria-pressed={showingPrediction === !!i}
              onClick={() => view(!!i)}
            >
              {title}
            </button>
          ))}
        </div>
        <IconButton
          label="配置说明"
          aria-expanded={help}
          aria-controls={help ? 'fit-guide' : undefined}
          onClick={() => setHelp(!help)}
        >
          <BookOpen size={15} />
        </IconButton>
        <span className="spacer" />
        <IconButton
          label="恢复默认参数"
          disabled={busy}
          onClick={() =>
            update({
              params: (spark
                ? sparkConfig(feature, runs, current.key)
                : newConfig(feature, runs, current.key)
              ).params,
            })
          }
        >
          <RotateCcw size={16} />
        </IconButton>
        <Button
          busy={saving}
          disabled={busy}
          title={spark ? '保存为新的项目草稿，保留输入版本、模型参数与 Spark 资源配置。' : undefined}
          onClick={() => void action('save')}
        >
          <Save size={15} />
          保存草稿
        </Button>
      </div>
      <Button
        primary
        disabled={busy || (torch && !torchReady)}
        busy={busy && !saving && !plan && !prepared}
        title="先核对输入、参数和资源，确认计划后才会提交训练"
        onClick={() => void action('plan')}
      >
        <ActionLabel>{spark ? 'Spark 预检' : '训练预检'}</ActionLabel>
      </Button>
    </>
  )
  const inspector = (
    <form
      className="stack pad fit-fields"
      ref={form}
      onFocusCapture={(event) => {
        if (event.target.closest('.fit-layer-nav')) return
        layers.onFocus(event.target)
        if (event.target.dataset.fitKey) focus('algorithm')
      }}
      onSubmit={(e) => {
        e.preventDefault()
        void action('plan')
      }}
    >
      <div className="fit-edit-head">
        {layerIndex < 0 ? (
          <>
            <h2>
              <current.icon size={17} />
              {modelStage(config.algorithm)}
            </h2>
            {!!rows.length && (
              <Button disabled={busy} onClick={() => editLayer(rows[0].parameter)}>
                <Layers size={14} />
                编辑图层
              </Button>
            )}
          </>
        ) : (
          <LayerNavigator rows={rows} index={layerIndex} edit={editLayer} busy={busy} />
        )}
      </div>
      <fieldset disabled={busy}>
        <Field
          label="节点模型"
          hint={
            selection
              ? current.detail + ' 筛选完成后生成独立报告，不进入审批、推理或发布流程。'
              : spark && config.params.forest && current.task !== 'anomaly'
                ? '使用 Spark 训练随机森林，不启用早停或置换重要性。'
                : spark && config.algorithm === 'kmeans'
                  ? '按原始特征欧氏距离聚类，需有至少 K 个不同的正权重训练向量。'
                  : current.detail
          }
        >
          <Choice id="fit-algorithm" value={config.algorithm} onValueChange={choose}>
            {modelGroups.map(({ title, items }) => (
              <optgroup label={title} key={title}>
                {items.map((a) => (
                  <option key={a.key} value={a.key} disabled={!!rule(a.key)}>
                    {a.name}
                    {isTorch(a.key) ? ' · GPU' : neural(a.key) ? ' · Spark' : ''}
                    {rule(a.key) ? ' · ' + rule(a.key) : ''}
                  </option>
                ))}
              </optgroup>
            ))}
          </Choice>
        </Field>
        {rule(config.algorithm) && <p role="alert">{rule(config.algorithm)}，请更换特征版本或节点模型。</p>}
        <Field
          label="运行环境"
          hint={
            torch
              ? 'Spark 处理特征，PyTorch 在授权 GPU 上训练。'
              : selection
                ? '此任务只输出筛选报告。'
                : neural(config.algorithm)
                  ? '此模型在 Spark CPU 上运行。'
                  : spark
                    ? '集群批量推理后可交付 Hive。'
                    : '本机模型可发布为离线文件，也可提供在线查询。'
          }
        >
          <Choice value={runtime} onValueChange={switchRuntime} disabled={engines.length === 1}>
            {engines.includes('cpu') && <option value="cpu">本机 CPU · 单训练槽</option>}
            {engines.includes('spark') && (
              <option value="spark">
                Spark / YARN{spark && graph.data?.queue ? ' · ' + graph.data.queue : ''}
              </option>
            )}
            {engines.includes('gpu') && <option value="gpu">Spark + PyTorch · GPU</option>}
          </Choice>
        </Field>
        {spark && (
          <button type="button" className="fit-resource-link" onClick={openResources}>
            <Server size={15} />
            <span>
              调整训练资源<small>{resourceText(resources)}</small>
            </span>
            <ArrowRight size={14} />
          </button>
        )}
        {torch && (
          <GPUStatus
            graph={graph.data}
            error={graph.error}
            refresh={graph.refresh}
            llm={config.algorithm === 'torch_llm4rec'}
          />
        )}
        <Field
          label="特征版本"
          hint={
            (feature.hive ? 'Hive · ' : '') +
            feature.rows.toLocaleString() +
            ' 行 · ' +
            (feature.columns?.length ?? 0) +
            ' 个输入字段'
          }
        >
          <Choice
            id="fit-feature"
            value={feature.id}
            onValueChange={(choice) => {
              const next = versions.find((v) => v.id === choice)
              if (next) {
                if (torch && config.params.torch) {
                  update({
                    feature_version: next.id,
                    params: {
                      ...config.params,
                      torch: { ...config.params.torch, secondary_version: '', scene_index: -1 },
                    },
                  })
                } else if (requirements(current.key, next)) update({ feature_version: next.id })
                else {
                  const forbiddenContent =
                    current.task === 'recommendation' &&
                    config.params.routes?.includes('content') &&
                    !next.recipe.group
                  if (forbiddenContent) show('新特征缺少内容分组，请移除内容召回后再切换')
                  else if (
                    current.task === 'anomaly' &&
                    config.params.forest &&
                    feature.label_kind !== next.label_kind
                  ) {
                    update({
                      feature_version: next.id,
                      params: {
                        ...config.params,
                        forest: {
                          ...config.params.forest,
                          review_budget: next.label_kind === 'binary' ? 20 : 0,
                        },
                      },
                    })
                  } else update({ feature_version: next.id })
                }
              }
            }}
          >
            {versions.map((v) => (
              <option value={v.id} key={v.id}>
                {v.name}
              </option>
            ))}
          </Choice>
        </Field>
        <Field label="模型名称">
          <input
            id="fit-output"
            maxLength={40}
            required
            value={config.name}
            onChange={(e) => update({ name: e.target.value })}
          />
        </Field>
        <Field label="版本名">
          <input
            id="fit-version"
            aria-invalid={duplicate || undefined}
            aria-describedby={duplicate ? 'fit-duplicate' : undefined}
            required
            maxLength={32}
            value={config.version_name}
            onChange={(e) => renameVersion(e.target.value)}
          />
        </Field>
        {duplicate && (
          <div className="row fit-duplicate">
            <small id="fit-duplicate">集群已使用此版本名</small>
            <Button type="button" onClick={() => renameVersion('v' + suggested)}>
              改用 v{suggested}
            </Button>
          </div>
        )}
        {!rule(config.algorithm) && spark && sparkReason(config, feature) && (
          <p role="alert">{sparkReason(config, feature)}</p>
        )}
        {torch ? (
          <TorchSettings
            key={config.algorithm}
            config={config}
            feature={feature}
            versions={versions}
            update={updateParams}
          />
        ) : (
          <Settings spark={spark} config={config} feature={feature} update={updateParams} />
        )}
        {spark && (
          <CapacityFields
            featureId={feature.id}
            torch={torch}
            resources={resources}
            hive={!!feature.hive}
            change={(v) => {
              allocate({ ...v, rows: feature.hive || torch ? quota.rows : v.rows })
              show('')
              check(undefined)
            }}
            graph={graph.data}
            error={graph.error}
            go={go}
          />
        )}
      </fieldset>
    </form>
  )
  const msg = problem && !plan && !prepared && (
    <div role="alert" className="fit-alert">
      {problem}
      <Button onClick={() => show('')}>关闭</Button>
    </div>
  )
  if (cascade)
    return (
      <CascadeEditor
        key={project + (preset?.id || id)}
        {...{ go, api, notice, versions }}
        converted={converted}
        preset={preset?.cascade ? preset : undefined}
        initial={feature.recommendation ? feature : (versions.find((f) => f.recommendation) ?? feature)}
        back={() => {
          convert(undefined)
          if (preset?.cascade || mixed) go('spark', 'graph')
          else compose(false)
        }}
      />
    )
  return (
    <Panel
      sidebar={sidebar}
      toolbar={toolbar}
      inspector={inspector}
      inspectorRef={inspectorRef}
      className="fit-panel"
    >
      {msg}
      {help && (
        <section aria-label="如何配置训练" className="fit-guide" id="fit-guide">
          <div className="row">
            <strong>如何配置训练</strong>
            <span className="spacer" />
            <Button onClick={() => go('features', feature.id)}>
              <ListFilter size={15} />
              检查特征
            </Button>
            <IconButton label="收起说明" onClick={() => setHelp(false)}>
              <X />
            </IconButton>
          </div>
          <p>
            从模型库选择算法或拖到画布。点击模型标题可更换算法，点击结构图的一层可编辑对应参数。圆点为示意，各层右侧显示实际设置。
          </p>
          <p>
            {feature.name} · {current.name} · {environment}。
            {spark
              ? '在运行环境下点「调整训练资源」，配置执行器数量、核数和内存。'
              : '本机使用一个训练槽。支持集群的模型可在运行环境中切换到 Spark。'}
          </p>
          <p>
            {torch
              ? 'Spark 处理特征后，授权 GPU 只接收数值投影。提交后可在任务概览查看各轮损失、验证指标和显存。'
              : multiRoute(config.algorithm)
                ? '热门、内容和 ItemCF 可组合两至三路召回。点击分支可单独替换，将新分支拖到画布空白处可添加。'
                : '灰色模型缺少必要的输入。可在特征工程调整观察窗口、标签和字段，再保存为新版本。'}
          </p>
        </section>
      )}
      {picker && (
        <NodePicker
          current={picker.branch || config.algorithm}
          branch={picker.branch}
          busy={busy}
          rule={pickRule}
          choose={commitPick}
          whole={() => pick({})}
          orchestrate={
            canConvert
              ? () => {
                  if (!picker.branch) return
                  convert(fromBranches(feature, proposal(config, resources).config, resources, picker.branch))
                  pick(undefined)
                  compose(true)
                }
              : undefined
          }
          close={() => pick(undefined)}
        />
      )}
      {spark && (
        <div className="fit-setup" role="group" aria-label="训练设置">
          <button type="button" disabled={busy} onClick={() => openStep('feature')} title={feature.name}>
            <Database size={14} />
            <span>
              {feature.hive ? 'Hive' : '输入'} · {resources.rows.toLocaleString('zh-CN')} 行
            </span>
          </button>
          {duplicate ? (
            <button type="button" className="fit-fix" disabled={busy} onClick={focusVersion}>
              <span>版本名已占用 · 修改</span>
            </button>
          ) : (
            !showingPrediction &&
            !!rows.length && (
              <button
                type="button"
                disabled={busy}
                onClick={() => editLayer(rows[Math.max(0, layerIndex)].parameter)}
              >
                <Layers size={14} />
                <span>{rows.length} 层 · 点击调参</span>
              </button>
            )
          )}
          <span className="spacer" />
          <button
            type="button"
            disabled={busy}
            className={disconnected ? 'fit-fix' : ''}
            onClick={openResources}
            title={resourceText(resources)}
          >
            <Server size={14} />
            <span>
              {environment} ·{' '}
              {graph.loading
                ? '检查中'
                : disconnected
                  ? '未连接'
                  : resources.executors * resources.cores + ' 核'}
            </span>
          </button>
          {disconnected && (
            <IconButton
              label="重新检查训练环境"
              disabled={busy}
              onClick={() => {
                show('')
                graph.refresh()
              }}
            >
              <RefreshCw size={14} />
            </IconButton>
          )}
        </div>
      )}
      <TrainingGraph
        spark={spark}
        key={[config.algorithm, config.params.selector, prediction, !!feature.recipe.group].join('/')}
        busy={busy}
        onRoutes={(routes) => {
          updateParams({ routes })
          focus('routes')
        }}
        project={project}
        config={config}
        feature={feature}
        rows={rows}
        prediction={showingPrediction}
        active={active}
        selected={layers.selected}
        edit={editLayer}
        onStep={openStep}
        onChooseModel={(branch) => {
          if (!busy) pick({ branch })
        }}
        onDrop={chooseAndReveal}
      />
      {prepared && (
        <ConfirmSpark
          plan={prepared}
          jobs={graph.data?.items}
          busy={busy}
          error={problem}
          submit={() => void action('submit')}
          close={() => {
            check(undefined)
            show('')
          }}
        />
      )}
      {plan && (
        <ConfirmTraining
          plan={plan}
          weight={feature.recipe.weight}
          problem={problem}
          busy={busy}
          submit={() => void action('submit')}
          close={() => {
            confirm(undefined)
            show('')
          }}
        />
      )}
      {library && (
        <TrainingHistory
          {...{ api, go, runs, restore }}
          presetId={preset?.id}
          close={() => setLibrary(false)}
          create={() => {
            explicitVersion.current = false
            customLimits.current.clear()
            update(
              spark
                ? sparkConfig(feature, runs, initialSparkModel(feature, torch))
                : newConfig(feature, runs),
            )
            setLibrary(false)
          }}
        />
      )}
    </Panel>
  )
}
