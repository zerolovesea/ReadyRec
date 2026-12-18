import { useEffect, useRef, useState } from 'react'
import {
  Check,
  ChevronRight,
  Copy,
  Database,
  FlaskConical,
  Plus,
  RefreshCw,
  Search,
  Server,
} from 'lucide-react'
import { Models } from '../trainer'
import { ActionLabel, Indicator } from '../Motion'
import { clusterStep, hiddenOutput, stages } from '../delivery/cluster'
import { algorithm } from '../trainer/catalog'
import { Button, Field, IconButton, Modal, Panel, useResource, type StudioProps } from '../ui'
import {
  active,
  isBenchmark,
  isSelection,
  modelLabel,
  quantity,
  root,
  route,
  runPath,
  status,
  time,
  usesGPU,
  type Action,
  type Change,
  type Graph,
  type SparkDraft,
  type Job,
} from './model'
import { JobList, SparkHistory } from './History'
import { jobStateText, SnapshotFacts } from './Snapshot'
import { PlanFacts } from './Submission'
import {
  HiveFields,
  Mapping,
  Receipt,
  Table,
  region,
  validTarget,
  hasPreview,
  type Destination,
} from './Hive'
import { Metrics, Compare, SelectionReport } from './Metrics'
import { Capacity } from './Capacity'
import { TorchMonitor } from './TorchMonitor'
import { CascadeRuns } from './CascadeDetails'
import './graph.css'

const titles: Record<Action, string> = {
  approve: '批准模型',
  reject: '驳回模型',
  predict: '批量推理',
  publish: '发布结果',
  deliver: '确认落表',
  check: 'SQL 回查',
  retry: '按原任务重试',
  cancel: '取消任务',
  benchmark: '容量验收',
}
const instructions: Record<Action, string> = {
  approve: '确认模型版本、特征和评估指标无误。批准后可以提交批量推理。',
  reject: '驳回后该版本不能进入批量推理。可复制配置修改后重新训练。',
  predict: '按审批通过的特征版本、模型与输出策略执行 Spark 批量推理。',
  publish: '发布本次任务的推理结果，核对摘要及明细后再单独交付 Hive。',
  deliver: '向下列授权目标写入本次独立分区，交付号由服务端生成。请核对表名、字段、日期与场景。',
  check: '在集群回查原交付号对应的 Hive 分区，读取实际 SQL 和结果预览。',
  retry: '对本次任务的失败阶段重新执行。先核对日志和已有申请号，避免重复提交。',
  cancel: '请求停止当前集群作业。提交后以集群确认的最终状态为准。',
  benchmark:
    '独立启动一个 Spark 应用，占用 default 队列单个任务槽。10 万、100 万、180 万行各运行热门、内容和学习精排三轮，共 27 轮。耗时较长，建议完成交付后再启动。不会写入 Hive。',
}
type Intent = { action: Action; job: Job; destination?: Destination }

export function GraphWorkspace(props: StudioProps) {
  const id = props.id
  if (id.startsWith('graph-draft-')) return <OpenDraft {...props} id={id.slice(12)} />
  if (id === 'graph-cascade') return <Models {...props} mixed cluster id="" />
  if (id === 'graph-gpu') return <Models {...props} gpu cluster id="" />
  if (id === 'graph' || id.startsWith('graph-feature-'))
    return <Models {...props} cluster id={id === 'graph' ? '' : id.slice(14) || id} />
  const copying = id.startsWith('graph-copy-')
  return <Inspect {...props} id={id.slice(copying ? 11 : 6)} copying={copying} />
}
function OpenDraft(props: StudioProps) {
  const drafts = useResource<{ items: SparkDraft[] }>(props.api, root + '/drafts')
  const draft = drafts.data?.items?.find((v) => v.id === props.id)
  if (draft?.config?.params && draft.config.feature_version && draft.created_at)
    return <Models {...props} cluster preset={draft} id={draft.config.feature_version} />
  return (
    <Panel>
      <div className="fit-empty stack">
        {drafts.loading ? (
          <small role="status">正在恢复 Spark 草稿…</small>
        ) : (
          <>
            <p role="alert">{drafts.error || '找不到当前项目的 Spark 草稿，请重新选择。'}</p>
            <Button onClick={drafts.refresh}>重新读取</Button>
            <Button primary onClick={() => props.go('spark', 'graph')}>
              返回集群训练与交付
            </Button>
          </>
        )}
      </div>
    </Panel>
  )
}
function Inspect({ copying, ...props }: StudioProps & { copying: boolean }) {
  const { api, id, go } = props
  const [resource, poll] = useState(0)
  const { data, error, refresh, loading } = useResource<Job>(api, runPath(id), resource)
  const history = useResource<Graph>(api, copying ? '' : root, 10000)
  const [changed, replace] = useState<Job>()
  // A different tab may advance a paused task while this view waits for review.
  const detail = changed && (!data || changed.revision > data.revision) ? changed : data
  const listed = history.data?.items?.find((j) => j.id === id)
  const current =
    detail?.id === id &&
    listed &&
    (listed.revision > detail.revision || (listed.revision === detail.revision && hiddenOutput(listed)))
      ? listed
      : detail
  const running = !copying && !!current && (active(current) || current.state === 'unknown')
  useEffect(() => {
    const handle = window.setTimeout(() => poll(running ? 2500 : 0), 0)
    return () => clearTimeout(handle)
  }, [running])
  if (!current?.plan?.config?.params || current.id !== id)
    return (
      <Panel
        toolbar={
          <>
            <Button onClick={() => go('spark', 'graph')}>
              <Plus />
              新建任务
            </Button>
            <SparkHistory go={go} api={api} />
          </>
        }
      >
        <div className="pad">
          {loading ? (
            '正在读取任务…'
          ) : (
            <>
              <p role="alert">{error || '任务记录不完整或与当前工作区不匹配'}</p>
              <Button onClick={refresh}>重试</Button>
            </>
          )}
        </div>
      </Panel>
    )
  if (copying && current.plan.snapshot)
    return (
      <Panel>
        <div className="pad stack">
          <p role="alert">集群快照仅限训练与评估，无法复制配置。</p>
          <Button onClick={() => go('spark', route(id))}>查看训练记录</Button>
        </div>
      </Panel>
    )
  if (copying)
    return <Models {...props} cluster preset={current.plan} id={current.plan.config.feature_version} />
  return (
    <JobView
      key={current.id}
      {...props}
      history={history}
      job={current}
      error={error}
      refresh={refresh}
      update={replace}
    />
  )
}
function Logs({ job }: { job: Job }) {
  const [query, filter] = useState('')
  const entries = job.logs?.filter((row) => row.toLowerCase().includes(query.trim().toLowerCase())) || []
  return (
    <div className="stack">
      <div className="row">
        <b>运行日志</b>
        <small>共 {job.logs?.length || 0} 条</small>
      </div>
      <label className="sg-search">
        <Search size={14} />
        <input
          aria-label="筛选任务日志"
          placeholder="搜索阶段或申请号"
          value={query}
          onChange={(e) => filter(e.target.value)}
        />
      </label>
      <pre>{entries.join('\n') || (query ? '没有符合条件的日志' : '等待集群返回日志')}</pre>
    </div>
  )
}
function Preview({ job }: { job: Job }) {
  const task = algorithm(job.plan.config.algorithm).task
  const rowOutput = job.plan.gpu && task !== 'recommendation'
  if (!hasPreview(job)) return <p role="alert">推理抽样缺失或行数不匹配，请刷新任务并核对推理结果。</p>
  return (
    <div className="stack">
      <div className="row">
        <b>推理结果抽查</b>
        <small>
          共 {quantity(job.metrics.result_rows)} 行 · 展示 {job.preview?.length} 行
        </small>
        {!rowOutput &&
          Number.isSafeInteger(job.metrics.subjects) &&
          Number.isSafeInteger(job.metrics.empty) && (
            <small>
              覆盖 {quantity(job.metrics.subjects - job.metrics.empty)} 个主体 · 空结果{' '}
              {quantity(job.metrics.empty)} 个
            </small>
          )}
      </div>
      <Table
        rows={job.preview}
        headers={
          rowOutput
            ? ['样本编号', '物品编号', '名次', task === 'regression' ? '预测值' : '正类概率', '依据']
            : ['主体编号', '物品编号', '名次', '分值', '依据']
        }
      />
      <small>
        {rowOutput
          ? '逐行推理使用样本编号作为主体，物品编号留空，名次固定为 1。'
          : 'NO_CANDIDATE 表示没有符合条件的候选。空名单不计入有效推荐。'}
      </small>
    </div>
  )
}
function JobView({
  job,
  error,
  update,
  refresh,
  history,
  ...props
}: StudioProps & {
  job: Job
  error: string
  update: (j: Job) => void
  refresh: () => void
  history: ReturnType<typeof useResource<Graph>>
}) {
  const { go, api, notice } = props
  const [tab, view] = useState(0)
  const [ask, open] = useState<Intent>()
  const [problem, fail] = useState('')
  const [reason, explain] = useState('')
  const [busy, wait] = useState(false)
  const [requestedCancel, recordCancel] = useState<number>()
  const fields = useRef<HTMLDivElement>(null)
  const x = job
  const listed = history.data?.items ?? []
  const jobs = listed.some((j) => j.id === x.id) ? listed.map((j) => (j.id === x.id ? x : j)) : [x, ...listed]
  const state = x.state
  const snapshot = x.plan.snapshot
  const bench = !snapshot && isBenchmark(x)
  const config = x.plan.config
  const selection = isSelection(config.algorithm)
  const delivery = !snapshot && !selection && !bench ? clusterStep(x) : undefined
  const phase = delivery?.index ?? (state === 'trained' ? 1 : 0)
  const complete = delivery?.complete || (selection && state === 'trained')
  const steps = selection ? ['训练分区筛选', '筛选报告'] : stages
  const hidden = hiddenOutput(x)
  const blocked =
    error ||
    history.error ||
    (hidden && x.error) ||
    (!history.data?.enabled && (history.data?.reason || '提交端未连接，仅可查看历史。')) ||
    (!x.digest || !Number.isSafeInteger(x.revision) ? '未取得最新版本摘要，请刷新任务。' : '')
  const ready = !blocked
  const stale =
    ask && (x.revision !== ask.job.revision || x.digest !== ask.job.digest || x.state !== ask.job.state)
  const cancelling = active(x) && (x.cancel || requestedCancel === x.revision)
  const target = ask?.destination && x.targets?.find((t) => t?.sink === ask.destination?.sink)
  const action = ask?.action
  const confirming = !!ask || busy
  const review = action === 'approve' || action === 'reject'
  const canBenchmark =
    !x.plan.cascade &&
    !snapshot &&
    !x.plan.hive &&
    config.algorithm === 'rank_lr' &&
    ['trained', 'approved', 'predicted', 'published', 'delivered'].includes(state)
  function propose(action: Action, destination?: Destination) {
    if (confirming || !ready || (snapshot && action !== 'cancel' && action !== 'retry')) return
    fail('')
    explain('')
    open({ action, job: x, destination })
  }
  function title(a: Action) {
    return a === 'retry' && state === 'unknown' ? '按原号核实' : titles[a]
  }
  function button(a: Action, primary = true) {
    return (
      <Button
        primary={primary}
        danger={a === 'reject' || a === 'cancel'}
        disabled={
          confirming || !ready || (a === 'publish' && !hasPreview(x)) || (a === 'cancel' && cancelling)
        }
        onClick={() => propose(a)}
      >
        {a === 'benchmark' && <FlaskConical />}
        {primary ? <ActionLabel>{title(a)}</ActionLabel> : title(a)}
      </Button>
    )
  }
  function close() {
    if (!busy) {
      open(undefined)
      fail('')
    }
  }
  async function send() {
    if (!ask || busy || !ready || stale || problem) return
    if (review && !reason.trim()) return
    if (ask.action === 'publish' && !hasPreview(x)) return
    if (ask.action === 'deliver' && (!hasPreview(x) || !validTarget(target))) return
    if (snapshot && ask.action !== 'cancel' && ask.action !== 'retry') return
    wait(true)
    fail('')
    try {
      const body: Change = {
        revision: x.revision,
        digest: x.digest,
        ...(review ? { reason: reason.trim() } : {}),
        ...ask.destination,
      }
      const changed = await api<Job>(runPath(x.id) + '/' + ask.action, body)
      if (
        !changed.id ||
        !changed.digest ||
        !Object.hasOwn(status, changed.state) ||
        !changed.plan?.config?.params ||
        changed.plan.id !== x.plan.id ||
        changed.plan.digest !== x.plan.digest ||
        (snapshot && changed.plan.snapshot?.digest !== snapshot.digest) ||
        !Number.isSafeInteger(changed.revision) ||
        (ask.action === 'benchmark'
          ? changed.id === x.id
          : changed.id !== x.id || changed.revision <= x.revision)
      )
        throw Error('未收到匹配的任务号或修订，请刷新任务记录。')
      open(undefined)
      if (ask.action === 'benchmark') {
        go('spark', route(changed.id))
        return
      }
      if (ask.action === 'cancel') recordCancel(changed.revision)
      update(changed)
      history.refresh()
      refresh()
      view(0)
      notice(title(ask.action) + ' · ' + jobStateText(changed))
    } catch (e) {
      fail((e as Error).message)
      refresh()
      history.refresh()
    } finally {
      wait(false)
    }
  }
  function viewDelivery() {
    view(0)
    window.requestAnimationFrame(() => {
      fields.current?.scrollIntoView?.({ block: 'start' })
      fields.current?.querySelector<HTMLElement>('[role="combobox"]')?.focus({ preventScroll: true })
    })
  }
  function controls() {
    if (hidden) return <Button onClick={() => go('data', 'hive')}>查看 Hive 目录</Button>
    if (state === 'cancelled' || state === 'failed' || state === 'unknown') return button('retry')
    if (active(x)) return state === 'writing' ? null : button('cancel', false)
    if (!delivery) return null
    if (state === 'trained')
      return (
        <>
          {button('reject', false)}
          {button('approve')}
        </>
      )
    if (state === 'approved') return button('predict')
    if (state === 'predicted') return button('publish')
    if (state === 'published' && hasPreview(x))
      return (
        <Button primary disabled={confirming} onClick={viewDelivery}>
          <ActionLabel>查看交付配置</ActionLabel>
        </Button>
      )
    if (state === 'delivered') return button('check')
    return null
  }
  return (
    <Panel
      className="sg"
      sidebar={
        <>
          <h2 className="side-title">集群任务</h2>
          <div className="sg-index">
            <Button onClick={() => go('spark', 'graph')}>
              <Plus />
              新建 Spark 任务
            </Button>
          </div>
          <JobList jobs={jobs} id={x.id} go={go} />
        </>
      }
      toolbar={
        <>
          <Server size={16} />
          <b>
            Spark / {history.data?.queue || 'default'}
            {usesGPU(x.plan) && ' + PyTorch GPU'}
          </b>
          <span className="spacer" />
          {delivery && (
            <Button onClick={() => go('deploy', 'cluster')}>
              <Database />
              集群与 Hive
            </Button>
          )}
          <IconButton
            label="刷新集群任务"
            onClick={() => {
              refresh()
              history.refresh()
            }}
          >
            <RefreshCw />
          </IconButton>
          {!!history.data?.snapshots?.length && <SparkHistory api={api} go={go} />}
          {!snapshot && (
            <>
              <Button onClick={() => go('spark', 'legacy')}>模板回放</Button>
              <Button onClick={() => go('spark', 'graph-copy-' + x.id)}>
                <Copy />
                复制配置
              </Button>
            </>
          )}
          {canBenchmark && button('benchmark', false)}
        </>
      }
    >
      <div className="sg-main stack">
        <div className="row">
          <div>
            <h2>
              {bench ? '容量验收 · ' : ''}
              {config.name} <span className="muted">{config.version_name}</span>
            </h2>
            <small>
              {snapshot ? '集群快照 · ' : x.plan.hive ? 'Hive · ' : ''}
              {modelLabel(x.plan)} · {snapshot ? snapshot.columns.length + ' 列特征' : x.plan.feature_name} ·{' '}
              {bench ? '10 万 / 100 万 / 180 万' : quantity(x.plan.rows)} 行
            </small>
          </div>
          <span className="spacer" />
          <strong className="sg-status" role="status">
            {active(x) && <i className="sg-live" />}
            {jobStateText(x)}
          </strong>
          {!delivery && controls()}
        </div>
        {blocked && !history.loading && (
          <p role="alert">
            {error || history.error ? '未能刷新，当前数据可能过期。' : ''}
            {blocked}
          </p>
        )}
        {active(x) && x.stage && !cancelling && <small role="status">{x.stage}</small>}
        {cancelling && <small role="status">已请求取消，等待集群确认最终状态。</small>}
        {x.error && !hidden && <p role="alert">{x.error}</p>}
        {!delivery && state === 'unknown' && (
          <small>集群执行结果仍待确认。系统会按原任务号持续核实，请先等待确认，避免另建相同任务。</small>
        )}
        {snapshot && (
          <details>
            <summary>
              仅限训练与评估 · 特征日 {snapshot.feature_date} · 标签日 {snapshot.label_date} · 查看样本与参数
            </summary>
            <div className="stack pad">
              <SnapshotFacts source={snapshot} />
              <small>
                隐藏层 {config.params.hidden?.join(' → ')} · AdamW · BCE · {config.params.epochs} 轮 · 批大小{' '}
                {config.params.torch?.batch_size} · 学习率 {config.params.learning_rate}
              </small>
            </div>
          </details>
        )}
        {!snapshot && !bench && (
          <section className="sg-journey" aria-label="任务进度">
            <ol className="sg-steps">
              {steps.map((name, i) => (
                <li
                  key={name}
                  className={complete || i < phase ? 'done' : i === phase ? 'now' : ''}
                  aria-current={!complete && i === phase ? 'step' : undefined}
                >
                  <span>{complete || i < phase ? <Check size={13} aria-label="已完成" /> : i + 1}</span>
                  {name}
                </li>
              ))}
            </ol>
            {delivery && (
              <div className="row sg-next">
                <div key={x.state} className="sg-guide">
                  <b>{delivery.action}</b>
                  <small>{delivery.detail}</small>
                </div>
                {tab !== 0 && !['published', 'failed', 'cancelled'].includes(state) && (
                  <Button onClick={() => view(0)}>返回任务概览</Button>
                )}
                {tab !== 1 && ['failed', 'cancelled', 'unknown'].includes(state) && (
                  <Button onClick={() => view(1)}>查看运行日志</Button>
                )}
                {controls()}
              </div>
            )}
          </section>
        )}
        <div className="row sg-line">
          {delivery && config.feature_version && (
            <Button onClick={() => go('features', config.feature_version)}>
              <Database />
              {x.plan.feature_name || config.feature_version}
              <ChevronRight />
            </Button>
          )}
          <small>任务 {x.id}</small>
          <span className="spacer" />
          <small>更新于 {time(x.updated_at)}</small>
        </div>
        {!!x.applications?.length && (tab === 1 || active(x)) && (
          <div className="row">
            <small>YARN</small>
            {x.applications.map((v, i) => (
              <code key={i}>{v}</code>
            ))}
          </div>
        )}
        {!snapshot && !selection && x.decision && (
          <p>
            审批意见 · {x.decision}
            {x.approved_at && ' · ' + time(x.approved_at)}
          </p>
        )}
        <div className="tabs sg-tabs">
          <Indicator value={tab} />
          {(snapshot ? ['训练指标', '运行日志'] : ['任务概览', '运行日志', '执行计划', '指标对比']).map(
            (s, i) => (
              <button
                key={s}
                aria-pressed={tab === i}
                className={tab === i ? 'active' : ''}
                onClick={() => view(i)}
              >
                {s}
              </button>
            ),
          )}
        </div>
        {delivery && state === 'published' && hasPreview(x) && (
          <div ref={fields} className="card sg-delivery" hidden={tab !== 0}>
            <HiveFields
              hive={!!x.plan.hive}
              targets={x.targets || []}
              busy={!ready || confirming}
              propose={(d) => propose('deliver', d)}
            />
          </div>
        )}
        {snapshot ? (
          tab === 1 ? (
            <Logs job={x} />
          ) : (
            <>
              <TorchMonitor job={x} />
              <Metrics job={x} />
            </>
          )
        ) : tab === 3 ? (
          <Compare jobs={jobs} />
        ) : tab === 1 ? (
          <Logs job={x} />
        ) : tab === 2 ? (
          <>
            <PlanFacts plan={x.plan} />
            <Button onClick={() => go('features', config.feature_version)}>打开特征工程</Button>
          </>
        ) : (
          <>
            {selection
              ? state === 'trained' && (
                  <SelectionReport job={x} open={() => go('features', config.feature_version)} />
                )
              : !hidden && (
                  <>
                    {state === 'delivered' && <Receipt job={x} notice={notice} />}
                    {state === 'predicted' && <Preview job={x} />}
                  </>
                )}
            {x.plan.gpu && <TorchMonitor job={x} />}
            {x.plan.cascade && <CascadeRuns job={x} />}
            {bench ? (
              <Capacity job={x} />
            ) : x.plan.cascade ? (
              Object.keys(x.metrics ?? {}).length > 0 && (
                <section className="stack">
                  <b>整图汇总</b>
                  <Metrics job={x} />
                </section>
              )
            ) : (
              <Metrics job={x} />
            )}
            {!selection && state !== 'predicted' && !!x.preview?.length && <Preview job={x} />}
            <div className="sg-log">
              <strong>最新日志</strong>
              <pre>{x.logs?.slice(-4).join('\n') || '等待返回…'}</pre>
            </div>
            <details>
              <summary>版本与摘要</summary>
              <div className="stack">
                <small>
                  任务修订 {x.revision} · {x.digest}
                </small>
                {x.model_digest && <small>模型摘要 {x.model_digest}</small>}
                {x.output_digest && <small>结果摘要 {x.output_digest}</small>}
                {x.generation && <small>发布代次 G{x.generation}</small>}
                <small>创建时间 {time(x.created_at)}</small>
              </div>
            </details>
          </>
        )}
      </div>
      {ask && action && (
        <Modal
          title={title(action)}
          close={close}
          inline={review || action === 'predict' || action === 'check'}
        >
          <div className="stack sg-dialog">
            <strong>
              {config.name} · {config.version_name} · {x.plan.feature_name}
            </strong>
            <p>
              {action === 'retry' && state === 'unknown'
                ? '按原尝试号查询集群状态，避免重复提交。'
                : action === 'approve' && x.plan.cascade
                  ? '当前审批将锁定全部 ' +
                    x.plan.cascade.nodes.length +
                    ' 个节点的权重、参数、资源与连线。请核对每个节点的独立评估指标。'
                  : action === 'predict' && x.plan.cascade
                    ? '使用已批准的各节点模型，按画布顺序传递候选并生成最终名单。' +
                      (usesGPU(x.plan) ? '涉及 PyTorch 的节点会使用授权 GPU。' : '')
                    : action === 'predict' && x.plan.gpu
                      ? '使用已审批的模型检查点在授权 GPU 上执行 PyTorch 批量推理，由 Spark 接收结果。'
                      : instructions[action]}
            </p>
            {action === 'deliver' && ask.destination && validTarget(target) && (
              <>
                <div className="row">
                  <Database size={16} />
                  <b>
                    {target.database}.{target.table}
                  </b>
                </div>
                <Mapping target={target} />
                <code>{region(target, ask.destination)}</code>
              </>
            )}
            {action === 'publish' && !hidden && <Preview job={x} />}
            {review && (
              <Field label="审批意见">
                <input
                  required
                  maxLength={300}
                  placeholder="请记录依据与结论"
                  value={reason}
                  onChange={(e) => explain(e.target.value)}
                />
              </Field>
            )}
            <small>
              修订 {ask.job.revision} · {ask.job.digest}
            </small>
            {review && x.torch?.best_epoch ? (
              <small>
                最佳检查点 · Epoch {x.torch.best_epoch} · {x.torch.device}
              </small>
            ) : null}
            {review && x.model_digest && <small>模型摘要 {x.model_digest}</small>}
            {(action === 'publish' || action === 'deliver') && (
              <small>
                结果 {quantity(x.metrics?.result_rows)} 行 · {x.output_digest}
              </small>
            )}
            {problem && <p role="alert">{problem} 请返回核对任务记录，避免重复提交。</p>}
            {blocked && <p role="alert">{blocked} 已暂停提交，请返回刷新。</p>}
            {stale && <p role="alert">任务已更新，请返回重新核对。</p>}
            <div className="row">
              <span className="spacer" />
              <Button disabled={busy} onClick={close}>
                返回
              </Button>
              <Button
                primary
                busy={busy}
                disabled={
                  !ready ||
                  (review && !reason.trim()) ||
                  !!stale ||
                  !!problem ||
                  (action === 'publish' && !hasPreview(x)) ||
                  (action === 'deliver' && (!validTarget(target) || !hasPreview(x)))
                }
                onClick={send}
              >
                <ActionLabel>
                  {action === 'deliver'
                    ? '写入 Hive'
                    : action === 'benchmark'
                      ? '启动容量验收'
                      : '确认' + title(action)}
                </ActionLabel>
              </Button>
            </div>
          </div>
        </Modal>
      )}
    </Panel>
  )
}
