import { useContext, useState } from 'react'
import { databaseEngines } from './data/engines'
import {
  ArrowUpRight,
  Check,
  ChevronRight,
  Database,
  Workflow,
  Blocks,
  Table2,
  FileUp,
  Network,
  Box,
  Play,
  Cpu,
  Rocket,
  Cloud,
  RotateCcw,
} from 'lucide-react'
import { ActionLabel, Indicator, StepDiagram } from './Motion'
import { TaskStart } from './TaskStart'
import { markFor } from './SourceMark'
import { ActivityContext, ActivityList } from './Activity'
import { Button, IconButton, useResource, type Page, type StudioProps } from './ui'
import { stateNames } from './trainer/catalog'
import { request } from './request'
import { route, stateText, type Job } from './spark/model'
import type { Cap } from './Journey'
import type { components } from './contracts'

type Lineage = components['schemas']['Workflow']
type Location = [Page, string?]
type Step = {
  title: string
  detail: string
  description: string
  action: string
  target: Location
  complete: boolean
}
const count = (v?: number) => (v ?? 0).toLocaleString('zh-CN')
const icons = [Database, Workflow, Blocks, Box, Rocket]
const labels = ['数据接入', '特征处理', '模型训练', '评估与审批', '部署与推理']

export function workflowSteps({ data, features, model, release }: Lineage) {
  const unlinked = !features && (data?.unlinked ?? 0) > 0
  const cluster = model?.engine === 'spark'
  const job: Location = ['spark', route(model?.id ?? '')]
  const selection = ['selection', 'variance', 'correlation'].includes(model?.kind ?? '')
  const trained =
    !!model &&
    (cluster
      ? [
          'trained',
          'approved',
          'predicting',
          'predicted',
          'published',
          'delivered',
          'checking',
          'writing',
        ].includes(model.state ?? '')
      : model.state === 'succeeded')
  const approved =
    !!model && !selection && (cluster ? trained && model.state !== 'trained' : !!model.approved && trained)
  const state =
    model && (cluster ? stateText(model.kind, model.state as Job['state']) : stateNames[model.state ?? ''])
  const training: Location = features?.hive
    ? ['spark', 'graph-feature-' + features.id]
    : ['models', features?.id]
  function deliveryStep(): Step {
    if (cluster)
      return {
        complete: model?.state === 'delivered',
        title: '离线推理与 Hive 交付',
        detail: model?.state === 'delivered' ? 'Hive 已交付' : '批量打分与回查',
        description:
          model?.state === 'delivered'
            ? '打开集群任务查看 Hive 交付回执、目标分区和回查结果。'
            : '从原集群任务发起批量推理，发布结果后选择 Hive 目标并回查。',
        action: '查看集群任务',
        target: job,
      }
    if (!release)
      return {
        complete: false,
        title: '选择推理方式',
        detail: '在线查询或离线交付',
        description:
          '离线交付可导出批量预测。启用在线服务后，可通过本机 HTTP 查询已发布的预测结果。发布前需通过预检和审批。',
        action: '编排部署方案',
        target: ['deploy', model?.id],
      }
    const target: Location = ['deploy', release.id]
    if (release.state === 'active') {
      const query = release.online ? '在线接口已启用，可通过本机 HTTP 查询发布的预测结果。' : ''
      const file = release.delivered
        ? '离线文件已生成，可在发布详情中下载文件并核对交付回执。'
        : release.online
          ? '如需离线副本，可在发布详情中交付文件。'
          : '当前版本仅支持离线交付。核对结果后点击「交付文件」，生成可下载的文件和回执。'
      const status = release.online
        ? release.delivered
          ? '在线查询 · 文件已交付'
          : '在线查询已启用'
        : release.delivered
          ? '文件已交付'
          : '文件待交付'
      return {
        complete: !!(release.online || release.delivered),
        title: release.delivered ? '离线文件已交付' : release.online ? '检查在线查询结果' : '交付离线文件',
        detail: release.name + ' · ' + status,
        description: query + file,
        action: release.delivered ? '查看交付记录' : '打开发布详情',
        target,
      }
    }
    const guidance: Record<string, [string, string]> = {
      draft: ['发布草稿', '打开草稿重新预检，核对模型来源和输出范围。'],
      validated: ['预检通过', '核对预测结果后，提交发布审核。'],
      pending: ['发布待审核', '核对结果、有效期和输出范围，填写审核意见。'],
      approved: ['等待发布', '审核已通过，确认发布后才能使用本批结果。'],
      paused: [
        '发布已暂停',
        (release.online ? '在线查询和文件交付' : '文件交付与下载') + '已暂停。恢复后需重新交付文件。',
      ],
      rejected: ['发布已驳回', '查看审批意见，派生草稿后调整发布配置。'],
      retired: ['历史版本', '同一场景已有更新的发布代次。请核对当前版本，旧文件不可下载。'],
      invalidated: ['发布已失效', '请核对有效期、模型依赖与撤回记录。旧结果不可下载。'],
    }
    const [title, description] = guidance[release.state ?? ''] ?? [
      '查看发布进度',
      '打开发布详情核对当前状态。',
    ]
    return {
      complete: false,
      title,
      detail: release.name + ' · ' + title,
      description,
      action: '打开发布详情',
      target,
    }
  }
  const steps: Step[] = [
    {
      complete: !!data && !unlinked,
      title: unlinked ? '确认数据表之间的关联' : data ? '查看数据与关联' : '连接第一份数据',
      detail: data ? data.name + ' · ' + count(data.size) + ' 张表' : '选择文件或连接数据库',
      description: unlinked
        ? '还有 ' + data?.unlinked + ' 张表未关联。打开画布，连接匹配字段。只用主表时，直接确认即可。'
        : data
          ? '检查主表和关联字段，确认后可配置标签与特征。'
          : '选择文件、数据库或云服务，读取后先核对字段和行数。',
      action: data ? '打开数据关联' : '添加数据源',
      target: ['data', data?.id ?? 'connect'],
    },
    {
      complete: !!features,
      title: features ? '检查特征处理流' : '配置标签与特征',
      detail: features ? features.name + ' · ' + count(features.size) + ' 列' : '定义标签与处理顺序',
      description: '选择预测目标，按顺序添加处理算子。预览样本切分后，保存特征版本用于训练。',
      action: features ? '查看特征版本' : '配置特征',
      target: ['features', features?.id ?? data?.id],
    },
    {
      complete: trained,
      title: model ? '跟踪训练结果' : '选择模型并训练',
      detail: model ? model.name + ' · ' + (state || model.state) : '选择模型与计算资源',
      description: model
        ? '打开任务查看参数、训练指标和运行记录。需要调整时可复制配置重新训练。'
        : '从兼容的模型开始，按数据规模选择计算资源。点击模型结构中的节点可调整参数。',
      action: model ? '查看训练任务' : '配置模型',
      target: model ? (cluster ? job : ['experiments', model.id]) : training,
    },
    {
      complete: approved,
      title: selection ? '根据报告调整特征' : approved ? '核对已批准的版本' : '评估并审批模型',
      detail: selection
        ? '特征筛选不可发布'
        : approved
          ? '模型已批准'
          : trained
            ? '核对指标与预测样本'
            : '等待训练完成',
      description: selection
        ? '筛选任务只生成报告。请在特征工程中按报告调整字段，另存为新版本，再创建训练任务。'
        : '先核对验证集、测试集指标和样本，再决定是否批准此模型用于推理。',
      action: selection ? '调整特征' : approved ? '查看模型版本' : '查看并审批',
      target: selection ? ['features', features?.id] : cluster ? job : ['versions', model?.id],
    },
    deliveryStep(),
  ]
  return steps
}

function Resume({ flow, go }: { flow: Lineage; go: StudioProps['go'] }) {
  const steps = workflowSteps(flow)
  const current = steps.findIndex((s) => !s.complete)
  const [picked, select] = useState<number>()
  const index = picked ?? (current === -1 ? 4 : current)
  const step = steps[index]
  const blocked = current >= 0 && index > current
  const next = blocked ? steps[current] : step
  const Icon = icons[index]
  const options: [string, typeof Database, Location][] = [
    ['本地文件', FileUp, ['data', 'upload']],
    ...databaseEngines.map(([key, name]): [string, typeof Database, Location] => [
      name,
      Database,
      ['data', key],
    ]),
    ['Hive', Database, ['data', 'hive']],
    ['云端数据', Cloud, ['data', 'cloud']],
  ]
  return (
    <section className="rr-flow" aria-label="项目流程">
      <div className="rr-path">
        <Indicator value={index} selector='button[aria-pressed="true"] .rr-path-index' />
        {steps.map((s, i) => (
          <button
            type="button"
            key={labels[i]}
            data-done={s.complete}
            aria-pressed={i === index}
            aria-current={i === current ? 'step' : undefined}
            onClick={() => select(i)}
          >
            <span className="rr-path-index">
              {s.complete ? <Check size={15} /> : String(i + 1).padStart(2, '0')}
            </span>
            <span>
              <b>{labels[i]}</b>
              <small>{s.detail}</small>
            </span>
            <ChevronRight size={15} />
          </button>
        ))}
      </div>
      <div className="rr-next">
        <StepDiagram step={index} />
        <div className="rr-next-body" key={index}>
          <div className="rr-path-tag">
            <Icon size={18} />
            {index + 1} / 5 <span>{step.complete ? '已完成' : blocked ? '待开始' : '当前步骤'}</span>
            {picked != null && index !== current && current >= 0 && (
              <Button onClick={() => select(undefined)}>回到当前步骤</Button>
            )}
          </div>
          <h2>{step.title}</h2>
          <p>{step.description}</p>
          {blocked ? (
            <p className="rr-prerequisite">下一步先完成「{labels[current]}」。</p>
          ) : index === 0 && !flow.data ? (
            <div className="rr-source-links">
              {options.map(([title, Mark, target]) => (
                <Button key={title} onClick={() => go(...target)}>
                  {markFor(target[1] ?? '') ?? <Mark />}
                  {title}
                </Button>
              ))}
            </div>
          ) : (
            <div className="rr-path-facts">
              {flow.data && (
                <span>
                  <Table2 />
                  {flow.data.name} · {count(flow.data.rows)} 行
                </span>
              )}
              {index > 0 && flow.features && (
                <span>
                  <Workflow />
                  {count(flow.features.size)} 列特征
                </span>
              )}
              {index > 1 && flow.model && (
                <span>
                  <Cpu />
                  {flow.model.engine === 'spark' ? '集群' : '本机'}
                </span>
              )}
            </div>
          )}
          <div className="row">
            <Button primary onClick={() => go(...next.target)}>
              <ActionLabel>{next.action}</ActionLabel>
            </Button>
            {!blocked && index === 2 && flow.model && (
              <Button
                onClick={() =>
                  go(
                    ...(flow.features?.hive
                      ? (['spark', 'graph-feature-' + flow.features.id] as Location)
                      : (['models', flow.features?.id] as Location)),
                  )
                }
              >
                新建训练
              </Button>
            )}
            {index === 4 && step.complete && flow.model?.engine === 'local' && (
              <Button onClick={() => go('reports')}>
                监控报表
                <ArrowUpRight />
              </Button>
            )}
          </div>
        </div>
      </div>
      <TaskStart flow={flow} go={go} />
    </section>
  )
}

export function Overview({ api, go, projectName }: StudioProps & { projectName?: string }) {
  const context = useContext(ActivityContext)!
  const status = useResource<Lineage>(api, '/workflow', context.running ? 4500 : 20000)
  const caps = useResource<Cap>(request, '/v3/capabilities')
  return (
    <div className="rr-flow-scroll">
      <div className="rr-desk">
        <header className="row">
          <div>
            <small>项目工作台</small>
            <h1>{projectName}</h1>
          </div>
          <span className="spacer" />
          {status.data?.data && (
            <Button onClick={() => go('data', 'library')}>
              <Database />
              项目数据源
            </Button>
          )}
          <IconButton
            label="刷新项目状态"
            onClick={() => {
              status.refresh()
              context.refresh()
            }}
          >
            <RotateCcw />
          </IconButton>
        </header>
        {status.error && <p role="alert">{status.error}</p>}
        {status.loading && <p className="muted">正在读取项目进度…</p>}
        {status.data && <Resume flow={status.data} go={go} />}
        {context.items.length > 0 && (
          <section className="rr-desk-jobs">
            <div className="row">
              <h2>最近任务</h2>
              <span className="spacer" />
              <Button onClick={() => go('experiments')}>
                实验对比
                <ArrowUpRight />
              </Button>
            </div>
            <ActivityList go={go} limit={3} />
          </section>
        )}
        <div className="rr-desk-more">
          <button onClick={() => go('settings')}>
            <Cpu />
            <span>
              <b>计算资源</b>
              <small>本机 CPU · {caps.data?.spark_graph ? '已登记 Spark' : '配置集群与 GPU'}</small>
            </span>
            <ChevronRight />
          </button>
          <button onClick={() => go('spark', 'graph-cascade')}>
            <Network />
            <span>
              <b>多模型编排</b>
              <small>组合召回、粗排与精排</small>
            </span>
            <ChevronRight />
          </button>
          {!status.data?.data && caps.data?.movies && (
            <button onClick={() => go('data', 'movies')}>
              <Play />
              <span>
                <b>使用公开样例</b>
                <small>用 MovieLens 熟悉工作流</small>
              </span>
              <ChevronRight />
            </button>
          )}
        </div>
      </div>
    </div>
  )
}
