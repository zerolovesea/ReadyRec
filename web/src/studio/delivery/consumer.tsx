import { useCallback, useState } from 'react'
import { Activity, Pause, Play, RefreshCw, Send } from 'lucide-react'
import { Button, Field, IconButton, useResource, type API } from '../ui'
import { time, type Release, type Result } from './types'

type Consumer = {
  consumer_id: string
  generation: number
  revision: number
  settings: { max_backlog: number; lateness_seconds: number }
  last_seq: number
  committed_seq: number
  backlog: number
  delivered: number
  late: number
  isolated: number
  watermark?: string
  paused: boolean
  fault: string
}
type Receipt = {
  seq: number
  request_id?: string
  event_time: string
  accepted_at: string
  result?: Result
  state: 'committed' | 'late' | 'isolated' | 'expired'
  reason?: string
}
type Page = { consumer: Consumer; items: Receipt[]; next_seq: number }
type EventBody = {
  event_id: string
  subject_ref: string
  schema_version: 1
  event_time: string
  top_k: number
  scene: string
}
const labels = { committed: '已完成', late: '待补算', isolated: '已隔离', expired: '已过期' }
const reasons: Record<string, string> = {
  invalid_envelope: '格式或事件时间无效',
  behind_watermark: '超过允许迟到范围',
  unknown_subject: '主体未命中快照',
}
export function ConsumerPanel({ x, project, token }: { x: Release; project: string; token: string }) {
  const [manual, enter] = useState('')
  const [connected, connect] = useState(false)
  const secret = token || manual
  return (
    <div className="dlv-detail stack">
      <div className="row dlv-wrap">
        <Activity size={17} />
        <h2>事件消费</h2>
        <span className="spacer" />
        {connected && (
          <Button
            onClick={() => {
              connect(false)
              enter('')
            }}
          >
            断开查看
          </Button>
        )}
      </div>
      <small>
        事件按顺序查询已批准的推荐或预测快照。每次提交结果时保存消费位置，断开页面不影响后台消费。
      </small>
      {!connected ? (
        <div className="stack">
          {!token && (
            <Field
              label="本机服务密钥"
              hint="使用上方生成的服务密钥。仅在本页内存中使用，密钥轮换后将建立独立队列。"
            >
              <input
                type="password"
                autoComplete="off"
                value={manual}
                onChange={(e) => enter(e.target.value.trim())}
              />
            </Field>
          )}
          <div className="row">
            <Button primary disabled={!secret} onClick={() => connect(true)}>
              连接事件队列
            </Button>
          </div>
        </div>
      ) : (
        <Queue x={x} project={project} secret={secret} />
      )}
    </div>
  )
}
function Queue({ x, project, secret }: { x: Release; project: string; secret: string }) {
  const request = useCallback<API>(
    async <T,>(path: string, body?: unknown, method?: string) => {
      const url = '/v3/endpoints/' + encodeURIComponent(project) + '~' + encodeURIComponent(x.id) + path
      const response = await fetch(url, {
        method: method || (body ? 'POST' : 'GET'),
        cache: 'no-store',
        credentials: 'omit',
        redirect: 'error',
        mode: 'same-origin',
        headers: { Authorization: 'Bearer ' + secret, 'Content-Type': 'application/json' },
        body: body ? JSON.stringify(body) : undefined,
      })
      const result = await response.json()
      if (!response.ok) throw Error(result.message || '读取本地服务失败')
      return result as T
    },
    [project, x.id, secret],
  )
  const [cursor, setCursor] = useState<number>()
  const [after, seek] = useState('')
  const [text, edit] = useState('')
  const [prepared, retain] = useState<EventBody[]>()
  const [busy, pending] = useState(false)
  const [message, notify] = useState('')
  const [failure, fail] = useState('')
  const { data, loading, error, refresh } = useResource<Page>(
    request,
    '/inputs/replay' + (cursor === undefined ? '' : '?after_seq=' + cursor),
    2000,
  )
  const c = data?.consumer
  async function action(path: string, body: unknown, ok: string) {
    if (busy) return
    pending(true)
    fail('')
    notify('')
    try {
      await request(path, body, path === '/consumer' ? 'PUT' : 'POST')
      if (path === '/inputs') {
        retain(undefined)
        edit('')
        setCursor(undefined)
        seek('')
      }
      notify(ok)
      refresh()
    } catch (e) {
      fail((e as Error).message)
    } finally {
      pending(false)
    }
  }
  function submit() {
    const subjects = text
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter(Boolean)
    if (subjects.length < 1 || subjects.length > 100) {
      fail('每批请填写 1 至 100 个主体编号')
      return
    }
    const events =
      prepared ??
      subjects.map((subject_ref) => ({
        subject_ref,
        event_id: crypto.randomUUID(),
        event_time: new Date().toISOString(),
        schema_version: 1 as const,
        top_k: x.top_k,
        scene: x.scene,
      }))
    retain(events)
    void action('/inputs', { events }, '已受理 ' + events.length + ' 条事件，请查看消费状态和结果')
  }
  if (error)
    return (
      <div className="stack">
        <p role="alert">{error}</p>
        <div className="row">
          <Button
            onClick={() => {
              setCursor(undefined)
              refresh()
            }}
          >
            重新连接
          </Button>
        </div>
      </div>
    )
  if (loading || !data || !c) return <small>正在读取检查点…</small>
  return (
    <>
      <div className="row dlv-wrap">
        <strong>{c.paused ? '已暂停' : '消费中'}</strong>
        <small>发布代次 G{c.generation} · 每 2 秒刷新</small>
        <span className="spacer" />
        <IconButton label="刷新队列" onClick={refresh}>
          <RefreshCw />
        </IconButton>
        <Button
          busy={busy}
          onClick={() =>
            void action(
              '/consumer',
              { expected_revision: c.revision, action: c.paused ? 'resume' : 'pause' },
              c.paused ? '已从上次提交位置恢复' : '已暂停消费，仍可接收事件',
            )
          }
        >
          {c.paused ? <Play /> : <Pause />}
          {c.paused ? '恢复消费' : '暂停消费'}
        </Button>
      </div>
      {c.fault && (
        <p role="alert">连续提交失败，已暂停。请检查工作区和存储后恢复，检查点仍在上次成功位置。</p>
      )}
      <div className="dlv-measures">
        <div>
          <small>已提交 / 接收位置</small>
          <b>
            {c.committed_seq} / {c.last_seq}
          </b>
        </div>
        <div>
          <small>积压 / 上限</small>
          <b>
            {c.backlog} / {c.settings.max_backlog}
          </b>
        </div>
        <div>
          <small>有效决策</small>
          <b>{c.delivered}</b>
        </div>
        <div>
          <small>待补算 / 隔离</small>
          <b>
            {c.late} / {c.isolated}
          </b>
        </div>
      </div>
      {c.watermark && <small>最新事件时点 {time(c.watermark)}</small>}
      <details>
        <summary>消费设置</summary>
        <form
          key={c.revision}
          className="stack"
          onSubmit={(e) => {
            e.preventDefault()
            const form = new FormData(e.currentTarget)
            void action(
              '/consumer',
              {
                action: 'configure',
                expected_revision: c.revision,
                settings: {
                  max_backlog: Number(form.get('limit')),
                  lateness_seconds: Number(form.get('delay')),
                },
              },
              '已更新消费设置',
            )
          }}
        >
          <div className="dlv-rule-inputs">
            <Field label="积压上限">
              <input
                name="limit"
                type="number"
                required
                min={1}
                max={10000}
                defaultValue={c.settings.max_backlog}
              />
            </Field>
            <Field label="允许迟到（秒）">
              <input
                name="delay"
                type="number"
                required
                min={0}
                max={86400}
                defaultValue={c.settings.lateness_seconds}
              />
            </Field>
          </div>
          <small>
            每个服务密钥和发布代次独立消费。超过允许迟到范围的事件可在受理后 24
            小时内补算。配置仅在积压清空后可更改。
          </small>
          <Button type="submit" busy={busy} disabled={c.backlog > 0}>
            保存消费设置
          </Button>
        </form>
      </details>
      <Field
        label="提交本机事件"
        hint="每行一个快照中的主体编号，最多 100 行。自动生成唯一事件号，使用当前时间和本版本 Top K。"
      >
        <textarea
          rows={3}
          disabled={busy}
          value={text}
          placeholder="从封存明细复制主体编号"
          onChange={(e) => {
            edit(e.target.value)
            retain(undefined)
          }}
        />
      </Field>
      <div className="row dlv-wrap">
        <Button primary busy={busy} onClick={submit} disabled={!text.trim()}>
          <Send />
          {prepared ? '以原事件号重试' : '提交事件'}
        </Button>
        <small role="status">{message}</small>
      </div>
      {failure && <p role="alert">{failure}</p>}
      <div className="row dlv-wrap">
        <b>{cursor === undefined ? '实时结果' : '游标回放'}</b>
        <span className="spacer" />
        <input
          aria-label="起始游标"
          className="dlv-offset"
          type="number"
          min={0}
          max={c.committed_seq}
          step={1}
          placeholder="游标"
          value={after}
          onChange={(e) => seek(e.target.value)}
        />
        <Button
          disabled={!Number.isSafeInteger(+after) || +after < 0 || +after > c.committed_seq}
          onClick={() => setCursor(+after)}
        >
          从此续读
        </Button>
        {cursor !== undefined && (
          <>
            <Button
              disabled={data.next_seq >= c.committed_seq}
              onClick={() => {
                seek(String(data.next_seq))
                setCursor(data.next_seq)
              }}
            >
              下一页
            </Button>
            <Button
              onClick={() => {
                setCursor(undefined)
                seek('')
              }}
            >
              回到实时
            </Button>
          </>
        )}
      </div>
      <small>实时查看最近 10 条。输入 0 从头查看，其他游标从下一条开始。结果保留 24 小时。</small>
      {data.items.length === 0 ? (
        <p className="muted">此位置之后暂无结果。</p>
      ) : (
        data.items.map((item) => (
          <details key={item.seq}>
            <summary>
              #{item.seq} · {labels[item.state]} · {time(item.accepted_at)}{' '}
              {item.result ? ' · ' + item.result.items.length + ' 项' : ''}
            </summary>
            {item.reason && <p>{reasons[item.reason]}</p>}
            {item.state === 'late' && (
              <Button
                busy={busy}
                disabled={c.paused}
                onClick={() =>
                  void action(
                    '/inputs/' + item.seq + '/retry',
                    { expected_revision: c.revision },
                    '已按原事件补算',
                  )
                }
              >
                补算事件
              </Button>
            )}
            {item.result && (
              <div className="stack">
                <small>
                  决策号 {item.request_id} · 事件时间 {time(item.event_time)}
                </small>
                <div className="dlv-table">
                  <table>
                    <thead>
                      <tr>
                        <th>排名</th>
                        <th>物品</th>
                        <th>分值</th>
                        <th>依据</th>
                      </tr>
                    </thead>
                    <tbody>
                      {item.result.items.map((v) => (
                        <tr key={v.rank}>
                          <td>{v.rank}</td>
                          <td>{v.item_id || '—'}</td>
                          <td>{v.score}</td>
                          <td>{v.reason}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                {item.result.short_reason && <small>可用候选少于 Top K</small>}
              </div>
            )}
          </details>
        ))
      )}
    </>
  )
}
