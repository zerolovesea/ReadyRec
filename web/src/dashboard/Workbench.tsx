import { projectionInvalidated, sparkRolledBack } from '../task/availability'
import { useConfirmation } from '../shared/Confirm'
import { useEffect, useState, type ReactNode } from 'react'
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  Box,
  Database,
  GitBranch,
  History,
  Layers3,
  PanelTop,
  Plus,
  ScanLine,
  Server,
  Table2,
} from 'lucide-react'
import { type Discovery } from '../api/client'
import { address, type Address } from '../shared/hooks'
import { type Control } from '../task/Live'
import { Overview } from './Overview'
import { Operations, Versions } from './Panels'
import type { Observation } from './insight'

const tabs = [
  { label: '总览', icon: PanelTop },
  { label: '数据源', icon: Database },
  { label: '特征', icon: Layers3 },
  { label: '训练', icon: Box },
  { label: '版本', icon: GitBranch },
  { label: '推理', icon: ScanLine },
  { label: '运维', icon: Activity },
]
const names = ['推荐总览', '连接数据源', '清洗与特征', '训练看板', '版本管理', '模型推理', '运维监控']

/** 没有持久化的工作区观测数据和经过授权的依赖项。 */
export type Tools = { samples: Observation[]; discovery: Discovery }
type Props = Tools & {
  control: Control
  step: number
  max: number
  go: (step: number) => void
  recent: Address[]
  dirty: boolean
  hideDelivery?: boolean
  published?: boolean
  restore: (job: Address) => void
  reset: () => void
  busy: boolean
  children: ReactNode
  progress: ReactNode
  features?: ReactNode
}

/** 保留原任务与后台状态机。只有主动选择历史任务或新建，才会替换当前草稿。 */
export function Workbench({
  control,
  step,
  max,
  go,
  recent,
  restore,
  dirty,
  hideDelivery,
  published,
  reset,
  busy,
  children,
  progress,
  features,
  discovery,
  samples,
}: Props) {
  const { protocol, workspace, refresh } = control
  const spark = 'spark' in workspace ? workspace.spark : undefined
  const rollback = sparkRolledBack(workspace)
  const batch = protocol === 'v2'
  const invalid = projectionInvalidated(workspace)
  const [requested, show] = useState<number | 'editing' | 'hive'>(() => (address(protocol) ? 'editing' : 0))
  const page = invalid && requested !== 0 ? 6 : requested
  const hive = page === 'hive'
  const hiveEnabled = spark && workspace.live.enabled && workspace.live.active_id && !rollback && !invalid
  const openHive = hiveEnabled ? () => show('hive') : undefined
  const steps = spark ? [1, 2, 3, 3, 5] : batch ? [1, 1, 2, 2, 3, 3, 5, 5] : [1, 3, 5]
  const current = page === 'editing' ? steps[step] : hive ? 6 : page
  const latest =
    workspace.publishable_id ??
    (rollback ? undefined : (workspace.live.active_id ?? recent.find((j) => j.kind === 'builds')?.id))
  useEffect(() => {
    if (page !== 0 && page !== 6 && page !== 'hive') return
    if (page !== 0) refresh()
    const timer = window.setInterval(() => {
      if (!document.hidden) refresh()
    }, 15000)
    return () => window.clearInterval(timer)
  }, [page, refresh])
  useEffect(() => {
    const viewport = document.querySelector('.console')
    if (viewport) viewport.scrollTop = 0
  }, [page, step])
  const ask = useConfirmation()
  const discard = () =>
    ask({
      title: '放弃当前草稿？',
      message: '切换任务会丢弃未提交的修改，已保存的任务仍可在版本中查看。',
      label: '放弃修改',
      danger: true,
    })
  async function open(job: Address) {
    if (dirty && !(await discard())) return
    restore(job)
    show('editing')
  }
  function preview(id: string) {
    open({ kind: 'builds', id })
  }
  async function create() {
    if (dirty && !(await discard())) return
    reset()
    show('editing')
  }
  function visit(tab: number) {
    if (tab === 0 || tab === 4 || tab === 6) {
      show(tab)
      return
    }
    if (tab === 5 && steps[max] !== 5 && latest) {
      preview(latest)
      return
    }
    if (steps[step] === tab) {
      show('editing')
      return
    }
    const destination = steps.findIndex((value) => value === tab)
    if (destination < 0 || destination > max) {
      show(tab)
      return
    }
    if (tab === 5 && steps[max] === 5) go(max)
    else if (tab === 3 && steps[max] === 3) go(max)
    else go(destination)
    show('editing')
  }

  const isWorkflow = page === 'editing'
  const title =
    spark && isWorkflow
      ? ['Spark 数据源', '特征与样本', '模型训练', '模型审核', '批量推理'][step]
      : batch && isWorkflow && step === 0
        ? '创建课程任务'
        : !batch && current === 3
          ? '推荐策略'
          : !batch && current === 5
            ? '推荐预览'
            : names[current]
  return (
    <>
      {page !== 0 && (
        <div className="title">
          <h1 key={title}>{hive ? 'Hive 落表' : title}</h1>
          {!invalid && (
            <div className="tools">
              {hive ? (
                <button className="quiet" onClick={() => visit(6)}>
                  <ArrowLeft size={16} />
                  交付与回执
                </button>
              ) : (
                page !== 4 && (
                  <button onClick={() => visit(4)} className="quiet">
                    <History size={16} />
                    最近任务
                  </button>
                )
              )}
              <button className="primary" onClick={create} disabled={busy}>
                {spark ? (
                  <>
                    <Server size={15} />
                    {rollback ? (workspace.publishable_id ? '核对新名单' : '准备新名单') : 'Spark 任务'}
                  </>
                ) : (
                  <>
                    <Plus size={15} />
                    新任务
                  </>
                )}
              </button>
            </div>
          )}
        </div>
      )}
      {page === 0 && (
        <section className="view">
          <Overview
            control={control}
            busy={busy}
            create={create}
            open={preview}
            next={(i) => visit([1, 3, 5][i])}
            ops={() => visit(6)}
            resume={spark ? create : () => visit(recent.length ? 4 : 1)}
          />
        </section>
      )}
      {!invalid && progress}
      <article hidden={!isWorkflow} className="workflow">
        {!invalid && children}
        {current === 5 && workspace.live.active_id && !rollback && !hideDelivery && (
          <div className="row">
            {openHive && published && (
              <button className="primary" onClick={openHive}>
                <Table2 size={16} />
                Hive 落表
              </button>
            )}
            <button className="quiet" onClick={() => visit(6)}>
              {spark && !workspace.live.enabled ? '前往运维恢复' : '前往交付与回执'}
              <ArrowRight size={16} />
            </button>
          </div>
        )}
      </article>
      {page === 4 && (
        <Versions
          workspace={workspace}
          jobs={recent}
          open={open}
          busy={busy}
          ops={() => visit(6)}
          create={() => visit(1)}
        />
      )}
      {(page === 6 || hive) && (
        <Operations
          control={control}
          discovery={discovery}
          samples={samples}
          hive={hive}
          openHive={openHive}
        />
      )}
      {page === 2 && features && (
        <section className="view">
          {features}
          <button className="primary" onClick={() => visit(1)}>
            编辑字段映射
            <ArrowRight size={15} />
          </button>
        </section>
      )}
      {(page === 3 || page === 5) && (
        <section className="prerequisite view">
          <img src={'/process-' + (page === 3 ? 1 : 2) + '.svg'} width="198" height="172" alt="" />
          <h2>{page === 3 ? '先准备训练数据' : '还没有可预览的名单'}</h2>
          <p>
            {page === 3
              ? batch
                ? spark
                  ? '核对已登记的数据源、样本和时间窗后，提交 Spark 数据准备。'
                  : '在样本步骤确认时间窗并准备数据。'
                : '连接内容表并保存字段映射后，即可选择召回依据。'
              : batch
                ? '先批准生产模型，再按当天快照进行批推。'
                : '选择召回依据并生成推荐后，可用真实编号逐条查验。'}
          </p>
          <button
            className="primary"
            onClick={() => {
              go(max)
              show('editing')
            }}
          >
            {max === 0 ? '连接数据源' : '继续当前任务'}
            <ArrowRight size={16} />
          </button>
        </section>
      )}
      <nav className="dock" aria-label="工作区导航">
        {tabs.map(({ label, icon: Icon }, i) => (
          <button
            key={label}
            disabled={invalid && i !== 0 && i !== 6}
            aria-current={current === i ? 'page' : undefined}
            onClick={() => visit(i)}
          >
            <Icon size={17} strokeWidth={1.75} />
            {label}
          </button>
        ))}
      </nav>
    </>
  )
}
