import { TaskTemplate } from './TaskTemplate'
import { Tune, StrategySummary } from './Tune'
import { algorithms, problem } from './strategy'
import { projectionInvalidated, historicalList, sparkRolledBack, rollbackNotice } from '../availability'
import { useCallback, useEffect, useReducer, useState } from 'react'
import {
  ArrowRight,
  BadgeCheck,
  CalendarDays,
  Layers3,
  LockKeyhole,
  Server,
  Plus,
  RotateCw,
} from 'lucide-react'
import type { Client, V2 } from '../../api/client'
import * as guard from '../../api/check-v2'
import { Workbench, type Tools } from '../../dashboard/Workbench'
import { Pipeline } from '../../dashboard/Panels'
import { useConfirmation } from '../../shared/Confirm'
import { address, saveAddress, useAction, useDraft, type Address } from '../../shared/hooks'
import { Progress } from '../../shared/Progress'
import { Failure, Grid, Steps } from '../../shared/ui'
import { Compare } from '../Compare'
import { Publish } from '../Live'
import {
  addressOf,
  changeDraft,
  startDraft,
  fit,
  furthest,
  latest,
  phase,
  predict,
  restoreChain,
  type Chain,
} from './chain'
import './spark.css'

type Profile = V2['SparkWorkspace']
type Props = Tools & { client: Client; workspace: V2['Workspace']; profile: Profile; refresh: () => void }

const roles: Record<string, string> = {
  subjects: '主体',
  catalog: '目录',
  interactions: '行为',
  catalog_history: '目录历史',
  subject_history: '主体历史',
  signals: '特征信号',
  bindings: '号码绑定',
}
const counts: Record<string, string> = {
  targets: '目标人数',
  'features.user': '主体特征',
  'features.item': '内容特征',
  facts: '有效行为',
  exclusions: '排除记录',
  duplicates: '重复行为',
}
const metrics: Record<string, string> = {
  neighbors: '相似关系',
  popular: '热门内容',
  content: '内容索引',
  metrics: '评估记录',
  transformer: '转换参数',
}
const states = {
  initial: '待准备',
  invalidated: '投影失效',
  preparing: '数据准备中',
  prepared: '数据已就绪',
  fitting: '拟合中',
  pending: '模型待审核',
  approved: '已批准',
  revoked: '已撤销',
  predicting: '推理中',
  predicted: '名单待核对',
  published: '已发布',
  failed: '作业失败',
  cancelled: '已取消',
}
const operations = {
  split_set: '分隔去重',
  count: '计数',
  count_distinct: '去重计数',
  sequence: '时间序列',
  jaccard: '集合相似度',
  as_of: '时点特征',
}
function utcTime(value: string) {
  return new Date(value).toISOString().slice(0, 16).replace('T', ' ') + ' UTC'
}

function Source({ profile }: { profile: Profile }) {
  const { source, execution } = profile.prepare
  return (
    <>
      <Pipeline
        stages={['历史快照', source.window_days + ' 天窗口', 'Spark SQL', execution.buckets + ' 个分桶']}
      />
      <h2>已登记数据源</h2>
      <p>
        {source.domain} · {source.driver} · 批次 {source.batch_id} · 截止 {utcTime(source.as_of)}
      </p>
      <Grid
        labels={['数据角色', '逻辑表', '字段数']}
        rows={Object.entries(source.relations).map(([name, r]) => [
          roles[name] ?? name,
          r.table,
          Object.keys(r).length - 1,
        ])}
      />
      <small>
        授权 {source.grant_ref} · 水位 {source.watermark_ref} · 预算 {execution.budget_ref}
      </small>
    </>
  )
}

function Features({ profile }: { profile: Profile }) {
  const { features, samples } = profile.prepare
  return (
    <>
      <h2>特征与观察窗口</h2>
      <p>
        按 {samples.dedup.join('、')} 去重，保留首次可见行为。正向行为 {samples.positive.join('、')}。
      </p>
      <Grid
        labels={['特征', '转换', '来源', '窗口']}
        rows={features.map((f) => [
          f.name,
          operations[f.op],
          'source' in f ? (roles[f.source] ?? f.source) : f.inputs.join('、'),
          'days' in f ? f.days + ' 天' : '—',
        ])}
      />
      <small>已学排除 {samples.exclude_scenes.join('、')} · 服务端按登记计划处理，控制台仅接收统计。</small>
    </>
  )
}

function Training({ dataset }: { dataset: V2['Dataset'] }) {
  return (
    <>
      <details className="snapshot">
        <summary>
          <h2>数据准备结果</h2>
          <span>快照与特征摘要</span>
        </summary>
        <code>{dataset.dataset_id}</code>
        <code>{dataset.feature_digest}</code>
        {dataset.issues?.map((v) => (
          <p key={v}>{v}</p>
        ))}
      </details>
      <div className="spark-counts">
        {Object.entries(counts).map(([key, label]) => (
          <div key={key}>
            <small>{label}</small>
            <b>{dataset.counts?.[key]?.toLocaleString('zh-CN') ?? '—'}</b>
          </div>
        ))}
      </div>
    </>
  )
}

function Report({ model }: { model: V2['Model'] }) {
  return (
    <>
      <h2>训练产物</h2>
      {model.strategy && <StrategySummary strategy={model.strategy} />}
      <p>
        拟合截止 {model.training_cutoff ? utcTime(model.training_cutoff) : '未提供'} ·{' '}
        已登记计划的生产拟合结果，以下为各类产物行数。
      </p>
      {model.artifact_counts ? (
        <div className="spark-counts artifacts">
          {Object.entries(model.artifact_counts).map(([key, value]) => (
            <div key={key}>
              <small>{metrics[key] ?? key}</small>
              <b>{value.toLocaleString('zh-CN')}</b>
            </div>
          ))}
        </div>
      ) : (
        <p className="warning">未返回训练产物统计，请核对作业。</p>
      )}
      <small>模型编号</small>
      <code>{model.model_id}</code>
      <small>权重摘要</small>
      <code>{model.digest}</code>
    </>
  )
}

/** 专用部署仅按服务器登记的计划提交。模型批准、预测、发布和交付均需独立操作。 */
export function Spark({ client, workspace, profile, refresh, samples, discovery }: Props) {
  const invalid = projectionInvalidated(workspace)
  const [{ chain, step, settings, dirty, revision, name }, dispatch] = useReducer(
    changeDraft,
    profile,
    startDraft,
  )
  function go(step: number) {
    dispatch({ type: 'visit', step })
  }
  useDraft(dirty && !invalid)
  const { dataset, model, build } = chain
  const strategy = build?.strategy ?? model?.strategy ?? settings
  const active = build ?? model ?? dataset
  const job = addressOf(chain)
  const rollback = sparkRolledBack(workspace)
  const historyOnly = build?.status === 'ready' && historicalList(workspace, build.build_id)
  // 批推完成后，等待 workspace 确认新的 publishable_id 再显示预览入口。
  const waiting =
    historyOnly &&
    !workspace.recent_jobs.some((j) => j.kind === 'builds' && j.id === build.build_id && j.status === 'ready')
  const status = phase(chain, workspace.live)
  const max = furthest(chain)
  const ask = useConfirmation()
  const { busy, error, run, cancel } = useAction()
  const [initial] = useState(() => {
    if (invalid) return undefined
    const saved = address('v2')
    return saved && workspace.recent_jobs.some((j) => j.kind === saved.kind && j.id === saved.id)
      ? saved
      : latest(workspace)
  })
  const commit = useCallback(
    (next: Chain) => {
      dispatch({ type: 'saved', chain: next })
      saveAddress('v2', addressOf(next))
      refresh()
    },
    [refresh],
  )
  const load = useCallback(
    (target: Address) => {
      void run((signal) => restoreChain(client, target, signal), commit)
    },
    [client, run, commit],
  )
  useEffect(() => {
    if (invalid) {
      cancel()
      saveAddress('v2')
      dispatch({ type: 'reset' })
    } else if (initial) load(initial)
  }, [initial, load, invalid, cancel])
  const blocked = busy || active?.status === 'running'
  const control = { protocol: 'v2' as const, workspace, client, refresh }
  function reset() {
    cancel()
    saveAddress('v2')
    dispatch({ type: 'reset' })
    refresh()
  }
  function open() {
    const target = latest(workspace)
    if (target) load(target)
    else reset()
  }
  function prepare() {
    void run(
      () => client.create('/v2/datasets', guard.Dataset, profile.prepare),
      (dataset) => commit({ dataset }),
    )
  }
  function train() {
    if (!dataset || dataset.status !== 'ready' || problem(settings)) return
    void run(
      () => client.create('/v2/models', guard.Model, fit(profile, dataset, settings)),
      (model) => commit({ dataset, model }),
    )
  }
  async function review(action: V2['Review']['action']) {
    if (!model?.digest || model.status !== 'ready') return
    const revoke = action === 'revoke'
    if (
      !(await ask({
        title: revoke ? '撤销模型？' : '批准本次拟合？',
        label: revoke ? '确认撤销' : '批准使用',
        danger: revoke,
        message: revoke
          ? '撤销后依赖该模型的名单也将失效。'
          : '请确认已核对训练产物与权重摘要。审批通过后可提交批量推理，发布需单独确认。',
        identity: model.digest,
        details: [
          ['任务', profile.name],
          ['算法', algorithms[strategy.algorithm]],
          ['每人最多', strategy.top_k + ' 项'],
          ['业务日', profile.business_date],
          ['用途', profile.purpose === 'public_replay' ? '公开回放' : '推荐'],
        ],
      }))
    )
      return
    const spec: V2['Review'] = {
      action,
      digest: model.digest,
      expected_generation: workspace.live.generation,
    }
    void run(
      async (signal) => {
        try {
          return await client.request(
            '/v2/models/' + encodeURIComponent(model.model_id) + '/approval',
            guard.Model,
            { method: 'PUT', signal, body: JSON.stringify(spec) },
          )
        } catch (e) {
          refresh()
          throw e
        }
      },
      (result) => commit({ dataset, model: result }),
    )
  }
  function score() {
    if (!dataset || !model || model.approval !== 'approved' || model.dataset_id !== dataset.dataset_id) return
    void run(
      () => client.create('/v2/predictions', guard.Build, predict(profile, dataset, model)),
      (build) => commit({ dataset, model, build }),
    )
  }
  const interrupted = status === 'cancelled' || status === 'failed'
  const replay = profile.purpose === 'public_replay'
  const stage =
    busy || waiting
      ? 'loading'
      : error
        ? 'error'
        : historyOnly
          ? 'historical'
          : status === 'published' && !workspace.live.enabled
            ? 'paused'
            : status
  return (
    <Workbench
      control={control}
      samples={samples}
      discovery={discovery}
      step={step}
      max={max}
      go={go}
      recent={workspace.recent_jobs}
      dirty={dirty}
      hideDelivery={historyOnly}
      published={stage === 'published'}
      restore={load}
      reset={open}
      busy={busy}
      progress={
        !invalid && (
          <Progress
            milestones
            protocol="v2"
            client={client}
            address={job}
            job={active}
            revision={revision}
            onDone={load}
          />
        )
      }
    >
      <Steps steps={['来源', '特征', '训练', '审核', '推理']} index={step} max={max} onChange={go} />
      <section className="spark" data-spark-purpose={profile.purpose} data-spark-stage={stage}>
        <div className="spark-rail">
          <strong>
            <Server size={17} />
            {profile.name}
          </strong>
          <span>
            <Layers3 size={15} />
            {profile.queue}
          </span>
          <span>
            <CalendarDays size={15} />
            {profile.business_date}
          </span>
          <span>
            <LockKeyhole size={15} />
            {replay ? '公开回放' : '已登记计划'}
          </span>
          <span className="spark-state">
            <i
              className={
                'signal ' +
                (blocked || historyOnly || stage === 'paused'
                  ? 'verm'
                  : status === 'failed' || error
                    ? 'red'
                    : 'green')
              }
            />
            {busy || waiting
              ? '同步作业'
              : historyOnly
                ? rollback
                  ? '历史名单 · 已停用'
                  : '历史名单 · 仅统计'
                : status === 'published' && !workspace.live.enabled
                  ? '已发布 · 仍暂停'
                  : states[status]}
          </span>
          {(job || !!error) && (
            <button
              className="quiet"
              onClick={async () => {
                if (
                  !dirty ||
                  (await ask({
                    title: '放弃当前配置？',
                    label: '放弃修改',
                    message: '未提交的算法配置将被清除。已保存的数据和模型仍可在版本中查看。',
                    danger: true,
                  }))
                )
                  reset()
              }}
              disabled={blocked}
              title="重新从登记的数据源开始，保留已发布名单和历史任务"
            >
              <Plus size={16} />
              新建任务
            </button>
          )}
        </div>
        {rollback && (
          <p className="warning" role="status">
            {rollbackNotice}
          </p>
        )}
        <Failure error={error} />
        {!!error && <button onClick={job ? () => load(job) : open}>重新核对作业</button>}
        {interrupted && (
          <div className="spark-retry">
            {step !== max ? (
              <button onClick={() => go(max)}>回到中断步骤</button>
            ) : dataset && (!build || model) ? (
              <p>已保留原任务的上游配置。核对后可重新提交此步骤。</p>
            ) : (
              <p>原任务未返回上游版本，请在最近任务中选择原数据快照或获批模型，或从已登记数据源新建任务。</p>
            )}
          </div>
        )}
        <fieldset key={step} disabled={blocked}>
          {step === 0 && <Source profile={profile} />}
          {step === 1 && <Features profile={profile} />}
          {step === 2 && dataset && (
            <>
              <Training dataset={dataset} />
              {model?.status === 'ready' || model?.status === 'running' ? (
                <>
                  <StrategySummary strategy={strategy} />
                  {model.status === 'ready' && (
                    <button
                      onClick={() => {
                        dispatch({ type: 'adjust', settings })
                        saveAddress('v2', { kind: 'datasets', id: dataset.dataset_id })
                      }}
                    >
                      调整策略并重新训练
                    </button>
                  )}
                </>
              ) : (
                <Tune
                  profile={profile}
                  value={settings}
                  update={(next) => {
                    if (model) saveAddress('v2', { kind: 'datasets', id: dataset.dataset_id })
                    dispatch({ type: 'adjust', settings: next })
                  }}
                />
              )}
            </>
          )}
          {step === 3 && model && (
            <>
              <Report model={model} />
              <div className="row approval">
                <BadgeCheck size={19} />
                <strong>
                  {model.approval === 'pending'
                    ? '等待审批'
                    : model.approval === 'approved'
                      ? '已批准使用'
                      : '模型已撤销'}
                </strong>
                {model.approval === 'pending' && (
                  <button className="primary" onClick={() => review('approve')}>
                    批准模型
                  </button>
                )}
                {model.approval === 'approved' && (
                  <button className="danger" onClick={() => review('revoke')}>
                    撤销模型
                  </button>
                )}
              </div>
            </>
          )}
          {step === 4 && build?.status !== 'ready' && (
            <>
              <Pipeline stages={['获批模型', '生成候选', '排除已学', '排序与补位']} />
              <h2>批量推理</h2>
              <StrategySummary strategy={strategy} />
              <p>
                场景 home · 业务日 {profile.business_date} · 目标 {profile.sink_id}
              </p>
              <small>
                模型 {model?.model_id ?? '未返回'} · 数据 {dataset?.dataset_id ?? '未返回'}
              </small>
              {!!build?.failed_buckets?.length && (
                <p className="warning">失败桶 {build.failed_buckets.join('、')}</p>
              )}
            </>
          )}
          {step === 4 && build?.status === 'ready' && (
            <div className="spark-result" key={build.build_id + '/' + workspace.live.generation}>
              <h2>{waiting ? '正在核对名单' : historyOnly ? '历史覆盖统计' : '名单覆盖'}</h2>
              <StrategySummary strategy={strategy} />
              <Grid
                labels={['场景', '处理人数', '有结果', '空结果', '不足', '冷启动', '明细行']}
                rows={(build.coverage ?? []).map((c) => [
                  c.scene,
                  c.processed,
                  c.nonempty,
                  c.empty,
                  c.short,
                  c.cold,
                  c.rows,
                ])}
              />
              {historyOnly ? (
                waiting ? (
                  <p>等待工作区确认可审核版本。</p>
                ) : (
                  !rollback && <p>历史名单仅提供覆盖统计，单人预览只对当前名单与待审核名单开放。</p>
                )
              ) : (
                <>
                  <Compare
                    standalone={rollback}
                    maxResults={build.strategy?.top_k ?? model?.strategy?.top_k}
                    client={client}
                    protocol="v2"
                    live={workspace.live}
                    build={build}
                  />
                  <Publish
                    {...control}
                    buildId={build.build_id}
                    digest={build.catalog_digest}
                    complete={build.catalog_complete}
                  />
                </>
              )}
            </div>
          )}
          <div className="actions">
            {step === 2 && dataset?.status === 'ready' && model?.status !== 'running' && (
              <TaskTemplate
                key={dataset.dataset_id}
                profile={profile}
                settings={settings}
                name={name}
                rename={(name) => dispatch({ type: 'name', name })}
                apply={(task) => {
                  saveAddress('v2', { kind: 'datasets', id: dataset.dataset_id })
                  dispatch({ type: 'adjust', ...task })
                }}
              />
            )}
            {step === 0 && (
              <button className="primary" onClick={() => go(1)}>
                核对特征
                <ArrowRight size={16} />
              </button>
            )}
            {step === 1 && (!dataset || dataset.status !== 'ready') && (
              <button className="primary" onClick={prepare} disabled={!!error && !dataset}>
                {interrupted ? (
                  <>
                    <RotateCw size={15} />
                    重试数据准备
                  </>
                ) : (
                  '提交数据准备'
                )}
                <ArrowRight size={16} />
              </button>
            )}
            {step === 2 && dataset?.status === 'ready' && (!model || model.status !== 'ready') && (
              <button className="primary" onClick={train} disabled={!!problem(settings)}>
                {interrupted ? (
                  <>
                    <RotateCw size={15} />
                    重试模型训练
                  </>
                ) : (
                  '提交模型训练'
                )}
                <ArrowRight size={16} />
              </button>
            )}
            {step > 0 && step < max && (
              <button className="primary" onClick={() => go(step + 1)}>
                下一步
                <ArrowRight size={16} />
              </button>
            )}
            {step === 4 && model?.approval === 'approved' && build?.status !== 'ready' && (
              <button className="primary" onClick={score}>
                {interrupted ? (
                  <>
                    <RotateCw size={15} />
                    重试批量推理
                  </>
                ) : (
                  '提交批量推理'
                )}
                <ArrowRight size={16} />
              </button>
            )}
          </div>
        </fieldset>
      </section>
    </Workbench>
  )
}
