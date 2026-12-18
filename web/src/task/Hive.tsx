import { useState, type FormEvent } from 'react'
import { ArrowRight, Copy, Database, LoaderCircle, Search, ShieldCheck, Table2 } from 'lucide-react'
import type { Client, V1, V2 } from '../api/client'
import * as batch from '../api/check-v2'
import { useConfirmation } from '../shared/Confirm'
import { useAction } from '../shared/hooks'
import { display, Failure, Grid, Select } from '../shared/ui'
import type { Control } from './Live'
import './hive.css'

type Table = V2['HiveTarget']
type DateFormat = Table['date_formats'][number]
type Receipt = V1['Delivery']
const fields = [
  ['人员编号', 'query_key', 'STRING'],
  ['推荐物品', 'item_id', 'STRING'],
  ['推荐名次', 'rank', 'INT'],
  ['推荐理由', 'reason', 'STRING'],
  ['名单版本', 'build_id', 'STRING'],
  ['发布代次', 'generation', 'BIGINT'],
  ['有效期', 'valid_until', 'STRING'],
]

function day(date: string, format: DateFormat) {
  return format === 'yyyyMMdd' ? date.replaceAll('-', '') : date
}

type Props = {
  control: Control
  profile: V2['SparkWorkspace']
  targets: Table[]
  coverage: V2['Coverage']
  topK: number
  deliveries: Receipt[]
  pending: boolean
  send: (spec: V1['DeliverySpec']) => void
}

/** 表与列映射由部署方成套登记。浏览器只提交逻辑目标号与允许的分区日期格式。 */
export function HiveForm(props: Props) {
  const { profile, targets, pending } = props
  const [selected, choose] = useState(targets[0].sink_id)
  const target = targets.find((t) => t.sink_id === selected) ?? targets[0]
  const tables = targets.filter((t) => t.database === target.database)
  const databases = Array.from(new Set(targets.map((t) => t.database)))
  return (
    <section className="hive">
      <div className="hive-source">
        <strong>
          <Database size={16} />
          {profile.name}
        </strong>
        <span>场景 home</span>
        <span>业务日 {profile.business_date}</span>
        <span>有效至 {display(props.control.workspace.live.valid_until)}</span>
      </div>
      <fieldset disabled={pending}>
        <div className="hive-tables">
          <Select
            label="数据库"
            items={databases}
            value={target.database}
            onChange={(database) => {
              const next = targets.find((t) => t.database === database)
              if (next) choose(next.sink_id)
            }}
          />
          <Select
            label="目标表"
            items={Array.from(new Set(tables.map((t) => t.table)))}
            value={target.table}
            onChange={(table) => {
              const next = tables.find((t) => t.table === table)
              if (next) choose(next.sink_id)
            }}
          />
          <Select
            label="字段映射方案"
            items={tables.map((t) => t.sink_id)}
            labels={Object.fromEntries(
              tables.map((t) => [t.sink_id, t.columns[0] + ' / ' + t.columns[1] + ' · ' + t.table]),
            )}
            value={target.sink_id}
            onChange={choose}
          />
        </div>
        <small>每张表使用已登记的列映射。切换方案时，目标表和分区配置会同步更新。</small>
        <HivePlan
          {...props}
          target={target}
          key={target.sink_id}
          pending={
            pending ||
            props.deliveries.some((d) => d.status === 'unknown' && d.spec.sink_id === target.sink_id)
          }
        />
      </fieldset>
    </section>
  )
}

function HivePlan({
  control,
  profile,
  target,
  coverage,
  topK,
  deliveries,
  pending,
  send,
}: Props & { target: Table }) {
  const live = control.workspace.live
  const maximum = Math.min(topK, target.max_k)
  const [k, changeK] = useState(maximum)
  const [format, changeFormat] = useState(target.date_formats[0])
  const date = day(profile.business_date, format)
  const [dt, scene, id] = target.partitions
  const ask = useConfirmation()
  const invalid = !Number.isInteger(k) || k < 1 || k > maximum
  const sent = deliveries.some(
    ({ spec, status }) =>
      status === 'committed' &&
      spec.sink_id === target.sink_id &&
      spec.build_id === live.active_id &&
      spec.expected_generation === live.generation &&
      spec.top_k === k &&
      spec.hive_date_format === format &&
      spec.business_date === profile.business_date &&
      spec.scene === 'home',
  )
  const empty = coverage.rows === 0 || coverage.nonempty === 0
  const inconsistent =
    coverage.processed !== coverage.empty + coverage.nonempty ||
    coverage.nonempty > coverage.rows ||
    coverage.rows > topK * coverage.nonempty
  const rows =
    k === topK ? coverage.rows.toLocaleString('zh-CN') + ' 行' : '每人最多 ' + k + ' 条，截取后核验行数'
  const blocked = invalid || sent || pending || empty || inconsistent || !target.date_formats.includes(format)
  async function submit(event: FormEvent) {
    event.preventDefault()
    if (blocked || !live.active_id) return
    if (
      !(await ask({
        title: '确认写入 Hive？',
        message: 'Spark 将检查目标表结构，追加独立分区并回读校验。已存在的分区不会被覆盖。',
        identity: live.active_id,
        label: '确认写入',
        details: [
          ['目标表', target.database + '.' + target.table],
          ['列映射', target.columns.join(' · ')],
          ['分区', dt + '=' + date + ' · ' + scene + '=home · ' + id + '=本次交付号'],
          ['写入范围', '每人最多 ' + k + ' 条 · ' + coverage.nonempty + ' 人有结果'],
          ['有效至', display(live.valid_until)],
        ],
      }))
    )
      return
    send({
      by: 'subject',
      scene: 'home',
      mode: 'append',
      business_date: profile.business_date,
      build_id: live.active_id,
      expected_generation: live.generation,
      sink_id: target.sink_id,
      top_k: k,
      hive_date_format: format,
    })
  }
  return (
    <form className="hive-plan" onSubmit={submit}>
      <section className="hive-mapping">
        <h3>
          <Table2 size={17} />
          字段映射
        </h3>
        <Grid
          labels={['用途', '推荐字段', '', 'Hive 列', '类型']}
          rows={fields.map(([label, field, type], i) => [
            label,
            <code>{field}</code>,
            <ArrowRight size={14} />,
            <b>{target.columns[i]}</b>,
            <code>{type}</code>,
          ])}
        />
      </section>
      <section className="hive-partition">
        <h3>
          分区配置 <small>仅追加</small>
        </h3>
        <div className="fields">
          <Select label="日期格式" value={format} items={target.date_formats} onChange={changeFormat} />
          <label>
            每人交付上限
            <span className="parameter">
              <input
                required
                type="number"
                inputMode="numeric"
                aria-label="每人交付上限"
                min={1}
                max={maximum}
                value={k || ''}
                aria-invalid={invalid}
                onChange={(e) => changeK(e.currentTarget.valueAsNumber || 0)}
              />
              <small>1–{maximum}</small>
            </span>
          </label>
        </div>
        {invalid && <p role="alert">每人交付上限应为 1 至 {maximum} 的整数。</p>}
        <dl className="hive-values">
          <div>
            <dt>{dt}</dt>
            <dd key={date}>{date}</dd>
          </div>
          <div>
            <dt>{scene}</dt>
            <dd>home</dd>
          </div>
          <div>
            <dt>{id}</dt>
            <dd>提交时生成</dd>
          </div>
        </dl>
        <h3>
          <ShieldCheck size={17} />
          写入校验
        </h3>
        <p>
          {coverage.processed.toLocaleString('zh-CN')} 人 · {coverage.empty} 个空名单
          {!invalid && ' · ' + rows}
        </p>
        <small>写入前检查字段、类型和分区，写入后核对行数、名次和明细。空名单仅计入覆盖清单。</small>
      </section>
      <div className="hive-submit">
        <span role="status">
          {inconsistent
            ? '人数与行数不匹配，请核对已发布名单。'
            : empty
              ? '名单为空，不能交付。'
              : sent
                ? '该配置已签收，可在下方回执中查询预览。'
                : pending
                  ? '已有交付正在处理，请等待回执。'
                  : '写入 ' + target.database + '.' + target.table}
        </span>
        <button className="primary" disabled={blocked}>
          提交落表
          <ArrowRight size={16} />
        </button>
      </div>
    </form>
  )
}

/** 预览只读取已签收分区。切换代次、撤回授权或离开页面时销毁结果。 */
export function HiveQuery({
  client,
  table,
  receipt,
  pending,
}: {
  client: Client
  table: Table
  receipt: Receipt
  pending: boolean
}) {
  const { delivery_id: id, spec } = receipt
  const [copyNote, note] = useState('')
  const [result, show] = useState<V2['HivePreview']>()
  const { busy, error, run, cancel } = useAction()
  if (!spec.hive_date_format) return null
  function preview() {
    if (busy || pending) return
    show(undefined)
    note('')
    void run(async (signal) => {
      const data = await client.request(
        '/v2/deliveries/' + encodeURIComponent(id) + '/preview',
        batch.HivePreview,
        { signal },
      )
      if (
        data.delivery_id !== id ||
        data.row_count !== receipt.row_count ||
        data.rows.length > data.row_count
      )
        throw new Error('预览与回执不匹配，请刷新并核对交付号和行数。')
      return data
    }, show)
  }
  return (
    <section className="hive-query">
      <div className="row">
        <h3>SQL 查询预览</h3>
        <button className="trailing" disabled={busy || pending} onClick={preview}>
          {busy ? <LoaderCircle size={16} className="spin" /> : <Search size={16} />}
          {busy ? '查询中…' : result ? '重新查询' : '查询预览'}
        </button>
        {(busy || result) && (
          <button
            className="quiet"
            onClick={() => {
              cancel()
              show(undefined)
            }}
          >
            {busy ? '停止等待' : '清除预览'}
          </button>
        )}
      </div>
      <small>
        {table.partitions[0]}={day(spec.business_date, spec.hive_date_format)} · {table.partitions[1]}=
        {spec.scene} · {table.partitions[2]}={id}
      </small>
      {busy && <p role="status">Spark SQL 正在回查本次分区，最多返回 10 行。查询可能需要几分钟。</p>}
      <Failure error={error} />
      {result && (
        <div className="hive-preview">
          <code>{result.sql}</code>
          <div className="row">
            <small role="status">
              分区共 {result.row_count.toLocaleString('zh-CN')} 行，预览 {result.rows.length} 行
            </small>
            <button
              type="button"
              className="quiet trailing"
              onClick={async () => {
                try {
                  await navigator.clipboard.writeText(result.sql)
                  note('已复制')
                } catch {
                  note('请手动选中上方 SQL 复制')
                }
              }}
            >
              <Copy size={15} /> 复制 SQL
            </button>
            <small role="status">{copyNote}</small>
          </div>
          <Grid labels={table.columns} rows={result.rows} />
        </div>
      )}
    </section>
  )
}
