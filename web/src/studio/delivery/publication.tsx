import { Choice } from '../../shared/Choice'
import { useImperativeHandle, useRef, useState, type ReactNode, type RefObject } from 'react'
import { ConsumerPanel } from './consumer'
import { ArrowLeft, ChevronRight, Download, RefreshCw, Search } from 'lucide-react'
import { Button, Field, IconButton, Modal, Panel, useResource, type API, type StudioProps } from '../ui'
import { ActionLabel } from '../Motion'
import type { Run } from '../trainer/types'
import {
  states,
  releaseState,
  time,
  type Release,
  type Releases,
  type Row,
  type Receipt,
  type Result,
  type Entry,
} from './types'

type ScalarRow = {
  query_key: string
  as_of: string
  target: string
  value: number
  score_kind: string
  model_version: string
}
export function Preview({ api, path, choose }: { api: API; path: string; choose?: (id: string) => void }) {
  const [full, expand] = useState(false)
  function keyCell(key: string) {
    return choose ? (
      <Button className="dlv-query-key" aria-label={'用编号 ' + key + ' 核对'} onClick={() => choose(key)}>
        {key}
        <ChevronRight />
      </Button>
    ) : (
      key
    )
  }
  const { data, error, loading } = useResource<{ items: (Row | ScalarRow)[] }>(api, path)
  if (error) return <p role="alert">{error}</p>
  if (loading) return <small>正在读取封存结果…</small>
  if (data?.items[0] && 'value' in data.items[0]) {
    return (
      <>
        <div className="row dlv-wrap">
          {choose && <small>点击样本编号填入下方查询，确认后再查结果。</small>}
          <span className="spacer" />
          <Button aria-expanded={full} onClick={() => expand(!full)}>
            {full ? '收起完整字段' : '查看完整字段'}
          </Button>
        </div>
        <div className="dlv-table">
          <table>
            <thead>
              <tr>
                <th>样本编号</th>
                {full && <th>时点 / 快照</th>}
                <th>目标</th>
                <th>预测值</th>
                <th>类型</th>
                {full && <th>模型版本</th>}
              </tr>
            </thead>
            <tbody>
              {data.items.map(
                (x) =>
                  'value' in x && (
                    <tr key={x.query_key}>
                      <td>{keyCell(x.query_key)}</td>
                      {full && <td>{x.as_of}</td>}
                      <td>{x.target}</td>
                      <td>
                        {full ? (
                          x.value
                        ) : (
                          <span className="dlv-prob">
                            {Number(x.value.toPrecision(6))}
                            {x.score_kind === 'probability' && (
                              <i aria-hidden>
                                <b
                                  style={{ transform: 'scaleX(' + Math.max(0, Math.min(1, x.value)) + ')' }}
                                />
                              </i>
                            )}
                          </span>
                        )}
                      </td>
                      <td>
                        {full
                          ? x.score_kind
                          : x.score_kind === 'probability'
                            ? '概率'
                            : x.score_kind === 'scalar'
                              ? '数值'
                              : x.score_kind}
                      </td>
                      {full && <td>{x.model_version}</td>}
                    </tr>
                  ),
              )}
            </tbody>
          </table>
        </div>
      </>
    )
  }
  return (
    <div className="dlv-table">
      <table>
        <thead>
          <tr>
            <th>主体编号</th>
            <th>物品编号</th>
            <th>排名</th>
            <th>分值</th>
            <th>依据</th>
          </tr>
        </thead>
        <tbody>
          {data?.items.map(
            (x) =>
              'rank' in x && (
                <tr key={x.query_key + '-' + x.rank}>
                  <td>{keyCell(x.query_key)}</td>
                  <td>{x.item_id || '—'}</td>
                  <td>{x.rank}</td>
                  <td>{Number(x.score.toPrecision(6))}</td>
                  <td>{x.reason}</td>
                </tr>
              ),
          )}
        </tbody>
      </table>
      {!data?.items.length && <p className="pad muted">没有可展示的明细。</p>}
    </div>
  )
}
function Disposal({
  record,
  api,
  refresh,
  notice,
}: {
  record: Receipt
  api: API
  refresh: () => void
  notice: (s: string) => void
}) {
  const ticket = record.void
  const [busy, setBusy] = useState(false)
  const [error, fail] = useState('')
  if (ticket?.confirmed_at)
    return (
      <details>
        <summary>
          已登记作废回执 · {ticket.recipient} · {ticket.reference}
        </summary>
        <p>
          确认于 {time(ticket.confirmed_at)} · 期限 {ticket.deadline}
        </p>
        <small>{ticket.evidence}</small>
      </details>
    )
  return (
    <details>
      <summary>
        等待接收方作废 · {ticket ? ticket.recipient + ' · ' + ticket.deadline + ' 前' : '登记接收方'}
      </summary>
      <form
        key={ticket?.recipient}
        className="stack"
        onSubmit={async (event) => {
          event.preventDefault()
          const fields = Object.fromEntries(new FormData(event.currentTarget))
          fail('')
          setBusy(true)
          try {
            await api(
              '/deliveries/' + record.id + '/void',
              { digest: record.digest, recipient: ticket?.recipient, deadline: ticket?.deadline, ...fields },
              'PUT',
            )
            refresh()
            notice(ticket ? '已登记处置证据' : '已登记接收方，请跟进获取回执')
          } catch (e) {
            fail((e as Error).message)
          } finally {
            setBusy(false)
          }
        }}
      >
        <small>旧副本已停用。请线下通知接收方删除已下载文件，取得回执后再确认。记录提交后无法修改。</small>
        {ticket ? (
          <>
            <Field label="回执号">
              <input required name="reference" maxLength={80} />
            </Field>
            <Field label="处置证据">
              <textarea
                required
                name="evidence"
                placeholder="填写核实方式和证据编号，避免粘贴个人信息或凭据"
                maxLength={400}
              />
            </Field>
          </>
        ) : (
          <>
            <Field label="接收方">
              <input required name="recipient" maxLength={80} placeholder="接收组织或部门" />
            </Field>
            <Field label="处理期限">
              <input required type="date" name="deadline" />
            </Field>
          </>
        )}
        {error && <small role="alert">{error}</small>}
        <Button type="submit" disabled={busy}>
          {ticket ? '确认登记作废回执' : '保存作废工单'}
        </Button>
      </form>
    </details>
  )
}
type Props = StudioProps & {
  picker: ReactNode
  versions: Run[]
  release: Release
  releases: Releases
  select: (id: string) => void
  edit: (r?: Release) => void
  refresh: () => void
}
type Dialog =
  | 'submit'
  | 'approve'
  | 'reject'
  | 'activate'
  | 'pause'
  | 'resume'
  | 'rollback'
  | 'deliver'
  | 'withdraw'
  | 'rotate'
  | 'disable'
const labels: Record<Dialog, string> = {
  submit: '提交审核',
  approve: '批准发布',
  reject: '驳回',
  activate: '确认发布',
  pause: '暂停服务',
  resume: '恢复服务',
  rollback: '回退版本',
  deliver: '确认交付',
  withdraw: '确认撤回',
  rotate: '轮换密钥',
  disable: '停用密钥',
}
const explanations: Record<Dialog, string> = {
  submit: '提交后将冻结配置与批推结果。下一步填写审批意见，再批准或驳回本次发布。',
  approve: '批准只记录审核决定。下一步确认发布，之后才能交付文件。',
  reject: '驳回后保留审批记录，可从此版本派生新草稿。',
  activate: '该场景的结果将切换到本版本，前一版的交付将停止下载。已暂停的场景仍保持暂停。',
  pause: '阻止新的查询、预览和文件下载。恢复服务将产生新代次。',
  resume: '重新校验依赖与授权后恢复查询。历史文件需要按新代次重新交付。',
  rollback: '重新核验当前授权和前版依赖，校验通过后以新代次重新激活该版本。',
  deliver: '写入项目独立目录。系统核对摘要后，可在页面上方下载文件。',
  withdraw:
    '该编号将加入项目禁止名单。旧批次包含撤回前的数据，全部场景将立即停用旧结果，重新预检、审批和发布后才能继续。请通知接收方作废已下载副本。',
  rotate: '新密钥只显示一次，原密钥立即失效。该密钥可在本机查询此版本和上报反馈。',
  disable: '将立即禁止使用原有服务密钥访问此版本。',
}
const offlineLabels = { ...labels, pause: '暂停交付', resume: '恢复交付' }
const offlineExplanations = {
  ...explanations,
  activate: '将此批次设为当前场景的离线版本，前一版文件将停止下载。场景若已暂停，发布后仍需恢复交付。',
  pause: '暂停后无法预览、按主体核对、生成或下载文件。已下载的副本不受影响。恢复后需重新交付。',
  resume: '重新核验依赖和授权，生成新的发布代次。恢复后请再次交付文件，旧文件仍不可下载。',
}
type QueryHandle = { focus: (id?: string) => void }
function Query({
  x,
  api,
  project,
  input,
}: {
  x: Release
  api: API
  project: string
  input: RefObject<QueryHandle | null>
}) {
  const [subject, select] = useState(''),
    [k, setK] = useState(x.top_k),
    [result, show] = useState<Result>()
  const [error, fail] = useState(''),
    [busy, pending] = useState(false)
  const [stream, switchStream] = useState(false)
  const [item, setItem] = useState<Entry>()
  const [impression, setImpression] = useState(''),
    [action, setAction] = useState('impression'),
    [event, setEvent] = useState(''),
    [order, setOrder] = useState(''),
    [amount, setAmount] = useState('0'),
    [message, setMessage] = useState('')
  const field = useRef<HTMLInputElement>(null)
  function change(value: string) {
    select(value)
    show(undefined)
    setItem(undefined)
    fail('')
  }
  useImperativeHandle(input, () => ({
    focus(value) {
      if (busy) return
      if (value != null) change(value)
      field.current?.focus()
    },
  }))
  async function query() {
    pending(true)
    fail('')
    show(undefined)
    setItem(undefined)
    try {
      const path = '/releases/' + x.id
      const rsp = await api<Result>(path + '/predict', { subject_ref: subject, scene: x.scene, top_k: k })
      if (stream) {
        const res = await fetch(
          '/v3/projects/' +
            encodeURIComponent(project) +
            path +
            '/stream?request_id=' +
            encodeURIComponent(rsp.request_id),
          { credentials: 'same-origin', redirect: 'error', cache: 'no-store' },
        )
        if (!res.ok || !res.headers.get('Content-Type')?.startsWith('text/event-stream'))
          throw Error('无法读取决策流，请确认版本仍在服务')
        const msg = (await res.text())
          .split('\n')
          .filter((line) => line.startsWith('data: '))
          .map((line) => JSON.parse(line.slice(6)))
          .find((m) => m.type === 'result' && m.request_id === rsp.request_id)
        if (!msg?.result || !Array.isArray(msg.result.items)) throw Error('未收到完整的决策帧')
        show(msg.result)
      } else show(rsp)
    } catch (e) {
      fail((e as Error).message)
    } finally {
      pending(false)
    }
  }
  async function feedback() {
    pending(true)
    fail('')
    setMessage('')
    try {
      const reply = await api<{ state: string }>('/feedback', {
        request_id: result?.request_id,
        action,
        item_id: item?.item_id,
        position: item?.rank,
        impression_id: impression,
        event_id: event,
        order_id: action === 'conversion' ? order : undefined,
        amount_cents: action === 'conversion' ? Math.round(+amount * 100) : undefined,
      })
      setMessage(
        reply.state === 'accepted'
          ? '已记录反馈'
          : reply.state === 'duplicate'
            ? '重复事件，不会再次计数'
            : '暂存成功，等待展示事件',
      )
      if (action === 'impression') setAction('click')
      setEvent(crypto.randomUUID())
    } catch (e) {
      fail((e as Error).message)
    } finally {
      pending(false)
    }
  }
  return (
    <div className="stack">
      <h2>按主体核对</h2>
      <form
        className="row dlv-wrap"
        onSubmit={(e) => {
          e.preventDefault()
          void query()
        }}
      >
        <input
          ref={field}
          disabled={busy}
          className="dlv-key"
          placeholder="主体编号"
          aria-label="主体编号"
          required
          value={subject}
          onChange={(e) => change(e.target.value)}
        />
        <label className="row">
          返回上限
          <input
            disabled={busy}
            className="dlv-short"
            type="number"
            min={1}
            max={x.top_k}
            required
            value={k}
            onChange={(e) => setK(+e.target.value)}
          />
        </label>
        {x.online && (
          <label className="row">
            <input type="checkbox" checked={stream} onChange={(e) => switchStream(e.target.checked)} />
            SSE 回放
          </label>
        )}
        <Button type="submit" busy={busy}>
          <Search size={14} />
          查结果
        </Button>
      </form>
      {result && (
        <>
          <small>
            决策号 {result.request_id} · {result.items.length} 条结果
          </small>
          <div className="dlv-table">
            <table>
              <thead>
                <tr>
                  <th>排名</th>
                  <th>物品</th>
                  <th>分值</th>
                  <th>依据</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {result.items.map((v) => (
                  <tr key={v.rank}>
                    <td>{v.rank}</td>
                    <td>{v.item_id || '—'}</td>
                    <td>{Number(v.score.toPrecision(6))}</td>
                    <td>{v.reason}</td>
                    <td>
                      {v.item_id && (
                        <Button
                          onClick={() => {
                            setItem(v)
                            setImpression(crypto.randomUUID())
                            setAction('impression')
                            setEvent(crypto.randomUUID())
                            setMessage('')
                          }}
                        >
                          登记反馈
                        </Button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
      {item && (
        <div className="dlv-detail stack">
          <strong>记录真实反馈 · {item.item_id}</strong>
          <small>查询不会自动计入曝光。只有发生真实事件后才提交，同一次展示共用展示号。</small>
          <Field label="展示号">
            <input value={impression} onChange={(e) => setImpression(e.target.value)} />
          </Field>
          <Field label="事件号">
            <input value={event} onChange={(e) => setEvent(e.target.value)} />
          </Field>
          <div className="row dlv-wrap">
            <Choice aria-label="动作" value={action} onValueChange={setAction}>
              <option value="impression">曝光</option>
              <option value="click">点击</option>
              <option value="conversion">成交</option>
            </Choice>
            {action === 'conversion' && (
              <>
                <input placeholder="订单号" value={order} onChange={(e) => setOrder(e.target.value)} />
                <label>
                  金额（元）
                  <input
                    type="number"
                    min={0}
                    step={0.01}
                    value={amount}
                    onChange={(e) => setAmount(e.target.value)}
                  />
                </label>
              </>
            )}
            <Button busy={busy} onClick={feedback}>
              提交反馈
            </Button>
            <Button onClick={() => setItem(undefined)}>收起</Button>
          </div>
          {message && <small role="status">{message}</small>}
        </div>
      )}
      {error && <p role="alert">{error}</p>}
    </div>
  )
}

export function Publication(props: Props) {
  const { release: x, releases, select, edit, refresh } = props
  return (
    <Panel
      className="dlv-list"
      sidebar={
        <>
          <h2 className="side-title">发布记录</h2>
          {releases.items.map((v) => (
            <button
              key={v.id}
              type="button"
              className={'dlv-version ' + (x.id === v.id ? 'current' : '')}
              onClick={() => select(v.id)}
            >
              <b>{v.name}</b>
              <small>
                {v.scene} · {releaseState(v)}
                {v.generation ? ' · G' + v.generation : ''}
              </small>
              <small>{time(v.created_at)}</small>
            </button>
          ))}
        </>
      }
      toolbar={
        <>
          <Button onClick={() => edit()}>
            <ArrowLeft size={15} />
            画布
          </Button>
          {props.picker}
          <b>{releaseState(x)}</b>
          <span className="spacer" />
          <IconButton label="刷新" onClick={refresh}>
            <RefreshCw />
          </IconButton>
          <Button onClick={() => edit(x)}>派生草稿</Button>
          <Button onClick={() => props.go('reports')}>
            监控报表
            <ChevronRight size={15} />
          </Button>
        </>
      }
    >
      <Detail key={x.id + '-' + x.generation + '-' + x.state} {...props} />
    </Panel>
  )
}

function Detail({ release: x, releases, refresh, api, notice, project, versions, go }: Props) {
  const [busy, wait] = useState(false),
    [error, fail] = useState('')
  const [dialog, confirm] = useState<Dialog>()
  const [reason, explain] = useState(''),
    [kind, choose] = useState('subject'),
    [key, select] = useState('')
  const [token, display] = useState('')
  const [file, showFile] = useState('')
  const subject = useRef<QueryHandle>(null)
  const endpointHeading = useRef<HTMLHeadingElement>(null)
  const receiptsHeading = useRef<HTMLHeadingElement>(null)
  const expected = releases.generations[x.scene] || 0
  const receipts = useResource<{ items: Receipt[] }>(api, '/deliveries', 5000)
  const documents = receipts.data?.items.filter((d) => d.release_id === x.id) || []
  const delivered = documents.find((d) => d.state === 'committed' && d.generation === x.generation)
  const active = x.state === 'active'
  const featureId = x.sources?.[0]?.feature_version
  const feature = featureId && versions.find((v) => v.feature_version === featureId)?.feature_name
  const path = '/releases/' + x.id
  const endpoint = location.origin + '/v3/endpoints/' + project + '~' + x.id
  const locked = x.state === 'invalidated' || x.state === 'rejected'
  const names = x.online ? labels : offlineLabels
  const instructions = x.online ? explanations : offlineExplanations
  function action(d: Dialog, primary = false, danger = false, label = names[d]) {
    return (
      <Button
        disabled={busy || !!dialog}
        primary={primary}
        danger={danger}
        onClick={() => {
          fail('')
          explain('')
          confirm(d)
        }}
      >
        {primary ? <ActionLabel>{label}</ActionLabel> : label}
      </Button>
    )
  }
  async function apply(d: Dialog) {
    if (busy) return
    wait(true)
    fail('')
    try {
      const body = { digest: x.digest, action: d, reason, expected_generation: expected }
      if (d === 'deliver') {
        const receipt = await api<Receipt>('/deliveries', {
          release_id: x.id,
          expected_generation: x.generation,
          output_digest: x.digest,
        })
        receipts.refresh()
        showFile(receipt.id)
        notice('已核对 ' + receipt.rows + ' 行，可下载文件')
      } else if (d === 'withdraw') {
        await api(
          '/blocks',
          { release_id: x.id, expected_generation: x.generation, key, kind, reason },
          'PUT',
        )
        display('')
        notice('已撤回。请通知接收方作废已下载的文件。')
      } else if (d === 'rotate' || d === 'disable') {
        const res = await api<{ token?: string }>(path + '/credential', body)
        display(res.token || '')
        notice(d === 'disable' ? '服务密钥已停用' : '请保存仅显示一次的服务密钥')
      } else {
        const endpoint =
          d === 'submit' ? 'submit' : d === 'approve' || d === 'reject' ? 'approval' : 'routing'
        const res = await api<Release>(path + '/' + endpoint, body, d === 'submit' ? 'POST' : 'PUT')
        notice(releaseState(res) + ' · ' + res.name)
      }
      refresh()
      confirm(undefined)
    } catch (e) {
      fail((e as Error).message)
    } finally {
      wait(false)
    }
  }
  async function retry() {
    wait(true)
    fail('')
    try {
      await api(path + '/validate', {})
      refresh()
    } catch (e) {
      fail((e as Error).message)
    } finally {
      wait(false)
    }
  }
  const reasonNeeded = ['approve', 'reject', 'withdraw'].includes(dialog || '')
  const phase = { validated: 0, pending: 1, approved: 2, active: delivered ? 4 : 3 }[x.state]
  return (
    <div className="dlv-content stack">
      <div className="row dlv-wrap">
        <h2>{x.name}</h2>
        <span className="muted">
          {x.scene} · {x.online ? '离线文件 + 在线查询' : '仅离线文件'}
          {x.generation ? ' · G' + x.generation : ''}
        </span>
        <span className="spacer" />
        {x.state === 'draft' && (
          <Button busy={busy} primary onClick={retry}>
            重新预检
          </Button>
        )}
        {x.state === 'retired' && x.online && action('rollback')}
        {(active || x.state === 'paused') && action('withdraw', false, true, '逐主体撤回')}
        {active && action('pause')}
      </div>
      {error && !dialog && <p role="alert">{error}</p>}
      {phase !== undefined && (
        <section className="dlv-detail stack" aria-label="文件交付进度">
          <ol className="dlv-stages">
            {['核对结果', '审核', '发布', '交付', '下载'].map((stage, i) => (
              <li key={stage} aria-current={i === phase ? 'step' : undefined} data-done={i < phase}>
                {stage}
              </li>
            ))}
          </ol>
          <div className="row dlv-next">
            {x.state === 'validated' && (
              <>
                <p>核对下方模型来源与封存明细，再将这批结果提交审核。</p>
                {action('submit', true)}
              </>
            )}
            {x.state === 'pending' && (
              <>
                <p>核对输出范围和有效期，填写审批意见。批准后仍需确认发布。</p>
                {action('reject', false, true)}
                {action('approve', true)}
              </>
            )}
            {x.state === 'approved' && (
              <>
                <p>审批已通过。确认发布后，{x.online ? '可交付文件并配置本机查询。' : '再交付离线文件。'}</p>
                {action('activate', true)}
              </>
            )}
            {active && (
              <>
                <div>
                  <b>
                    {x.filename}.{x.format}
                  </b>
                  <small>
                    {x.rows.toLocaleString('zh-CN')} 行 ·{' '}
                    {delivered ? '已生成，可下载并核对回执。' : '交付后生成可下载的文件和回执。'}
                  </small>
                </div>
                <Button onClick={() => subject.current?.focus()}>
                  {x.online ? '试查结果' : '按主体核对'}
                </Button>
                {delivered ? (
                  <>
                    <Button onClick={() => receiptsHeading.current?.focus()}>查看交付记录</Button>
                    <a
                      className="btn primary"
                      download
                      href={
                        '/v3/projects/' +
                        encodeURIComponent(project) +
                        '/deliveries/' +
                        delivered.id +
                        '/download'
                      }
                    >
                      <Download size={15} /> 下载文件
                    </a>
                  </>
                ) : receipts.loading ? (
                  <small role="status">正在核对交付记录…</small>
                ) : receipts.error ? (
                  <Button onClick={receipts.refresh}>重试读取交付记录</Button>
                ) : (
                  action('deliver', true, false, '交付文件')
                )}
              </>
            )}
          </div>
        </section>
      )}
      {x.state === 'paused' && (
        <section className="dlv-detail row dlv-next">
          <p>
            {x.online ? '查询和交付已暂停。' : '交付已暂停，无法预览或下载文件。'}
            恢复后生成新代次，需重新交付文件。
          </p>
          {action('resume', true)}
        </section>
      )}
      {locked && (
        <p className="muted">
          {x.state === 'rejected'
            ? '此版本已驳回。请派生草稿修改。'
            : '版本已失效。请重新核实依赖或撤回记录，旧结果不能再次下载。'}
        </p>
      )}
      <div className="dlv-detail stack">
        <div className="row">
          <span className="muted">模型</span>
          {x.sources?.length
            ? x.sources.map((v) => (
                <Button key={v.id} title={v.id} onClick={() => go('versions', v.id)}>
                  {v.name}
                  <ChevronRight />
                </Button>
              ))
            : '待预检'}
          {featureId && (
            <>
              <span className="muted">特征</span>
              <Button title={featureId} onClick={() => go('features', featureId)}>
                {feature || featureId}
                <ChevronRight />
              </Button>
            </>
          )}
        </div>
        <div>
          目标 {x.filename}.{x.format}
          {x.online ? ' · HTTP 查询与 SSE' : ''}
        </div>
        {x.sources?.[0]?.task === 'recommendation' && (
          <div>
            策略 Top {x.top_k} · 每类最多 {x.group_limit} · 多样性 {x.diversity.toFixed(2)}
          </div>
        )}
        {x.digest && (
          <>
            <div>
              覆盖 {x.subjects} 个主体 · 空结果 {x.empty} 个 · {x.rows} 行明细 · {x.excluded} 个候选未入选
            </div>
            <small>
              有效期至 {time(x.valid_until)} · 摘要 {x.digest}
            </small>
          </>
        )}
        {x.decision && <p>审批意见 {x.decision}</p>}
      </div>
      {active && x.online && (
        <section className="dlv-detail row dlv-next">
          <p>本机 HTTP 和 SSE 读取这批预计算结果。生成服务密钥后，本机应用可按主体查询。</p>
          <Button onClick={() => endpointHeading.current?.focus()}>查看接口与密钥</Button>
        </section>
      )}
      {['validated', 'pending', 'approved', 'active'].includes(x.state) && (
        <>
          <strong>封存明细 · 最多 10 行</strong>
          <Preview
            api={api}
            path={path + '/preview'}
            choose={active ? (id) => subject.current?.focus(id) : undefined}
          />
        </>
      )}
      {receipts.error && <p role="alert">{receipts.error}</p>}
      {documents.length > 0 && (
        <>
          <h2 ref={receiptsHeading} tabIndex={-1}>
            交付记录
          </h2>
          {documents.map((d) => (
            <div className="dlv-detail stack" key={d.id}>
              <div className="row dlv-wrap">
                <strong>{d.filename}</strong>
                <small>
                  {states[d.state]} · {d.rows} 行 · {d.bytes.toLocaleString()} 字节
                </small>
                <span className="spacer" />
                {active && d.generation === x.generation && d.state === 'committed' && (
                  <Button onClick={() => showFile(file === d.id ? '' : d.id)}>
                    {file === d.id ? '收起' : '查验回执'}
                  </Button>
                )}
              </div>
              <small>交付号 {d.id}</small>
              <small>SHA-256 {d.digest}</small>
              {d.state === 'invalidated' && (
                <Disposal record={d} api={api} refresh={receipts.refresh} notice={notice} />
              )}
              {file === d.id && active && d.state === 'committed' && (
                <Preview api={api} path={'/deliveries/' + d.id + '/preview'} />
              )}
            </div>
          ))}
        </>
      )}
      {active && <Query api={api} x={x} project={project} input={subject} />}
      {active && x.online && (
        <div className="dlv-detail stack">
          <div className="row dlv-wrap">
            <h2 tabIndex={-1} ref={endpointHeading}>
              本机服务
            </h2>
            <span className="spacer" />
            {action('disable')}
            {action('rotate', false, false, '生成或轮换密钥')}
          </div>
          {token && (
            <Field label="服务密钥 · 仅本次显示，离开页面后不可恢复">
              <input aria-label="服务密钥" readOnly value={token} onFocus={(e) => e.target.select()} />
            </Field>
          )}
          <p>
            请求头使用 Authorization Bearer 服务密钥、Content-Type application/json 和唯一的
            Idempotency-Key。密钥不进入地址。
          </p>
          <code>POST {endpoint}/predict</code>
          <code>{JSON.stringify({ scene: x.scene, subject_ref: '主体编号', top_k: x.top_k })}</code>
          <code>GET {endpoint}/stream?request_id=决策号</code>
          <small>SSE 回放一次决策，支持 Last-Event-ID 断线续读。业务服务只能在本机调用。</small>
          <details>
            <summary>持续事件推理与结果订阅</summary>
            <div className="stack">
              <p>
                先用同一服务密钥创建订阅，再提交事件。以下示例对当前发布的预计算结果按主体查询。每次创建订阅使用单独的幂等键。
              </p>
              <code>POST {endpoint}/streams</code>
              <pre>
                {JSON.stringify({ topic_ref: 'decisions', filter: { subject_ref: '主体编号' } }, null, 2)}
              </pre>
              <code>GET {endpoint}/stream?stream_id=订阅号</code>
              <small>服务会推送之后产生的决策。订阅 15 分钟失效，断线可携带 Last-Event-ID 续读。</small>
              <code>POST {endpoint}/events</code>
              <pre>
                {JSON.stringify(
                  {
                    event_id: '事件唯一编号',
                    schema_version: 1,
                    event_time: '实际事件时间（ISO 8601）',
                    scene: x.scene,
                    subject_ref: '主体编号',
                    top_k: x.top_k,
                  },
                  null,
                  2,
                )}
              </pre>
              <small>
                持久队列可用下方入口，每行一个上面的事件对象。受理后由后台消费，结果可从 decisions
                订阅或通过已提交游标续读。
              </small>
              <code>POST {endpoint}/inputs/stream · application/x-ndjson</code>
              <code>GET {endpoint}/inputs/replay?after_seq=0</code>
              <code>{endpoint.replace('http:', 'ws:')}/ws</code>
              <pre>
                {[
                  JSON.stringify({ type: 'subscribe', stream_id: '订阅号', after_seq: 0 }),
                  JSON.stringify({ type: 'ack', stream_id: '订阅号', seq: '当前帧序号（数字）' }),
                  JSON.stringify({ type: 'cancel', stream_id: '订阅号' }),
                ].join('\n')}
              </pre>
              <small>WebSocket 握手需要服务密钥。每帧 12 秒内回传 ack，超时可从最近确认的位置续读。</small>
              <code>DELETE {endpoint}/streams/订阅号</code>
            </div>
          </details>
        </div>
      )}
      {active && x.online && (
        <ConsumerPanel key={token ? 'generated' : 'manual'} x={x} project={project} token={token} />
      )}
      {dialog && (
        <Modal
          inline={dialog !== 'withdraw'}
          title={names[dialog]}
          close={() => {
            if (!busy) {
              confirm(undefined)
              fail('')
            }
          }}
        >
          <div className="stack">
            <strong>
              {x.name} · {x.scene} · 当前 G{expected}
            </strong>
            <p>{instructions[dialog]}</p>
            {dialog === 'deliver' && (
              <p>
                {x.filename}.{x.format} · {x.rows} 行
              </p>
            )}
            {dialog === 'withdraw' && (
              <>
                <Field label="撤回对象">
                  <Choice value={kind} onValueChange={choose}>
                    <option value="subject">主体</option>
                    <option value="item">物品</option>
                  </Choice>
                </Field>
                <Field label="编号">
                  <input value={key} onChange={(e) => select(e.target.value)} />
                </Field>
              </>
            )}
            {reasonNeeded && (
              <Field label={dialog === 'withdraw' ? '撤回原因' : '审批意见'}>
                <input required maxLength={200} value={reason} onChange={(e) => explain(e.target.value)} />
              </Field>
            )}
            <small>确认摘要 {x.digest.slice(0, 16)}…</small>
            {error && <p role="alert">{error}</p>}
            <div className="row">
              <Button
                disabled={busy}
                onClick={() => {
                  confirm(undefined)
                  fail('')
                }}
              >
                取消
              </Button>
              <span className="spacer" />
              <Button
                busy={busy}
                primary
                disabled={(reasonNeeded && !reason.trim()) || (dialog === 'withdraw' && !key.trim())}
                danger={dialog === 'withdraw' || dialog === 'reject'}
                onClick={() => apply(dialog)}
              >
                <ActionLabel>{names[dialog]}</ActionLabel>
              </Button>
            </div>
          </div>
        </Modal>
      )}
    </div>
  )
}
