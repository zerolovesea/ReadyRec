import { useConfirmation } from '../../shared/Confirm'
import { useCallback, useEffect, useReducer, useState } from 'react'
import { ArrowRight, FileUp, BadgeCheck } from 'lucide-react'
import { Workbench, type Tools } from '../../dashboard/Workbench'
import { Pipeline } from '../../dashboard/Panels'
import type { Client, V2 } from '../../api/client'
import * as guard from '../../api/check-v2'
import { useAction, address, saveAddress, useDraft, type Address } from '../../shared/hooks'
import { Failure, Steps, Grid, Select, display, JsonEditor, NumberInput } from '../../shared/ui'
import { Progress } from '../../shared/Progress'
import { Compare } from '../Compare'
import { Publish } from '../Live'
import { Features, Metrics } from './Features'
import { reduce, start } from './state'

type Course = V2['Course']
const titles = ['创建', '数据', '特征', '样本', '模型', '评估', '推荐', '交付']
function save(template: Course) {
  const file = new Blob([JSON.stringify(template, null, 2)], { type: 'application/json' })
  const href = URL.createObjectURL(file)
  const a = document.createElement('a')
  a.href = href
  a.download = 'course-task.json'
  a.click()
  setTimeout(() => URL.revokeObjectURL(href), 1000)
}

function Template({ value, update }: { value: Course; update: (value: Course) => void }) {
  const load = useAction()
  return (
    <>
      <h2>每日推荐未学课程</h2>
      <p>载入部署方提供的任务模板，或用三张合成表做本机实验。当前批次需预先登记。</p>
      <label className="upload template-upload">
        <FileUp size={22} /> 导入任务模板
        <input
          type="file"
          accept=".json"
          onChange={(event) => {
            const file = event.target.files?.[0]
            event.target.value = ''
            if (!file) return
            void load.run(async () => {
              if (file.size > 1024 * 1024) throw new Error('任务模板不能超过 1 MiB。')
              const parsed: unknown = JSON.parse(await file.text())
              if (!guard.Course(parsed)) throw new Error('请检查课程任务模板及模型计划的必填字段和格式。')
              return parsed
            }, update)
          }}
        />
      </label>
      <Failure error={load.error} />
      <div className="fields">
        <label>
          任务名
          <input value={value.name} onChange={(e) => update({ ...value, name: e.target.value })} />
        </label>
        <label>
          每日更新 · {value.schedule.zone}
          <input
            type="time"
            value={value.schedule.refresh_at}
            onChange={(e) =>
              update({ ...value, schedule: { ...value.schedule, refresh_at: e.target.value } })
            }
          />
        </label>
        <Select
          label="重新训练"
          items={['daily', 'weekly', 'manual'] as const}
          value={value.schedule.fit}
          labels={{ daily: '每天', weekly: '每周', manual: '手动' }}
          onChange={(fit) => update({ ...value, schedule: { ...value.schedule, fit } })}
        />
      </div>
      <p>
        场景 {value.scene} · 目标 {value.output.sink_id} · 计划仅供外部调度器使用，发布需人工审核。
      </p>
      <button disabled={!guard.Course(value)} onClick={() => save(value)}>
        导出任务模板
      </button>
    </>
  )
}

function Data({ task }: { task: Course }) {
  const { source, execution } = task
  return (
    <>
      <h2>确认数据来源</h2>
      <Pipeline stages={['主体与课程', '学习记录', '版本核对', '数据快照']} />
      <p>
        {source.driver} · {source.domain} · {source.batch_id} · 最近 {source.window_days} 天
      </p>
      <Grid
        labels={['角色', '逻辑表', '字段']}
        rows={Object.entries(source.relations).map(([key, { table, ...cols }]) => [
          key,
          table,
          Object.values(cols).join('、'),
        ])}
      />
      <p>
        {source.entity} · 事件按 {source.event_key} 关联 · {display(source.as_of)} 截至 ·{' '}
        {display(source.valid_until)} 失效
      </p>
      <p>
        授权 {source.grant_ref} · 水位 {source.watermark_ref}
      </p>
      <p>
        特征 {execution.features} · 训练 {execution.fit} · 批推 {execution.score} · {execution.buckets} 桶 ·
        预算 {execution.budget_ref}
      </p>
      <small>扫描量和出域许可请查看受控验收报告。</small>
    </>
  )
}

function DataReport({ dataset }: { dataset: V2['Dataset'] }) {
  const names: Record<string, string> = {
    targets: '目标人数',
    events: '行为',
    unmatched: '未匹配',
    ambiguous: '归属冲突',
    duplicates: '重复',
    cold: '冷启动',
    missing_parts: '缺失分片',
  }
  return (
    <details>
      <summary>数据快照 · {dataset.dataset_id}</summary>
      <p>
        批次 {dataset.source?.batch_id} · {dataset.source?.evidence}
      </p>
      <Grid labels={Object.values(names)} rows={[Object.keys(names).map((key) => dataset.counts?.[key])]} />
      {dataset.issues?.map((s) => (
        <p key={s}>{s}</p>
      ))}
      <small>特征签名</small>
      <code>{dataset.feature_digest}</code>
    </details>
  )
}

function ModelReport({ model }: { model: V2['Model'] }) {
  return (
    <>
      <p>
        {model.kind === 'experiment' ? '实验报告' : '生产拟合'} · {display(model.training_cutoff)} 截止 ·{' '}
        {model.model_id}
      </p>
      {Object.entries(model.report ?? {}).map(([scene, r]) => (
        <section key={scene}>
          <h3>{scene}</h3>
          <Grid
            labels={['可评估', '不可达', '未知', '未成熟', '归属冲突', '无后继']}
            rows={[[r.eligible, r.unreachable, r.unknown, r.immature, r.ambiguous, r.without_target]]}
          />
          <Metrics metrics={r.metrics} eligible={r.eligible} />
        </section>
      ))}
      <small>模型摘要</small>
      <code>{model.digest}</code>
      <small>
        基线 {model.baseline_id ?? '未提供'} · 审批状态 {model.approval}
      </small>
    </>
  )
}

function Plan({ task, change }: { task: Course; change: (plan: V2['Plan']) => void }) {
  const plan = task.model_plan
  return (
    <>
      <h2>选择模型与排序规则</h2>
      <p>
        按人保留最近 {plan.history.max_sessions} 个会话，每个会话最多 {plan.history.max_items}{' '}
        门课。排除范围覆盖完整观察期。
      </p>
      {Object.entries(plan.scenes).map(([scene, r]) => (
        <section key={scene}>
          <h3>
            {scene} · {r.recall.map((v) => (typeof v === 'string' ? v : v.name)).join(' → ')}
          </h3>
          <div className="fields">
            <NumberInput
              label="每类最多（0 不限制）"
              max={20}
              value={r.max_per_group ?? 0}
              min={0}
              onChange={(n) =>
                change({
                  ...plan,
                  scenes: { ...plan.scenes, [scene]: { ...r, max_per_group: n || undefined } },
                })
              }
            />
            <NumberInput
              label="候选池大小"
              max={200}
              value={r.pool_size}
              onChange={(n) =>
                change({ ...plan, scenes: { ...plan.scenes, [scene]: { ...r, pool_size: n } } })
              }
            />
          </div>
          <div className="fields">
            {r.recall.map((route, i) => (
              <NumberInput
                key={i}
                label={(typeof route === 'string' ? route : route.name) + ' 候选上限'}
                value={r.recall_limits?.[i] ?? r.pool_size}
                max={200}
                onChange={(n) => {
                  const limits = r.recall.map((_, j) => (j === i ? n : (r.recall_limits?.[j] ?? r.pool_size)))
                  change({ ...plan, scenes: { ...plan.scenes, [scene]: { ...r, recall_limits: limits } } })
                }}
              />
            ))}
          </div>
          <p>
            保底 {r.fallback} · {r.exclude_seen ? '排除已学' : '不排除已学'}
          </p>
        </section>
      ))}
      <JsonEditor label="编辑模型计划和分路限额" value={plan} check={guard.Plan} onChange={change} />
    </>
  )
}

/** 创建、拟合、审批与预测各自确认。演示证据绝不用于生产。 */
export function Batch({
  client,
  workspace,
  samples: observations,
  discovery,
  refresh,
}: Tools & {
  client: Client
  workspace: V2['Workspace']
  refresh: () => void
}) {
  const [state, dispatch] = useReducer(reduce, undefined, start)
  const { step, revision, template: task, job, dataset, model, build, bound } = state
  const { source, features, samples, execution } = task
  const [existing, setExisting] = useState('')
  const { run, error, busy } = useAction()
  const active = build ?? model ?? dataset
  const historical = dataset?.source?.evidence === 'historical'
  const locked = busy || active?.status === 'running'
  useDraft(state.dirty)
  const load = useCallback(
    (job: Address, revision: number, restoring: boolean) => {
      void run(
        async (signal) => {
          const path = '/v2/' + job.kind + '/' + encodeURIComponent(job.id)
          const build =
            job.kind === 'builds' ? await client.request(path, guard.Build, { signal }) : undefined
          const model =
            job.kind === 'models' ? await client.request(path, guard.Model, { signal }) : undefined
          const dataset =
            job.kind === 'datasets' ? await client.request(path, guard.Dataset, { signal }) : undefined
          return { dataset, model, build }
        },
        (result) => {
          dispatch({ type: 'load', job, revision, restoring, ...result })
          refresh()
        },
      )
    },
    [client, run, refresh],
  )
  useEffect(() => {
    const initial = address('v2')
    if (initial) load(initial, 0, true)
  }, [load])
  useEffect(() => {
    if (revision) saveAddress('v2', job)
  }, [job, revision])
  function change(template: Course) {
    dispatch({ type: 'template', template })
  }
  function go(step: number) {
    dispatch({ type: 'step', step })
  }
  function prepared(dataset: V2['Dataset']) {
    dispatch({ type: 'load', job: { kind: 'datasets', id: dataset.dataset_id }, revision, dataset })
    refresh()
  }
  function fitted(model: V2['Model']) {
    dispatch({ type: 'load', job: { kind: 'models', id: model.model_id }, revision, dataset, model })
    refresh()
  }
  function predicted(build: V2['Build']) {
    dispatch({ type: 'load', job: { kind: 'builds', id: build.build_id }, revision, dataset, model, build })
    refresh()
  }
  function done(job: Address) {
    const path = '/v2/' + job.kind + '/' + encodeURIComponent(job.id)
    if (job.kind === 'datasets')
      void run((signal) => client.request(path, guard.Dataset, { signal }), prepared)
    if (job.kind === 'models') void run((signal) => client.request(path, guard.Model, { signal }), fitted)
    if (job.kind === 'builds') void run((signal) => client.request(path, guard.Build, { signal }), predicted)
  }
  function fit(kind: V2['Fit']['kind']) {
    if (!dataset?.source || !bound) return
    const plan = { ...task.model_plan, dataset_id: dataset.dataset_id }
    const spec: V2['Fit'] = {
      kind,
      plan,
      training_cutoff: kind === 'experiment' ? plan.split.train_end : dataset.source.as_of,
      evaluation_k: task.top_k,
      baseline_id:
        kind === 'production' && model?.kind === 'experiment' && model.status === 'ready'
          ? model.model_id
          : undefined,
    }
    void run(() => client.create('/v2/models', guard.Model, spec), fitted)
  }
  const ask = useConfirmation()
  async function review(action: V2['Review']['action']) {
    const revoke = action === 'revoke'
    if (
      !model?.digest ||
      !(await ask({
        title: revoke ? '撤销生产模型？' : '批准生产使用？',
        label: revoke ? '确认撤销' : '批准使用',
        danger: revoke,
        message: revoke
          ? '此操作不可撤销，依赖该模型的名单也将失效。'
          : '请确认已核对权重摘要、评估结果和执行成本。批准后可用该模型生成推荐，发布仍需单独确认。',
        identity: model.digest,
        details: [
          ['模型编号', model.model_id],
          ['训练截止', display(model.training_cutoff)],
        ],
      }))
    )
      return
    const spec: V2['Review'] = {
      action,
      digest: model.digest,
      expected_generation: workspace.live.generation,
    }
    void run(async (signal) => {
      try {
        return await client.request(
          '/v2/models/' + encodeURIComponent(model.model_id) + '/approval',
          guard.Model,
          { method: 'PUT', body: JSON.stringify(spec), signal },
        )
      } finally {
        refresh()
      }
    }, fitted)
  }
  function predict() {
    if (!model || !dataset?.source || !bound) return
    const spec: V2['Predict'] = {
      dataset_id: dataset.dataset_id,
      model_id: model.model_id,
      as_of: dataset.source.as_of,
      scenes: Object.keys(task.model_plan.scenes).sort(),
      top_k: task.top_k,
    }
    void run(() => client.create('/v2/predictions', guard.Build, spec), predicted)
  }
  const max =
    build?.status === 'ready'
      ? 7
      : model?.approval === 'approved' && bound
        ? 6
        : model
          ? 5
          : dataset?.status === 'ready'
            ? 4
            : 3
  return (
    <Workbench
      control={{ protocol: 'v2', client, workspace, refresh }}
      samples={observations}
      discovery={discovery}
      step={step}
      max={max}
      go={go}
      busy={busy}
      recent={workspace.recent_jobs}
      dirty={state.dirty}
      restore={(item) => {
        load(item, revision, true)
      }}
      reset={() => {
        dispatch({ type: 'reset' })
      }}
      progress={
        <Progress
          client={client}
          protocol="v2"
          address={job}
          job={active}
          revision={revision}
          onDone={done}
        />
      }
    >
      <Steps steps={titles} index={step} max={max} onChange={go} />

      <Failure error={error} />
      {!bound && <p className="warning">仅恢复了任务和报告。继续编辑请从创建步骤重新载入原模板。</p>}
      {bound && source.evidence !== 'historical' && (
        <p className="warning">当前是演示数据，仅支持实验和报告，不能批准生产或发布。</p>
      )}
      {dataset?.status === 'ready' && <DataReport dataset={dataset} />}
      <fieldset disabled={locked}>
        {step === 0 && <Template value={task} update={change} />}
        {step === 1 && <Data task={task} />}
        {step === 2 && <Pipeline stages={['输入关系', '时间窗', '生成特征', '训练样本']} />}
        {step === 2 && <Features value={features} change={(features) => change({ ...task, features })} />}
        {step === 3 && (
          <>
            <h2>按时点生成样本</h2>
            <p>
              正向行为 {samples.positive.join('、')} · 按 {samples.dedup.join('、')} 去重，取首次可见行为。
            </p>
            <p>排除范围 {samples.exclude_scenes.join('、')} · 测试集不参与训练。无后继不作为负例。</p>
            <label>
              正向行为（用逗号分隔）
              <input
                value={samples.positive.join(',')}
                onChange={(event) =>
                  change({ ...task, samples: { ...samples, positive: event.target.value.split(/[,，]/) } })
                }
              />
            </label>
            <Grid
              labels={['训练截止', '验证截止', '测试截止', '完整水位']}
              rows={[
                [
                  task.model_plan.split.train_end,
                  task.model_plan.split.valid_end,
                  task.model_plan.split.test_end,
                  task.model_plan.split.complete_through,
                ].map(display),
              ]}
            />
          </>
        )}
        {step < 4 && (
          <JsonEditor
            label="高级模板 · 数据、特征、样本和执行配置"
            value={task}
            check={guard.Course}
            onChange={change}
          />
        )}
        {step === 4 && bound && (
          <>
            <Plan task={task} change={(plan) => dispatch({ type: 'plan', plan })} />
            {historical && (
              <details>
                <summary>复用已批准模型</summary>
                <label>
                  模型编号
                  <input value={existing} onChange={(e) => setExisting(e.target.value)} />
                </label>
                <button
                  disabled={!existing}
                  onClick={() =>
                    void run(
                      (signal) =>
                        client.request('/v2/models/' + encodeURIComponent(existing), guard.Model, { signal }),
                      fitted,
                    )
                  }
                >
                  读取模型
                </button>
              </details>
            )}
          </>
        )}
        {step === 5 && model?.status === 'ready' && (
          <>
            <ModelReport model={model} />
            {model.kind === 'production' && model.approval !== 'revoked' && (
              <div className="row approval">
                <BadgeCheck size={20} />
                <strong>{model.approval === 'pending' ? '生产模型待审核' : '已批准生产使用'}</strong>
                {model.approval === 'pending' && (
                  <button className="primary" onClick={() => review('approve')}>
                    批准生产模型
                  </button>
                )}
                <button className="danger" onClick={() => review('revoke')}>
                  撤销模型
                </button>
              </div>
            )}
          </>
        )}
        {step === 6 && bound && (
          <>
            <h2>生成全场景名单</h2>
            <p>
              使用 {model?.model_id} 和 {dataset?.dataset_id} 独立批推。
            </p>
            <NumberInput
              label="每人最多推荐几门"
              value={task.top_k}
              onChange={(k) => dispatch({ type: 'limit', k })}
            />
            {!!build?.failed_buckets?.length && <p>失败桶 {build.failed_buckets.join('、')}</p>}
          </>
        )}
        {step === 7 && build?.status === 'ready' && (
          <div key={build.build_id + '/' + workspace.live.generation}>
            <Compare client={client} protocol="v2" live={workspace.live} build={build} />
            <Grid
              labels={['场景', '处理人数', '有结果', '空', '不足', '冷启动', '明细行']}
              rows={
                build.coverage?.map((c) => [
                  c.scene,
                  c.processed,
                  c.nonempty,
                  c.empty,
                  c.short,
                  c.cold,
                  c.rows,
                ]) ?? []
              }
            />
            <Publish
              client={client}
              protocol="v2"
              refresh={refresh}
              workspace={workspace}
              buildId={build.build_id}
              digest={build.catalog_digest}
              complete={build.catalog_complete}
            />
          </div>
        )}
        <div className="actions">
          {step < 3 && (
            <button className="primary" disabled={!guard.Course(task)} onClick={() => go(step + 1)}>
              下一步 <ArrowRight size={15} />
            </button>
          )}
          {step === 3 && (
            <button
              className="primary"
              disabled={!bound || !guard.Course(task)}
              onClick={() =>
                void run(
                  () =>
                    client.create('/v2/datasets', guard.Dataset, { source, features, samples, execution }),
                  prepared,
                )
              }
            >
              准备数据
            </button>
          )}
          {step === 4 && bound && (
            <button
              className="primary"
              disabled={!guard.Plan(task.model_plan)}
              onClick={() => fit('experiment')}
            >
              训练实验模型
            </button>
          )}
          {(step === 4 || (step === 5 && model?.kind === 'experiment')) && bound && historical && (
            <button onClick={() => fit('production')}>生产拟合</button>
          )}
          {step === 5 && bound && model?.approval === 'approved' && (
            <button className="primary" onClick={() => go(6)}>
              设置推荐数量
            </button>
          )}
          {step === 6 && bound && (
            <button
              className="primary"
              disabled={model?.approval !== 'approved' || !historical || task.top_k < 1 || task.top_k > 20}
              onClick={predict}
            >
              生成推荐
            </button>
          )}
        </div>
      </fieldset>
    </Workbench>
  )
}
