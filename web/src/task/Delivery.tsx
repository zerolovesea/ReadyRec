import { projectionInvalidated, sparkRolledBack } from './availability'
import { useConfirmation } from '../shared/Confirm'
import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowRight, Download, PackageCheck, ReceiptText, Table2, Truck } from 'lucide-react'
import type { Discovery, V1, V2 } from '../api/client'
import * as check from '../api/check-v1'
import * as batch from '../api/check-v2'
import { Failure, NumberInput, Select, localTime } from '../shared/ui'
import { useAction } from '../shared/hooks'
import type { Control } from './Live'
import { ReceiptCheck, unfinished, transient } from './ReceiptCheck'
import { HiveForm, HiveQuery } from './Hive'

type Sink = Discovery['sinks'][number]
const statuses = {
  pending: '待处理',
  staging: '发送中',
  committing: '提交中',
  unknown: '正在核对，请勿重复发起',
  committed: '接收方已确认',
  failed: '发送失败',
  invalidated: '已失效，请通知接收方作废',
}
const axes = { item: '按内容', subject: '按人员' }
const modes = { replace_partition: '替换分区', append: '追加', upsert: '按键更新' }
type Receipt = V1['Delivery']
type Spec = V1['DeliverySpec']

// 定时读取的工作区可能落后于已经核对的单条回执，不能将终态降级为未决。
function merge(local: Receipt[], recent: Receipt[]) {
  const accepted = local.filter((d) => !recent.some((r) => r.delivery_id === d.delivery_id && !unfinished(r)))
  return [...accepted, ...recent.filter((r) => !accepted.some((d) => d.delivery_id === r.delivery_id))]
}
function same(a: Spec, b: Spec) {
  return (
    a.build_id === b.build_id &&
    a.expected_generation === b.expected_generation &&
    a.sink_id === b.sink_id &&
    a.top_k === b.top_k &&
    a.mode === b.mode &&
    a.hive_date_format === b.hive_date_format &&
    a.by === b.by &&
    a.scene === b.scene &&
    a.business_date === b.business_date
  )
}

function Target({
  control,
  sink,
  scenes,
  topK,
  deliveries,
  pending,
  send,
}: {
  control: Control
  sink: Sink
  scenes: string[]
  topK: number
  deliveries: Receipt[]
  pending: boolean
  send: (s: Spec) => void
}) {
  const { protocol, workspace } = control
  const spark = 'spark' in workspace ? workspace.spark : undefined
  const { generation, active_id } = workspace.live
  const allowed = spark ? scenes.filter((s) => s === 'home') : scenes.filter((s) => sink.scenes.includes(s))
  const choices = sink.by.filter((by) => protocol === 'v1' || by === 'subject')
  const [scene, chooseScene] = useState(allowed[0] ?? '')
  const [mode, chooseMode] = useState(spark ? 'append' : sink.modes[0])
  const [by, chooseBy] = useState(choices[0])
  const [date, setDate] = useState(spark?.business_date ?? localTime(Date.now()).slice(0, 10))
  const maximum = spark ? Math.min(topK, sink.max_k) : sink.max_k
  const [k, setK] = useState(spark ? maximum : Math.min(6, maximum))
  const invalidK = !Number.isInteger(k) || k < 1 || k > maximum
  const ask = useConfirmation()
  const sent =
    !!spark &&
    deliveries.some(
      (d) =>
        d.spec.build_id === active_id &&
        d.spec.sink_id === sink.sink_id &&
        d.spec.top_k === k &&
        d.status === 'committed',
    )
  return (
    <form
      className="fields"
      onSubmit={async (event) => {
        event.preventDefault()
        if (
          !active_id ||
          invalidK ||
          sent ||
          pending ||
          !(await ask({
            title: '交付当前名单？',
            message: '请核对接收目标、范围和业务日期。接收方确认后会生成回执。',
            label: '确认发送',
            identity: active_id,
            danger: mode === 'replace_partition',
            details: [
              ['目标', sink.sink_id],
              ['业务日期', date],
              ['场景', scene],
              ['写入模式', modes[mode]],
              [
                '名单范围',
                by === 'subject' ? '按人员 · 每人最多 ' + k + ' 条' : axes[by] + ' · 每项最多 ' + k + ' 条',
              ],
            ],
          }))
        )
          return
        const spec: V1['DeliverySpec'] = {
          sink_id: sink.sink_id,
          build_id: active_id,
          business_date: date,
          mode,
          scene,
          by,
          top_k: k,
          expected_generation: generation,
        }
        send(spec)
      }}
    >
      {spark ? (
        <>
          <div>
            <small>业务日期</small>
            {date}
          </div>
          <div>
            <small>场景</small>
            {scene}
          </div>
          <div>
            <small>写入</small>
            {modes[mode]}
          </div>
          <label>
            每人交付上限
            <span className="parameter">
              <input
                aria-label="每人交付上限"
                type="number"
                inputMode="numeric"
                required
                min={1}
                max={maximum}
                value={k || ''}
                aria-invalid={invalidK}
                onChange={(event) => setK(event.currentTarget.valueAsNumber || 0)}
              />
              <small>1–{maximum}</small>
            </span>
          </label>
        </>
      ) : (
        <>
          {' '}
          <Select label="写入模式" value={mode} items={sink.modes} labels={modes} onChange={chooseMode} />
          <Select label="名单范围" value={by ?? ''} items={choices} labels={axes} onChange={chooseBy} />
          <Select label="交付场景" value={scene} items={allowed} onChange={chooseScene} />
          <label>
            业务日期
            <input type="date" value={date} required onChange={(e) => setDate(e.target.value)} />
          </label>
          <NumberInput label="每项最多条数" value={k} max={sink.max_k} onChange={setK} />
        </>
      )}
      <button className="primary" disabled={invalidK || sent || !scene || !by || !mode || pending}>
        确认交付
      </button>
      {(!scene || !by) && <p>请核对目标支持的场景与名单范围。</p>}
      {sent && <p>该条数的名单已交付，可查看下方回执。</p>}
      {spark && invalidK && <p role="alert">每人交付上限应为 1 至 {maximum} 的整数。</p>}
      {pending && <p>已有未决交付，请等待核对。</p>}
    </form>
  )
}

/** 线上交付绑定当前版本，单独轮询接收方回执。 */
export function Delivery({
  control,
  sinks,
  openHive,
  hive,
}: {
  control: Control
  sinks: Sink[]
  openHive?: () => void
  hive?: boolean
}) {
  const { protocol, client, workspace, refresh } = control
  const { active_id } = workspace.live
  const rollback = sparkRolledBack(workspace)
  const enabled = workspace.live.enabled && !rollback && !projectionInvalidated(workspace)
  const [topK, setTopK] = useState(20)
  const [coverage, setCoverage] = useState<V2['Coverage']>()
  const [scenes, setScenes] = useState<string[]>([])
  const [scene, setScene] = useState('default')
  const [by, chooseBy] = useState<'item' | 'subject'>('item')
  const spark = 'spark' in workspace ? workspace.spark : undefined
  const [selected, choose] = useState(sinks[0]?.sink_id ?? '')
  const target = spark
    ? sinks.find(
        (s) =>
          s.sink_id === spark.sink_id &&
          s.by.includes('subject') &&
          s.max_k >= 1 &&
          s.scenes.includes('home') &&
          s.modes.includes('append'),
      )
    : (sinks.find((s) => s.sink_id === selected) ?? sinks[0])
  const [local, update] = useState<Receipt[]>([])
  const [unconfirmed, hold] = useState<Spec>()
  const receive = useCallback((record: Receipt) => {
    update((old) => [record, ...old.filter((r) => r.delivery_id !== record.delivery_id)].slice(0, 20))
  }, [])
  const deliveries = merge(local, workspace.recent_deliveries)
  const visible = hive ? deliveries.filter((d) => d.spec.hive_date_format) : deliveries
  const ids = [
    ...new Set([
      ...workspace.pending_delivery_ids,
      ...deliveries.filter(unfinished).map((d) => d.delivery_id),
    ]),
  ].filter((id) => !deliveries.some((d) => d.delivery_id === id && !unfinished(d)))
  const lost = unconfirmed && !deliveries.some((d) => same(d.spec, unconfirmed))
  const submit = useAction()
  const receipts = useRef<HTMLHeadingElement>(null)
  // Spark 写入共用一个执行槽，未决回执只锁定其原目标。
  const pending =
    submit.busy ||
    Boolean(lost) ||
    ids.some((id) => {
      const record = deliveries.find((d) => d.delivery_id === id)
      return !record || (spark ? record.status !== 'unknown' : record.spec.sink_id === target?.sink_id)
    })
  const unresolved = (id: string) => deliveries.some((d) => d.status === 'unknown' && d.spec.sink_id === id)
  function send(spec: Spec) {
    if (pending || unresolved(spec.sink_id)) return
    void submit.run(
      async () => {
        try {
          const record = await client.create('/' + protocol + '/deliveries', check.Delivery, spec)
          if (same(record.spec, spec)) return record
        } catch (error) {
          if (!transient(error)) throw error
        }
        // 丢失或无法匹配受理响应，只从工作区恢复，禁止重发。
        hold(spec)
        refresh()
      },
      (record) => {
        if (record) receive(record)
        receipts.current?.scrollIntoView?.({ block: 'start' })
      },
    )
  }
  const download = useAction()
  const { run, error, busy } = useAction()
  useEffect(() => {
    if (!active_id || !enabled) return
    const path = '/' + protocol + '/builds/' + encodeURIComponent(active_id)
    void run(
      async (signal) => {
        if (protocol === 'v1')
          return (
            (await client.request(path, check.Build, { signal })).report?.scene_reports.map((s) => s.scene) ??
            []
          )
        const result = await client.request(path, batch.Build, { signal })
        if (result.build_id !== active_id) throw new Error('名单版本不匹配，请刷新工作区。')
        return {
          names: result.coverage?.map((c) => c.scene) ?? [],
          k: result.strategy?.top_k ?? 20,
          home: result.coverage?.find((c) => c.scene === 'home'),
        }
      },
      (values) => {
        const names = Array.isArray(values) ? values : values.names
        setTopK(Array.isArray(values) ? 20 : values.k)
        setCoverage(Array.isArray(values) ? undefined : values.home)
        setScenes(names)
        setScene(names[0] ?? 'default')
      },
    )
  }, [client, active_id, enabled, run, protocol])
  const caps = 'capabilities' in workspace ? (workspace.capabilities ?? []) : []
  const formats = ['csv', 'xlsx'].filter((f) =>
    f === 'csv' ? caps.includes('csv_export') : caps.includes('xlsx'),
  )
  const options: V1['DeliverySpec']['by'][] = ['item']
  if ('subject_export_enabled' in workspace && workspace.subject_export_enabled) options.push('subject')
  return (
    <section className="deliveries">
      {hive && spark ? (
        <div className="view">
          {!enabled ? (
            <p className="warning">当前名单已停用，请在运维页核对状态。</p>
          ) : !spark.hive_targets?.length ? (
            <p className="warning">当前工作区未登记 Hive 目标。请联系部署人员配置授权库表、字段和分区。</p>
          ) : coverage ? (
            <HiveForm
              control={control}
              profile={spark}
              targets={spark.hive_targets}
              coverage={coverage}
              topK={topK}
              deliveries={visible}
              pending={pending}
              send={send}
            />
          ) : (
            !error && (
              <p role="status">
                {busy ? '正在核对已发布名单…' : '当前名单缺少 home 场景的覆盖统计，请核对名单版本。'}
              </p>
            )
          )}
          <h3 ref={receipts}>
            <ReceiptText size={18} />
            落表回执
          </h3>
        </div>
      ) : (
        <div className="row">
          <h3>
            <Truck size={18} />
            交付与回执
          </h3>
          {openHive && (
            <button className="trailing" onClick={openHive}>
              <Table2 size={16} />
              Hive 落表
              <ArrowRight size={15} />
            </button>
          )}
        </div>
      )}
      {!hive && enabled && !!scenes.length && (
        <>
          {!!formats.length && (
            <details>
              <summary>下载当前名单</summary>
              <Select label="名单范围" items={options} labels={axes} value={by} onChange={chooseBy} />
              <Select label="导出场景" items={scenes} value={scene} onChange={setScene} />
              <div className="row">
                {formats.map((format) => (
                  <button
                    key={format}
                    disabled={download.busy}
                    onClick={() =>
                      void download.run(() => client.download(new URLSearchParams({ by, scene, format })))
                    }
                  >
                    <Download size={14} />
                    {format.toUpperCase()}
                  </button>
                ))}
              </div>
              <Failure error={download.error} />
            </details>
          )}
          {spark && !target && <p>当前没有获准接收此名单的交付目标。</p>}
          {target && (protocol === 'v2' || caps.includes('delivery')) && (
            <details>
              <summary>交付到授权目标</summary>
              <Select
                disabled={!!spark}
                label="目标"
                items={sinks.map((s) => s.sink_id)}
                value={target.sink_id}
                onChange={choose}
              />
              <Target
                key={target.sink_id + topK}
                topK={topK}
                deliveries={deliveries}
                pending={pending || unresolved(target.sink_id)}
                send={send}
                control={control}
                sink={target}
                scenes={scenes}
              />
            </details>
          )}
        </>
      )}
      <Failure error={error} />
      <Failure error={submit.error} />
      {lost && (
        <p className="warning" role="status">
          未收到交付号。请刷新工作区核对原记录，暂不允许重复发送。
        </p>
      )}
      {ids.slice(0, 4).map((id) => (
        <ReceiptCheck key={id} id={id} client={client} protocol={protocol} receive={receive} />
      ))}
      {!visible.length && !ids.length && !lost && (
        <p className="receipt-empty">
          <ReceiptText size={19} />
          {hive
            ? '暂无落表记录。'
            : projectionInvalidated(workspace)
              ? '旧投影已停用，没有可查的交付记录。'
              : rollback
                ? '回退后的旧名单已停止交付。'
                : spark && active_id && !enabled
                  ? '推荐已暂停，恢复后可向授权目标发送名单。'
                  : '暂无交付记录。确认发布后可向授权目标发送名单。'}
        </p>
      )}
      {visible.map((d, i) => {
        const table = spark?.hive_targets?.find(
          (t) => d.spec.hive_date_format && t.sink_id === d.spec.sink_id,
        )
        const canQuery =
          hive &&
          enabled &&
          table &&
          d.status === 'committed' &&
          d.spec.build_id === active_id &&
          d.spec.expected_generation === workspace.live.generation &&
          d.spec.business_date === spark?.business_date &&
          d.spec.hive_date_format &&
          table.date_formats.includes(d.spec.hive_date_format) &&
          d.spec.scene === 'home'
        return (
          <details className={'receipt ' + d.status} key={d.delivery_id} open={!!hive && i === 0}>
            <summary>
              {d.status === 'committed' ? <PackageCheck size={17} /> : <ReceiptText size={17} />}
              {table ? table.database + '.' + table.table : d.spec.sink_id} · {statuses[d.status]}
            </summary>
            <code>{d.delivery_id}</code>
            <p>
              {d.spec.scene} · {d.spec.business_date} ·{' '}
              {d.row_count !== undefined ? d.row_count + ' 行' : '待核对'}
            </p>
            {spark && <small>每人最多 {d.spec.top_k} 条</small>}
            <code>{d.receipt ?? d.error_code ?? d.digest}</code>
            {d.error_code === 'HIVE_WRITE_REJECTED' && (
              <p className="warning">本次未登记分区，请核对目标表的字段、分区、存储位置及写入权限。</p>
            )}
            {canQuery && <HiveQuery table={table} receipt={d} client={client} pending={pending} />}
          </details>
        )
      })}
    </section>
  )
}
