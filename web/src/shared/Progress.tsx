import { RefreshCw, TriangleAlert } from 'lucide-react'
import { usePolling, type Address, type Job } from './hooks'
import { type Client } from '../api/client'
import { Failure, Issue } from './ui'

const stages: Record<string, string> = {
  describe: '读取结构',
  read: '读取内容',
  transform: '加工数据',
  validate: '检查规则',
  seal: '封存',
  cancelling: '取消中',
  prepare: '准备数据',
  fit: '训练',
  score: '计算推荐',
  evaluate: '评估',
  merge: '合并',
  save: '保存',
  predict: '批量推理',
  verify: '核验产物',
  reconciling: '核对远端状态',
  submitting: '提交作业',
  queued: '排队中',
  planning: '生成计划',
  ready: '已就绪',
}

/** 取消请求返回后仍继续核对状态，直到服务端确认终态。 */
export function Progress({
  client,
  milestones = false,
  protocol,
  address,
  job,
  revision,
  onDone,
}: {
  client: Client
  milestones?: boolean
  protocol: string
  address?: Address
  job?: Job
  revision: number
  onDone: (address: Address) => void
}) {
  const active = job?.status === 'running'
  const poll = usePolling(client, protocol, address, active, revision, onDone)
  if (!job || !address) return null
  if (job.status === 'invalidated')
    return <p className="warning">当前作业已失效，请核对人员授权并更换批次。</p>
  if (job.status === 'failed' || job.status === 'cancelled')
    return (
      <section className="progress" role="status">
        <div className="row">
          <TriangleAlert size={18} />
          <strong>{job.status === 'failed' ? '任务未完成' : '任务已取消'}</strong>
          <code>{address.id}</code>
        </div>
        <Issue value={job.error} />
        <p>
          {milestones ? '请核对已登记计划和远端作业状态后再重试。' : '请在任务内核对配置，修改后重新提交。'}
        </p>
      </section>
    )
  if (!active) return null
  const state = poll.progress ?? job
  return (
    <section className="progress" role="status">
      <div className="job-head">
        <div>
          <strong>
            {stages[state.stage ?? ''] ?? state.stage ?? '运行中'} · {state.progress}%
          </strong>
          <code>{address.id}</code>
          {milestones && <small>百分比按作业阶段估算，YARN 实时进度请查看集群监控。</small>}
        </div>
        <div
          className="meter"
          role="progressbar"
          aria-label={milestones ? '作业阶段进度' : '任务进度'}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={state.progress}
        >
          {Array.from({ length: 50 }, (_, i) => (
            <i
              key={i}
              className={
                i * 2 + 2 <= state.progress
                  ? 'filled'
                  : i === Math.floor(state.progress / 2)
                    ? 'processing'
                    : ''
              }
            />
          ))}
        </div>
        <button disabled={poll.cancelling || state.stage === 'cancelling'} onClick={poll.cancel}>
          {poll.cancelling || state.stage === 'cancelling' ? '等待取消' : '取消任务'}
        </button>
      </div>
      <Failure error={poll.error} />
      {!!poll.error && (
        <div className="row">
          <button onClick={poll.retry}>
            <RefreshCw size={16} />
            继续查询
          </button>
          <small>只重新读取任务进度，不会重复提交。</small>
        </div>
      )}
    </section>
  )
}
