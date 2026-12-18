import { sparkRolledBack, historicalList, rollbackNotice } from '../task/availability'
import {
  ArrowRight,
  ChevronRight,
  GitBranch,
  Layers3,
  Database,
  Boxes,
  BookOpen,
  ShieldCheck,
} from 'lucide-react'
import { type Address } from '../shared/hooks'
import { Live, type Control } from '../task/Live'
import { Delivery } from '../task/Delivery'
import { type Discovery, type V1 } from '../api/client'
import { Grid, display } from '../shared/ui'
import { Timeline } from './Timeline'
import { type Observation, jobLabels, short, statusLabels } from './insight'

/** 版本切换必须回到原报告核对。这里仅恢复任务并展示服务端状态。 */
export function Versions({
  workspace: w,
  jobs,
  open,
  busy,
  ops,
  create,
}: {
  workspace: Control['workspace']
  jobs: Address[]
  open: (a: Address) => void
  busy: boolean
  ops: () => void
  create: () => void
}) {
  const { live, publishable_id: pending } = w
  const rollback = sparkRolledBack(w)
  return (
    <section className="versions view">
      {rollback && (
        <p className="warning" role="status">
          {rollbackNotice}
        </p>
      )}
      <div className="version-summary">
        <div>
          <small>{rollback ? '回退版本 · 已停用' : '当前版本'}</small>
          <b title={live.active_id ?? ''}>{short(live.active_id) ?? '未发布'}</b>
        </div>
        <ArrowRight size={21} />
        <div>
          <small>待审核版本</small>
          <b title={pending ?? ''}>{short(pending) ?? '暂无'}</b>
        </div>
        <div className="trailing">
          <small>在线代次</small>
          <b>{live.generation}</b>
        </div>
        <div>
          <small>{rollback ? '最新目录' : '有效至'}</small>
          <span title={rollback ? (live.catalog_id ?? '') : undefined}>
            {rollback ? short(live.catalog_id) : display(live.valid_until)}
          </span>
        </div>
      </div>
      <div className="title">
        <h2>最近任务</h2>
        <button className="quiet" onClick={ops}>
          发布控制与交付
          <ArrowRight size={15} />
        </button>
      </div>
      {jobs.length ? (
        <div className="ledger">
          <div className="log-row caption">
            <span>类型</span>
            <span>任务编号</span>
            <span>状态</span>
            <span>操作</span>
          </div>
          {jobs.map((j) => {
            const status =
              'recent_jobs' in w
                ? w.recent_jobs.find((row) => row.id === j.id)?.status
                : w.latest_build?.build_id === j.id
                  ? w.latest_build.status
                  : undefined
            const active = live.active_id === j.id
            const historyOnly =
              rollback && j.kind === 'builds' && status === 'ready' && historicalList(w, j.id)
            const color =
              !rollback && active && live.enabled
                ? 'green'
                : pending === j.id || status === 'running'
                  ? 'verm'
                  : status === 'failed'
                    ? 'red'
                    : ''
            return (
              <button
                key={j.kind + j.id}
                className="log-row"
                disabled={busy || historyOnly}
                onClick={() => open(j)}
              >
                <span>
                  <GitBranch size={16} />
                  {jobLabels[j.kind]}
                </span>
                <code title={j.id}>{j.id}</code>
                <span>
                  <i className={'signal ' + color} />
                  {historyOnly
                    ? active
                      ? '回退停用'
                      : '历史名单'
                    : active
                      ? live.enabled
                        ? '上线中'
                        : '已暂停'
                      : pending === j.id
                        ? '待审核'
                        : live.previous_id === j.id
                          ? '上一版'
                          : status
                            ? statusLabels[status]
                            : '已保存'}
                </span>
                <span>
                  {historyOnly ? (
                    '已停用'
                  ) : (
                    <>
                      {pending === j.id ? '核对' : '查看'}
                      <ChevronRight size={15} />
                    </>
                  )}
                </span>
              </button>
            )
          })}
        </div>
      ) : (
        <div className="prerequisite">
          <GitBranch size={38} strokeWidth={1.25} />
          <h3>还没有保存的任务</h3>
          <p>准备数据、训练和生成名单后，可在这里恢复进度。</p>
          <button className="primary" onClick={create}>
            连接数据源
            <ArrowRight size={16} />
          </button>
        </div>
      )}
    </section>
  )
}

/** 实际读操作的响应时间不代表推荐服务延迟。 */
export function Operations({
  control,
  discovery,
  samples,
  hive,
  openHive,
}: {
  control: Control
  discovery: Discovery
  samples: Observation[]
  hive: boolean
  openHive?: () => void
}) {
  const w = control.workspace
  const models =
    'spark' in w && w.spark
      ? discovery.models.filter((m) => m.runtime === 'spark' && m.scope === 'v2')
      : discovery.models
  return (
    <section className="view ops">
      <div className="ops-reports" hidden={hive}>
        <Live {...control} />
        <div>
          <h3>
            工作区响应{' '}
            <small>最近读取 {samples.length ? samples[samples.length - 1].ms.toFixed(1) + ' ms' : '—'}</small>
          </h3>
          <Timeline
            title="浏览器到工作区接口"
            suffix=" ms"
            points={samples.map((p) => ({
              label: new Date(p.time).toLocaleTimeString('zh-CN', { hour12: false }),
              value: p.ms,
            }))}
          />
          <small>当前会话的成功请求，包含本地校验耗时。每 15 秒刷新。</small>
        </div>
      </div>
      <Delivery
        control={control}
        sinks={discovery.sinks}
        key={w.live.generation}
        openHive={openHive}
        hive={hive}
      />
      {!hive && !!models.length && (
        <details>
          <summary>
            <Boxes size={16} />
            可用模型与依赖
          </summary>
          {models.map((m) => (
            <div className="model" key={m.slot + m.name + m.version}>
              <b>
                {m.name} · v{m.version}
              </b>
              <small>
                {m.runtime} · {m.scope} · {m.available ? '已安装' : (m.disabled_reason ?? '未安装')}
              </small>
              <small>{m.requires.join('、')}</small>
              <code>{JSON.stringify(m.params_schema)}</code>
            </div>
          ))}
          <p>当前数据是否适用，由服务端在受理时复核。</p>
        </details>
      )}
    </section>
  )
}

/** 绘制当前步骤的数据加工方向，不显示未授权的数据示例。 */
export function Pipeline({ stages }: { stages: string[] }) {
  const icons = [Database, BookOpen, Layers3, ShieldCheck]
  return (
    <div className="pipeline">
      {stages.map((part, i) => {
        const Icon = icons[i % icons.length]
        return (
          <div key={i}>
            {i > 0 && <ArrowRight size={16} />}
            <span>
              <Icon size={17} />
              {part}
            </span>
          </div>
        )
      })}
    </div>
  )
}

/** 从当前草稿的列绑定读取特征定义，保留未映射状态。 */
export function FeaturesPage({ spec }: { spec: V1['DatasetSpec'] }) {
  const catalog = spec.outputs?.catalog
  const mapping = catalog && 'mapping' in catalog ? catalog.mapping : undefined
  const fields = mapping?.features ?? []
  return (
    <>
      <Pipeline
        stages={[
          '输入表 · ' + spec.inputs.length,
          '字段关联 · ' + (spec.steps?.length ?? 0),
          '特征定义 · ' + fields.length,
          '数据快照',
        ]}
      />
      <h2>特征定义</h2>
      {mapping ? (
        <Grid
          labels={['字段', '来源', '用途']}
          rows={[
            [mapping.item_id, catalog && 'from' in catalog ? catalog.from : '目录', '内容编号'],
            ...(mapping.title ? [[mapping.title, '目录', '标题']] : []),
            ...(mapping.category_id ? [[mapping.category_id, '目录', '栏目']] : []),
            ...fields.map((f) => [f.key, f.column, f.kind]),
          ]}
        />
      ) : (
        <p>连接数据源并确认目录映射后，这里将显示所选特征。</p>
      )}
    </>
  )
}
