import { useState } from 'react'
import { ArrowRight, Box, Cpu, Search, Server } from 'lucide-react'
import {
  active,
  isBenchmark,
  isSelection,
  modelLabel,
  modelSearch,
  root,
  route,
  stateText,
  usesGPU,
  type Graph,
  type Job,
} from '../spark/model'
import { algorithm } from '../trainer/catalog'
import type { Run } from '../trainer/types'
import { Button, Modal, Panel, useResource, type StudioProps } from '../ui'
import { ActionLabel, Indicator } from '../Motion'
import { clusterStep } from './cluster'

type Props = Pick<StudioProps, 'api' | 'go'> & {
  runs: Run[]
  selected: string[]
  choose: (run: Run) => void
}

// A graph's state moves past approved while it keeps the same sealed model.
// A failed training job has no approval, unlike a failed prediction retry.
function deployable(job: Job) {
  const key = job.plan?.config?.algorithm
  return !!job.id && !!key && !job.plan.snapshot && !isSelection(key) && !isBenchmark(job)
}
function approved(job: Job) {
  return (
    ['approved', 'predicting', 'predicted', 'published', 'writing', 'delivered', 'checking'].includes(
      job.state,
    ) ||
    (!!job.approved_at && ['failed', 'cancelled', 'unknown'].includes(job.state) && job.phase !== 'train')
  )
}

type QueueProps = Pick<Props, 'api' | 'go'>
const filters = { all: '全部', todo: '待处理', running: '运行中', done: '已核验' }
type Filter = keyof typeof filters

export function ClusterDelivery({ api, go }: QueueProps) {
  return (
    <Panel toolbar={<DeliveryMode go={go} cluster />}>
      <div className="dlv-content stack dlv-cluster">
        <h2>集群推理与 Hive 交付</h2>
        <Versions api={api} go={go} cluster />
      </div>
    </Panel>
  )
}

export function DeliveryMode({ go, cluster = false }: Pick<Props, 'go'> & { cluster?: boolean }) {
  return (
    <div className="dlv-switch" role="group" aria-label="部署环境">
      <Indicator value={Number(cluster)} />
      <button
        type="button"
        aria-pressed={!cluster}
        onClick={() => {
          if (cluster) go('deploy')
        }}
      >
        本机
      </button>
      <button
        type="button"
        aria-pressed={cluster}
        onClick={() => {
          if (!cluster) go('deploy', 'cluster')
        }}
      >
        集群与 Hive
      </button>
    </div>
  )
}

function Versions(props: (Props & { cluster?: false }) | (QueueProps & { cluster: true })) {
  const { api, go, cluster } = props
  const [query, search] = useState('')
  const [filter, select] = useState<Filter>('all')
  const { data, loading, error, refresh } = useResource<Graph>(api, root, 10000)
  const local = cluster
    ? []
    : props.runs.map((run) => ({
        id: run.id,
        config: run,
        engine: '本机 CPU',
        model: algorithm(run.algorithm).name,
        keywords: run.algorithm,
        feature: run.feature_name,
        status: props.selected.includes(run.id) ? '当前画布' : '新建草稿',
        created: run.created_at,
        open: () => props.choose(run),
        todo: '',
        group: 'all',
      }))
  const jobs = (data?.items ?? [])
    .filter((job) => deployable(job) && (cluster || approved(job)))
    .map((job) => {
      const step = clusterStep(job)
      return {
        id: job.id,
        config: job.plan.config,
        engine: usesGPU(job.plan) ? (job.plan.cascade ? 'Spark + PyTorch GPU' : 'PyTorch GPU') : 'Spark CPU',
        model: modelLabel(job.plan),
        keywords: modelSearch(job.plan),
        feature:
          (job.plan.hive ? 'Hive · ' : '') + (job.plan.feature_name || job.plan.config.feature_version || ''),
        status: step.complete ? '已交付 · 已核验' : stateText(job.plan.config.algorithm, job.state),
        created: job.updated_at || job.created_at,
        group: step.complete ? 'done' : active(job) ? 'running' : job.state === 'rejected' ? 'all' : 'todo',
        todo: data?.enabled && !error ? step.action : '查看任务',
        open: () => go('spark', route(job.id)),
      }
    })
  const term = query.trim().toLowerCase()
  const options = [...local, ...jobs]
    .filter(({ id, config, engine, model, keywords, feature, status, todo }) =>
      [id, config.name, config.version_name, keywords, model, feature, engine, status, todo]
        .join(' ')
        .toLowerCase()
        .includes(term),
    )
    .sort((a, b) => (b.created ?? '').localeCompare(a.created ?? ''))
  const matches = options.filter((item) => filter === 'all' || item.group === filter)
  return (
    <div className="stack dlv-picker">
      <p className="muted">
        {cluster
          ? '在原训练任务中审批、推理并核对样本。发布后可写入授权的 Hive 分区，按交付号回查。'
          : '本机模型可交付文件或提供在线查询。集群版本在原任务中继续推理和 Hive 交付，保留本机草稿。'}
      </p>
      {cluster && (
        <div className="dlv-switch" role="group" aria-label="按集群进度筛选">
          <Indicator value={filter} />
          {(Object.keys(filters) as Filter[]).map((key) => (
            <button type="button" key={key} aria-pressed={filter === key} onClick={() => select(key)}>
              {filters[key]}{' '}
              <small>
                {key === 'all' ? options.length : options.filter((item) => item.group === key).length}
              </small>
            </button>
          ))}
        </div>
      )}
      <div className="dlv-search">
        <Search size={15} />
        <input
          type="search"
          aria-label={cluster ? '搜索集群任务' : '搜索已批准模型'}
          placeholder={cluster ? '搜索任务号、模型、特征或下一步' : '搜索模型、版本、算法、特征或运行环境'}
          value={query}
          onChange={(event) => search(event.target.value)}
        />
      </div>
      {loading && <small role="status">正在读取集群版本…</small>}
      {error ? (
        <div className="row" role="alert">
          集群版本读取失败
          <Button onClick={refresh}>重试</Button>
        </div>
      ) : data && !data.enabled ? (
        <small>{data.reason || '提交端未连接'}，集群任务仅可查看。</small>
      ) : null}
      {matches.length ? (
        <div className="dlv-options">
          {matches.map(({ id, config, engine, model, feature, status, todo, group, open }) => {
            const Icon = engine === '本机 CPU' ? Cpu : Server
            return (
              <button key={id} className="dlv-model" type="button" title={id} onClick={open}>
                <span className="row">
                  <Icon />
                  {engine}
                </span>
                <span>
                  <b>
                    {config.name} · {config.version_name}
                  </b>
                  <small>
                    {model} · {feature || config.feature_version}
                  </small>
                </span>
                <span className="dlv-task" data-group={group}>
                  <small>{status}</small>
                  {todo}
                </span>
                <ArrowRight />
              </button>
            )
          })}
        </div>
      ) : !loading ? (
        <p role="status">
          {cluster
            ? filter !== 'all' || term
              ? '当前筛选下没有匹配的任务。'
              : !error && '暂无集群预测任务。快照训练、特征筛选和容量验收只生成评估记录。'
            : term
              ? '没有匹配的版本'
              : error
                ? '暂无已批准的本机模型'
                : '暂无已批准的预测模型'}
        </p>
      ) : null}
      <div className="row">
        {!cluster && <Button onClick={() => go('versions')}>模型仓库</Button>}
        {cluster ? (
          <Button onClick={() => go('settings')}>计算与设置</Button>
        ) : (
          <Button onClick={() => go('deploy', 'cluster')}>查看集群待办</Button>
        )}
        <Button primary={cluster && !jobs.length} onClick={() => go('spark', 'graph')}>
          {cluster && !jobs.length ? <ActionLabel>新建集群训练</ActionLabel> : '集群训练与交付'}
        </Button>
      </div>
    </div>
  )
}

export function ModelPicker({ inline, ...props }: Props & { inline?: boolean }) {
  const [open, show] = useState(false)
  if (inline) return <Versions {...props} />
  return (
    <>
      <Button onClick={() => show(true)}>
        <Box />
        选择模型版本
      </Button>
      {open && (
        <Modal title="选择已批准的模型版本" close={() => show(false)}>
          <Versions
            {...props}
            choose={(run) => {
              show(false)
              props.choose(run)
            }}
          />
        </Modal>
      )}
    </>
  )
}
