import { useCallback, useEffect, useReducer } from 'react'
import { Workbench, type Tools } from '../dashboard/Workbench'
import { FeaturesPage } from '../dashboard/Panels'
import { type Client, type V1, type Workspace } from '../api/client'
import * as check from '../api/check-v1'
import { useAction, address, saveAddress, useDraft, type Address } from '../shared/hooks'
import { Failure, Steps, Grid } from '../shared/ui'
import { Progress } from '../shared/Progress'
import { fresh, reducer, type Rules } from './reducer'
import { Source } from './Source'
import { StrategyForm, DataReport } from './Strategy'
import { BuildReport, Compare } from './Compare'
import { Publish } from './Live'

/** 单表、多表和匿名行为共用同一个工作流。 */
export function Task({
  client,
  workspace,
  discovery,
  samples,
  refresh,
}: Tools & {
  client: Client
  workspace: Workspace
  refresh: () => void
}) {
  const [state, dispatch] = useReducer(reducer, undefined, fresh)
  const { step, revision, dataset, build, job } = state
  const { run, busy, error, cancel } = useAction()
  const current = build ?? dataset
  const locked = busy || current?.status === 'running'
  useDraft(state.dirty)
  const load = useCallback(
    (job: Address, revision: number) => {
      void run(
        async (signal) => {
          const build =
            job.kind === 'builds'
              ? await client.request('/v1/builds/' + encodeURIComponent(job.id), check.Build, { signal })
              : undefined
          const dataset = await client.request(
            '/v1/datasets/' + encodeURIComponent(build?.dataset_id ?? job.id),
            check.Dataset,
            { signal },
          )
          return { dataset, build }
        },
        (result) => {
          dispatch({ type: 'received', job, revision, ...result })
          refresh()
        },
      )
    },
    [client, run, refresh],
  )
  useEffect(() => {
    const initial = address('v1')
    if (initial) load(initial, 0)
  }, [load])
  useEffect(() => {
    if (revision) saveAddress('v1', job)
  }, [job, revision])
  const accept = (dataset: V1['Dataset'], build?: V1['Build']) => {
    const job: Address = build
      ? { kind: 'builds', id: build.build_id }
      : { kind: 'datasets', id: dataset.dataset_id }
    dispatch({ type: 'received', dataset, build, revision, job })
    refresh()
  }
  function prepare(spec: V1['DatasetSpec']) {
    void run(
      () => client.create('/v1/datasets', check.Dataset, spec),
      (value) => accept(value),
    )
  }
  function generate(rules: Rules) {
    if (!dataset) return
    void run(
      () => client.create('/v1/builds', check.Build, { dataset_id: dataset.dataset_id, ...rules }),
      (build) => accept(dataset, build),
    )
  }
  const recent: Address[] = []
  for (const id of new Set([
    workspace.publishable_id,
    workspace.latest_build?.build_id,
    workspace.latest_ready_id,
    workspace.live.active_id,
  ]))
    if (id) recent.push({ kind: 'builds', id })
  for (const id of new Set([workspace.latest_materialized_id, workspace.latest_dataset_id]))
    if (id) recent.push({ kind: 'datasets', id })
  const max = build?.report
    ? 2
    : dataset?.status === 'ready' && dataset.mode === 'materialize' && dataset.spec.outputs?.catalog
      ? 1
      : 0
  return (
    <Workbench
      control={{ protocol: 'v1', client, workspace, refresh }}
      samples={samples}
      discovery={discovery}
      step={step}
      max={max}
      go={(step) => dispatch({ type: 'step', step })}
      busy={busy}
      recent={recent}
      dirty={state.dirty}
      restore={(item) => {
        load(item, revision)
      }}
      reset={() => {
        cancel()
        dispatch({ type: 'clear' })
      }}
      features={<FeaturesPage spec={state.spec} />}
      progress={
        <Progress
          client={client}
          protocol="v1"
          address={job}
          job={current}
          revision={revision}
          onDone={(job) => load(job, revision)}
        />
      }
    >
      <Steps
        steps={['选内容', '选依据', '核对与发布']}
        index={step}
        max={max}
        onChange={(step) => dispatch({ type: 'step', step })}
      />
      <Failure error={error} />
      {dataset?.report && <DataReport dataset={dataset} />}
      {step === 0 && (
        <Source
          state={state}
          dispatch={dispatch}
          client={client}
          workspace={workspace}
          discovery={discovery}
          prepare={prepare}
          busy={locked}
          refresh={refresh}
        />
      )}
      {step === 1 && dataset && (
        <StrategyForm
          dataset={dataset}
          workspace={workspace}
          rules={state.rules}
          onChange={(rules) => dispatch({ type: 'strategy', rules })}
          build={generate}
          busy={locked}
        />
      )}
      {step === 2 && build?.report && (
        <div key={build.build_id + '/' + workspace.live.generation}>
          <Compare protocol="v1" client={client} live={workspace.live} build={build} />
          <BuildReport build={build} />
          <Publish
            workspace={workspace}
            client={client}
            protocol="v1"
            refresh={refresh}
            buildId={build.build_id}
            digest={build.report.catalog_digest}
            complete={build.report.catalog_complete}
          />
        </div>
      )}
      {workspace.feedback_enabled && !!workspace.feedback_summary?.length && (
        <details>
          <summary>真实展示与反馈 · 最近 24 小时</summary>
          <Grid
            labels={['场景', '请求', '空结果', '展示', '点击', '完成', '未归因']}
            rows={workspace.feedback_summary.map((s) => [
              s.scene,
              s.requests,
              s.empty,
              s.impressions,
              s.clicked_impressions,
              s.completed_impressions,
              s.unmatched,
            ])}
          />
        </details>
      )}
    </Workbench>
  )
}
