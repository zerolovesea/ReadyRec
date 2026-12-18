import { Choice } from '../shared/Choice'
import { useEffect, useState, useMemo, useCallback } from 'react'
import {
  ArrowRight,
  Check,
  Circle,
  Copy,
  Database,
  History,
  RefreshCw,
  Server,
  Settings2,
} from 'lucide-react'
import type { V2 } from '../api/client'
import * as guard from '../api/check-v2'
import {
  defaults,
  limits,
  included,
  algorithms,
  minimum,
  problem,
  type Strategy,
  type Field as Key,
} from '../task/batch/strategy'
import { fit, predict, latest, phase, type Chain } from '../task/batch/chain'
import { useResource, Button, Panel, Modal, IconButton, Field, type StudioProps, type API } from './ui'
import './spark.css'
import { GraphWorkspace } from './spark/JobPage'

const stages = ['集群与数据', '准备特征', '训练模型', '审批版本', '批量推理', '发布名单', '交付与回查']
const titles = {
  initial: 0,
  preparing: 1,
  prepared: 2,
  fitting: 2,
  pending: 3,
  approved: 4,
  revoked: 3,
  predicting: 4,
  predicted: 5,
  published: 6,
  failed: 0,
  cancelled: 0,
  invalidated: 0,
}
const cols = ['人员编号', '推荐物品', '推荐名次', '推荐理由', '名单版本', '发布代次', '有效期']
const fieldNames = ['query_key', 'item_id', 'rank', 'reason', 'build_id', 'generation', 'valid_until']
const statuses: Record<string, string> = {
  committed: '已签收',
  failed: '交付失败',
  pending: '已受理',
  staging: '分区暂存',
  committing: '正在提交',
  unknown: '待核实',
  invalidated: '已失效',
  running: '运行中',
  ready: '已完成',
  cancelled: '已取消',
}
type W = V2['Workspace']
async function read(api: API, picked?: W['recent_jobs'][number]) {
  const w = await api<W>('/workspace')
  if (!guard.Workspace(w) || !w.spark) throw Error('集群响应与登记契约不符。')
  const job = picked ?? latest(w)
  const c: Chain = {}
  if (job?.kind === 'builds') {
    c.build = await api<V2['Build']>('/builds/' + job.id)
    if (!guard.Build(c.build)) throw Error('名单校验失败。')
  }
  const mid = job?.kind === 'models' ? job.id : c.build?.model_id
  if (mid) {
    c.model = await api<V2['Model']>('/models/' + mid)
    if (!guard.Model(c.model) || mid !== c.model.model_id) throw Error('模型版本不匹配。')
  }
  const did = job?.kind === 'datasets' ? job.id : (c.model?.dataset_id ?? c.build?.dataset_id)
  if (did) {
    c.dataset = await api<V2['Dataset']>('/datasets/' + did)
    if (
      !guard.Dataset(c.dataset) ||
      did !== c.dataset.dataset_id ||
      (c.build?.dataset_id && did !== c.build.dataset_id)
    )
      throw Error('快照不匹配。')
  }
  return { w, c }
}

type HiveCheck = Omit<V2['HivePreview'], 'rows'> & { verified_at: string }
function QueryText({ sql, notice }: { sql: string; notice: StudioProps['notice'] }) {
  async function copy() {
    try {
      await navigator.clipboard.writeText(sql)
      notice('已复制 SQL')
    } catch {
      notice('无法访问剪贴板，请选中下方 SQL 复制。')
    }
  }
  return (
    <div className="sp-query">
      <div className="row">
        <b>核验 SQL</b>
        <span className="spacer" />
        <Button onClick={() => void copy()}>
          <Copy />
          复制 SQL
        </Button>
      </div>
      <pre>{sql}</pre>
    </div>
  )
}
function Archive({ api, notice }: Pick<StudioProps, 'api' | 'notice'>) {
  const { data, error } = useResource<{ items: HiveCheck[] }>(api, '/spark/checks')
  if (error) return <p role="alert">{error}</p>
  if (!data?.items.length) return null
  return (
    <section className="card stack sp-content">
      <div className="row">
        <History />
        <h2>Hive 历史核验</h2>
      </div>
      <small>按交付号保留最近一次核验，最多展示 50 笔。此处不存样例数据，当前分区以集群为准。</small>
      {data.items.map((x) => (
        <details key={x.delivery_id}>
          <summary>
            {new Date(x.verified_at).toLocaleString()} · {x.row_count.toLocaleString()} 行 ·{' '}
            {x.delivery_id.slice(-10)}
          </summary>
          <code>{x.delivery_id}</code>
          <QueryText sql={x.sql} notice={notice} />
        </details>
      ))}
    </section>
  )
}

function Mapping({
  workspace,
  api,
  execute,
  busy,
  notice,
  topK,
  checked,
}: {
  checked: () => void
  workspace: W
  api: API
  execute: Action
  topK: number
  busy: boolean
  notice: StudioProps['notice']
}) {
  const p = workspace.spark!,
    targets = p.hive_targets ?? []
  const live = workspace.live
  const receipts = workspace.recent_deliveries.filter((x) => x.spec.build_id === live.active_id)
  const last = receipts.find((x) => x.status !== 'failed' && x.status !== 'invalidated')?.spec
  const [selected, pick] = useState(
      Math.max(
        0,
        targets.findIndex((x) => x.sink_id === last?.sink_id),
      ),
    ),
    t = targets[selected]
  const [format, setFormat] = useState<V2['HiveTarget']['date_formats'][number]>(
    last?.hive_date_format && t?.date_formats.includes(last.hive_date_format)
      ? last.hive_date_format
      : (t?.date_formats[0] ?? 'yyyyMMdd'),
  )
  const [preview, setPreview] = useState<V2['HivePreview']>(),
    [checking, setChecking] = useState(false)
  const [k, setK] = useState(last?.top_k ?? topK)
  function selectTarget(n: number) {
    pick(n)
    setFormat(targets[n].date_formats[0])
    setPreview(undefined)
    setK(Math.min(k, targets[n].max_k))
  }
  const max = Math.min(t?.max_k ?? 20, topK)
  const dt = format === 'yyyyMMdd' ? p.business_date.replaceAll('-', '') : p.business_date
  const done = receipts.find(
    (x) =>
      x.spec.sink_id === (t?.sink_id ?? p.sink_id) &&
      x.spec.top_k === k &&
      x.spec.hive_date_format === (t ? format : undefined) &&
      x.status !== 'failed',
  )
  const submit = () =>
    execute(
      '/deliveries',
      {
        by: 'subject',
        scene: 'home',
        mode: 'append',
        business_date: p.business_date,
        build_id: live.active_id!,
        expected_generation: live.generation,
        sink_id: t?.sink_id ?? p.sink_id,
        top_k: k,
        ...(t ? { hive_date_format: format } : {}),
      } satisfies V2['DeliverySpec'],
      'POST',
      '确认写入 ' +
        (t ? t.database + '.' + t.table : p.sink_id) +
        '？业务日 ' +
        dt +
        '，每人最多 ' +
        k +
        ' 项，按本次交付号追加并回读校验。',
    )
  async function query(id: string) {
    setChecking(true)
    setPreview(undefined)
    try {
      const result = await api<V2['HivePreview']>('/deliveries/' + id + '/preview')
      const receipt = receipts.find((r) => r.delivery_id === id)
      if (
        !guard.HivePreview(result) ||
        result.delivery_id !== id ||
        !receipt ||
        result.row_count !== receipt.row_count ||
        result.rows.some(
          (r) => r[4] !== receipt.spec.build_id || r[5] !== String(receipt.spec.expected_generation),
        )
      )
        throw Error('回执与查询结果不匹配。')
      setPreview(result)
      checked()
    } catch (e) {
      notice((e as Error).message)
    } finally {
      setChecking(false)
    }
  }
  return (
    <section className="card stack">
      <div className="row">
        <Database />
        <h2>{t ? 'Hive 外部表' : 'HDFS 交付'}</h2>
        <span className="spacer" />
        <small>业务日 {p.business_date} · 仅追加</small>
      </div>
      {t && (
        <>
          <div className="sp-fields">
            <Field label="数据库">
              <Choice
                disabled={checking || busy}
                value={t.database}
                onValueChange={(choice) => selectTarget(targets.findIndex((a) => a.database === choice))}
              >
                {[...new Set(targets.map((a) => a.database))].map((x) => (
                  <option key={x}>{x}</option>
                ))}
              </Choice>
            </Field>
            <Field label="授权目标表">
              <Choice
                disabled={checking || busy}
                value={selected}
                onValueChange={(choice) => {
                  selectTarget(+choice)
                }}
              >
                {targets.map(
                  (x, i) =>
                    x.database === t.database && (
                      <option key={x.sink_id} value={i}>
                        {x.table}
                      </option>
                    ),
                )}
              </Choice>
            </Field>
          </div>
          <table>
            <thead>
              <tr>
                <th>用途</th>
                <th>推荐输出字段</th>
                <th>登记列</th>
              </tr>
            </thead>
            <tbody>
              {t.columns.map((v, i) => (
                <tr key={v}>
                  <td>{cols[i]}</td>
                  <td>{fieldNames[i]}</td>
                  <td>{v}</td>
                </tr>
              ))}
            </tbody>
          </table>
          <Field label="日期格式">
            <Choice
              disabled={checking || busy}
              value={format}
              onValueChange={(choice) => setFormat(choice as typeof format)}
            >
              {t.date_formats.map((x) => (
                <option key={x}>{x}</option>
              ))}
            </Choice>
          </Field>
          <code>
            {t.partitions[0]}={dt} / {t.partitions[1]}=home / {t.partitions[2]}=本次交付号
          </code>
        </>
      )}
      <div className="row">
        <label>
          交付 Top K{' '}
          <input type="number" min={1} max={max} value={k} onChange={(e) => setK(+e.target.value)} />
        </label>
        <span className="spacer" />
        <Button
          primary
          disabled={
            !!done ||
            !live.enabled ||
            busy ||
            !Number.isInteger(k) ||
            k < 1 ||
            k > max ||
            workspace.pending_delivery_ids.length > 0
          }
          onClick={submit}
        >
          {done ? statuses[done.status] : t ? '写入 Hive' : '交付 HDFS'}
        </Button>
      </div>
      {receipts.map((x) => (
        <div key={x.delivery_id} className="stack">
          <div className="row">
            <b>
              {x.spec.sink_id} · {statuses[x.status]}
            </b>
            <span>
              {x.row_count?.toLocaleString()} {x.row_count != null ? '行' : ''}
            </span>
            <small>{x.error_code}</small>
            <span className="spacer" />
            {x.status === 'committed' && x.spec.hive_date_format && (
              <Button busy={checking} onClick={() => void query(x.delivery_id)}>
                SQL 回查
              </Button>
            )}
          </div>
          <code>
            {x.delivery_id}
            <br />
            {x.receipt}
          </code>
        </div>
      ))}
      {preview && (
        <>
          <div className="row">
            回读 {preview.row_count.toLocaleString()} 行 · 预览前 {preview.rows.length} 行
          </div>
          <QueryText sql={preview.sql} notice={notice} />
          <div className="sp-scroll">
            <table aria-label="Hive 回查样例">
              <thead>
                <tr>
                  {cols.map((title) => (
                    <th key={title}>{title}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {preview.rows.map((row, i) => (
                  <tr key={i}>
                    {row.map((a, j) => (
                      <td key={j}>{a}</td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </section>
  )
}
type Action = (path: string, body: unknown, method?: string, confirm?: string) => void

export default function Spark(props: StudioProps) {
  if (props.id === 'graph' || props.id.startsWith('graph-'))
    return <GraphWorkspace key={props.id} {...props} />
  return <LegacySpark {...props} />
}
function LegacySpark({ api: base, notice, project, go }: StudioProps) {
  const [version, recordCheck] = useState(0)
  const draftKey = 'rr.spark.' + project
  const api = useMemo<API>(() => (path, body, m) => base('/spark/v2' + path, body, m), [base])
  const [result, setResult] = useState<Awaited<ReturnType<typeof read>>>(),
    [err, error] = useState(''),
    [pending, setPending] = useState(false),
    [bump, setBump] = useState(0)
  const [ask, confirm] = useState<{ title: string; submit: () => void }>(),
    [custom, change] = useState<Strategy | undefined>(() => {
      try {
        const cfg = JSON.parse(localStorage.getItem(draftKey) || 'null')
        return cfg && cfg.algorithm in algorithms && !problem(cfg) ? cfg : undefined
      } catch {
        return undefined
      }
    }),
    [newJob, fresh] = useState(false),
    [picked, setPicked] = useState<W['recent_jobs'][number]>()
  const [subject, who] = useState(''),
    [items, show] = useState<V2['List']>()
  useEffect(() => {
    if (custom) localStorage.setItem(draftKey, JSON.stringify(custom))
    else localStorage.removeItem(draftKey)
  }, [draftKey, custom])
  const refresh = useCallback(() => setBump((n) => n + 1), [])
  useEffect(() => {
    let stop = false,
      timer: number
    async function update() {
      try {
        const state = await read(api, picked)
        if (stop) return
        setResult(state)
        const a = state.c.build ?? state.c.model ?? state.c.dataset
        if (
          a?.status === 'running' ||
          state.w.pending_delivery_ids.length ||
          state.w.recent_deliveries.some((x) => ['pending', 'committing', 'staging'].includes(x.status))
        )
          timer = window.setTimeout(update, 2500)
      } catch (e) {
        if (!stop) error((e as Error).message)
      }
    }
    if (!pending) void update()
    return () => {
      stop = true
      clearTimeout(timer)
    }
  }, [api, picked, bump, pending])
  const execute: Action = (path, body, method = 'POST', desc) => {
    async function send() {
      confirm(undefined)
      setPending(true)
      error('')
      try {
        const data = await api<V2['List']>(path, body, method)
        if (path === '/previews') {
          show(data)
          return
        }
        setPicked(undefined)
        fresh(false)
        show(undefined)
        notice('操作已受理，正在核对集群状态。')
      } catch (e) {
        error((e as Error).message)
      } finally {
        setPending(false)
        refresh()
      }
    }
    if (desc) confirm({ title: desc, submit: () => void send() })
    else void send()
  }
  const bar = (
    <>
      <Server />
      <b>模板回放</b>
      <Button primary onClick={() => go('spark', 'graph')}>
        自定义 Spark 任务
        <ArrowRight />
      </Button>
      <span className="spacer" />
      <IconButton
        label="重新连接"
        disabled={pending}
        onClick={() => {
          error('')
          refresh()
        }}
      >
        <RefreshCw />
      </IconButton>
    </>
  )
  if (!result)
    return (
      <Panel toolbar={bar}>
        <div className="rr-overview">
          <h2>{err ? '集群连接' : '正在检查 Spark 提交端…'}</h2>
          {err && (
            <>
              <p role="alert">{err}</p>
              <p>
                查看历史核验无需连接。恢复已经保留的回放，请先在本机运行以下命令，通道就绪后点「重新连接」。此操作不会创建新表。
              </p>
              <pre>scripts/reopen-studio-spark.command</pre>
              <details>
                <summary>新建独立回放</summary>
                <p>仅在授权新建时使用。此命令会启动 YARN 作业并创建两张新外部表。</p>
                <pre>scripts/connect-studio-spark.command</pre>
              </details>
              <Button
                onClick={() => {
                  error('')
                  refresh()
                }}
              >
                重新连接
              </Button>
            </>
          )}
          {err && <Archive api={base} notice={notice} />}
        </div>
      </Panel>
    )
  const { w, c } = result,
    p = w.spark!,
    { dataset, model, build } = newJob ? ({} as Chain) : c
  const status = phase({ dataset, model, build }, w.live),
    index = titles[status],
    a = build ?? model ?? dataset
  const cfg = model?.strategy ?? custom ?? defaults(p)
  const readonly = !!model || pending || a?.status === 'running'
  const cancelPath = build
    ? '/builds/' + build.build_id
    : model
      ? '/models/' + model.model_id
      : '/datasets/' + dataset?.dataset_id
  const live = w.live
  const aside = (
    <>
      <div className="side-title">推荐批处理</div>
      <div className="sp-steps">
        {stages.map((s, i) => (
          <div className={i === index ? 'selected' : ''} key={s}>
            {i < index ? <Check /> : <Circle />}
            {s}
          </div>
        ))}
      </div>
      <h3 className="row pad">
        <History />
        最近任务
      </h3>
      {w.recent_jobs.map((j) => (
        <Button
          className="sp-job"
          key={j.id}
          title={j.id}
          onClick={() => {
            setPicked(j)
            fresh(false)
            error('')
            show(undefined)
          }}
        >
          {{ datasets: '特征', models: '模型', builds: '名单' }[j.kind]} · {j.id.slice(-6)}{' '}
          <small>{statuses[j.status]}</small>
        </Button>
      ))}
    </>
  )
  const inspector = (
    <div className="stack pad">
      <h3 className="row">
        <Settings2 />
        训练参数
      </h3>
      <Field label="推荐算法">
        <Choice
          disabled={readonly}
          value={cfg.algorithm}
          onValueChange={(choice) => change({ ...cfg, algorithm: choice as Strategy['algorithm'] })}
        >
          {Object.entries(algorithms).map(([k, v]) => (
            <option key={k} value={k}>
              {v}
            </option>
          ))}
        </Choice>
      </Field>
      {(Object.keys(limits) as Key[])
        .filter((k) => included(cfg, k))
        .map((k) => (
          <Field key={k} label={k === 'top_k' ? '每人推荐上限 · Top K' : limits[k][0]}>
            <input
              type="number"
              disabled={readonly}
              min={minimum(cfg, k)}
              max={limits[k][1]}
              value={cfg[k]}
              onChange={(e) => change({ ...cfg, [k]: +e.target.value })}
            />
          </Field>
        ))}
      {problem(cfg) && <p role="alert">{problem(cfg)}</p>}
      <small>
        资源预算由提交端锁定。当前执行位置为 Spark SQL，使用 {p.prepare.execution.buckets} 个分桶。
      </small>
    </div>
  )
  return (
    <Panel
      sidebar={aside}
      toolbar={
        <>
          {bar}
          <Button
            onClick={() => {
              fresh(true)
              setPicked(undefined)
              change(undefined)
              show(undefined)
              error('')
            }}
            disabled={pending || w.recent_jobs.some((j) => j.status === 'running')}
          >
            新建批次
          </Button>
        </>
      }
      inspector={inspector}
    >
      <div className="stack pad sp-content">
        <div className="row">
          <h2>{p.name}</h2>
          <small>
            {p.queue} 队列 / {p.business_date} / {p.purpose === 'public_replay' ? '公开回放' : '生产推荐'}
          </small>
        </div>
        {err && <p role="alert">{err}</p>}
        {pending && <p role="status">正在核验请求，请勿重复提交…</p>}
        {a?.error && <p role="alert">{a.error.message}</p>}
        {a && (
          <section className="card stack">
            <div className="row">
              <b>{stages[index]}</b>
              <small>
                {statuses[a.status] || a.status} · {a.stage}
              </small>
              <span className="spacer" />
              {a.status === 'running' && (
                <Button
                  disabled={pending}
                  onClick={() => execute(cancelPath + '/cancel', {}, 'POST', '停止当前集群任务？')}
                >
                  取消任务
                </Button>
              )}
            </div>
            <code>{cancelPath.split('/').at(-1)}</code>
          </section>
        )}
        {status === 'initial' && (
          <section className="card stack">
            <h3>授权关系</h3>
            <table>
              <thead>
                <tr>
                  <th>数据角色</th>
                  <th>表</th>
                  <th>字段数</th>
                </tr>
              </thead>
              <tbody>
                {Object.entries(p.prepare.source.relations).map(([k, v]) => (
                  <tr key={k}>
                    <td>{k}</td>
                    <td>{v.table}</td>
                    <td>{Object.keys(v).length - 1}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            <div className="row">
              <small>
                观察窗 {p.prepare.source.window_days} 天 · {p.prepare.features.length} 个特征
              </small>
              <span className="spacer" />
              <Button primary disabled={pending} onClick={() => execute('/datasets', p.prepare)}>
                准备数据 <ArrowRight />
              </Button>
            </div>
          </section>
        )}
        {dataset?.status === 'ready' && (
          <details className="card" open={!model}>
            <summary>样本与特征 · {dataset.counts?.targets} 人</summary>
            <table>
              <tbody>
                {Object.entries(dataset.counts ?? {}).map(([k, v]) => (
                  <tr key={k}>
                    <td>{k}</td>
                    <td>{v.toLocaleString()}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </details>
        )}
        {status === 'prepared' && dataset && (
          <div className="row">
            <span>
              {algorithms[cfg.algorithm]} · Top {cfg.top_k}
            </span>
            <span className="spacer" />
            <Button
              primary
              disabled={pending || !!problem(cfg)}
              onClick={() => execute('/models', fit(p, dataset, cfg))}
            >
              开始训练
            </Button>
          </div>
        )}
        {model?.status === 'ready' && (
          <details className="card" open={!build}>
            <summary>
              {algorithms[cfg.algorithm]} ·{' '}
              {model.approval === 'approved'
                ? '已批准'
                : model.approval === 'pending'
                  ? '等待审批'
                  : '已撤销'}
            </summary>
            <pre>{model.digest}</pre>
            <table>
              <tbody>
                {Object.entries(model.artifact_counts ?? {}).map(([k, v]) => (
                  <tr key={k}>
                    <td>{k}</td>
                    <td>{v}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            <div className="row">
              {model.approval !== 'revoked' && (
                <Button
                  disabled={pending}
                  onClick={() =>
                    execute(
                      '/models/' + model.model_id + '/approval',
                      {
                        action: model.approval === 'approved' ? 'revoke' : 'approve',
                        digest: model.digest,
                        expected_generation: live.generation,
                      },
                      'PUT',
                      model.approval === 'approved'
                        ? '撤销当前模型并使关联名单失效？'
                        : '已经核对模型摘要和训练产物，批准此版本用于批量推理？',
                    )
                  }
                >
                  {model.approval === 'approved' ? '撤销模型' : '批准模型'}
                </Button>
              )}
              <span className="spacer" />
              {status === 'approved' && dataset && (
                <Button
                  primary
                  disabled={pending}
                  onClick={() => execute('/predictions', predict(p, dataset, model))}
                >
                  批量推理
                </Button>
              )}
            </div>
          </details>
        )}
        {build?.status === 'ready' && (
          <section className="card stack">
            <h3>名单覆盖</h3>
            <div className="sp-scroll">
              <table>
                <thead>
                  <tr>
                    {['场景', '人数', '有结果', '空结果', '不足', '冷启动', '明细'].map((v) => (
                      <th key={v}>{v}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {build.coverage?.map((x) => (
                    <tr key={x.scene}>
                      {[x.scene, x.processed, x.nonempty, x.empty, x.short, x.cold, x.rows].map((v, i) => (
                        <td key={i}>{v}</td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <div className="row">
              <input
                aria-label="主体编号"
                placeholder="输入主体编号"
                value={subject}
                onChange={(e) => {
                  who(e.target.value)
                  show(undefined)
                }}
              />
              <Button
                disabled={!subject.trim() || pending}
                onClick={() =>
                  execute('/previews', {
                    scene: 'home',
                    subject_id: subject.trim(),
                    top_k: cfg.top_k,
                    build_id: build.build_id,
                  })
                }
              >
                查结果
              </Button>
              <Button
                danger
                disabled={!subject.trim() || pending}
                onClick={() =>
                  execute(
                    '/blocks',
                    {
                      scope: 'subject',
                      subject_id: subject.trim(),
                      blocked: true,
                      expected_generation: live.generation,
                    },
                    'PUT',
                    '确认撤回主体 ' + subject + '？既往名单可能失效。',
                  )
                }
              >
                逐主体撤回
              </Button>
            </div>
            {items && <pre>{JSON.stringify(items.items, null, 2)}</pre>}
            {status === 'predicted' && (
              <>
                <code>{build.catalog_digest}</code>
                <Button
                  primary
                  disabled={pending || !build.catalog_complete || w.publishable_id !== build.build_id}
                  onClick={() =>
                    execute(
                      '/live',
                      {
                        action: 'publish',
                        build_id: build.build_id,
                        expected_generation: live.generation,
                        confirmed_catalog_digest: build.catalog_digest,
                      },
                      'PUT',
                      '已核对完整目录、场景和有效期，确认发布此名单？',
                    )
                  }
                >
                  确认发布
                </Button>
              </>
            )}
            {status === 'published' && (
              <div className="row">
                <b>
                  第 {live.generation} 代 · {live.enabled ? '已上线' : '已暂停'}
                </b>
                <span className="spacer" />
                <Button
                  disabled={pending}
                  onClick={() =>
                    execute(
                      '/live',
                      { action: live.enabled ? 'disable' : 'resume', expected_generation: live.generation },
                      'PUT',
                      '确认切换服务状态？',
                    )
                  }
                >
                  {live.enabled ? '暂停' : '恢复'}
                </Button>
              </div>
            )}
          </section>
        )}
        {status === 'published' && (
          <Mapping
            key={live.generation}
            workspace={w}
            topK={cfg.top_k}
            checked={() => recordCheck((v) => v + 1)}
            api={api}
            execute={execute}
            busy={pending}
            notice={notice}
          />
        )}
        <Archive key={version} api={base} notice={notice} />
        {ask && (
          <Modal title="操作确认" close={() => confirm(undefined)}>
            <div className="stack">
              <p>{ask.title}</p>
              <code>{a && cancelPath}</code>
              <div className="row">
                <Button onClick={() => confirm(undefined)}>取消</Button>
                <span className="spacer" />
                <Button primary onClick={ask.submit}>
                  确认执行
                </Button>
              </div>
            </div>
          </Modal>
        )}
      </div>
    </Panel>
  )
}
