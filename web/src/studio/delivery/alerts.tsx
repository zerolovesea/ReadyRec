import { Choice } from '../../shared/Choice'
import { useState } from 'react'
import { ArrowLeft, Bell, BellOff, Check, CircleCheck, Copy, History, Plus, RefreshCw } from 'lucide-react'
import { Button, IconButton, Field, Modal, Panel, type StudioProps } from '../ui'
import { time } from './types'

const catalog = {
  ctr: ['点击率', '%', '曝光'],
  conversion_rate: ['成交曝光率', '%', '曝光'],
  revenue_per_impression: ['每次曝光成交额', '元', '曝光'],
  empty_rate: ['空名单率', '%', '请求'],
  p95_ms: ['P95 延迟', '毫秒', '请求'],
  p99_ms: ['P99 延迟', '毫秒', '请求'],
} as const
type Metric = keyof typeof catalog
const labels = {
  normal: '正常',
  waiting: '待评估',
  disabled: '已停用',
  pending: '待连续验证',
  firing: '已触发',
  breach: '超出阈值',
  quiet: '静默中',
  no_data: '无数据',
  low_sample: '样本不足',
}
type Status = keyof typeof labels
type Reading = { from: string; until: string; samples: number; value: number | null; state: Status }
type Incident = {
  id: string
  opened_at: string
  evidence: Reading[]
  acknowledged_at?: string
  note?: string
  closed_at?: string
  reason?: 'recovered' | 'disabled'
  recovery?: Reading
}
type Rule = {
  id: string
  name: string
  owner: string
  scene: string
  release_id: string
  metric: Metric
  compare: 'lt' | 'gt'
  threshold: number
  minimum: number
  window_minutes: number
  consecutive: number
  cooldown_minutes: number
  enabled: boolean
  changed_at: string
  created_at: string
  metric_version: string
  readings: Reading[]
  state: Status
  streak: number
  quiet_until?: string
  history: Incident[]
}
type Source = { scene: string; name: string; release_id: string; generation: number }
export type Alerts = { items: Rule[]; as_of: string; background?: { checked_at: string; ok: boolean } }
type Props = Pick<StudioProps, 'notice' | 'api' | 'go'> & {
  back: () => void
  refresh: () => void
  alerts?: Alerts
  error: string
  sources: Source[]
  interval: number
  setInterval: (n: number) => void
  loading: boolean
}
export function current(rule: Rule) {
  const incident = rule.history[0]
  return incident && !incident.closed_at ? incident : undefined
}
function scope(rule: Rule, sources: Source[]) {
  if (rule.release_id) {
    const source = sources.find((s) => s.release_id === rule.release_id)
    return source ? source.name + ' · ' + source.scene + ' · G' + source.generation : rule.release_id
  }
  return rule.scene || '全部场景'
}
function factor(metric: Metric) {
  return catalog[metric][1] === '%' ? 100 : 1
}
function show(metric: Metric, value?: number | null) {
  if (value == null) return '—'
  return (
    Number((value * factor(metric)).toFixed(4)).toLocaleString('zh-CN', { maximumFractionDigits: 4 }) +
    catalog[metric][1]
  )
}
function condition(rule: Rule) {
  return (
    catalog[rule.metric][0] +
    (rule.compare === 'lt' ? ' 低于 ' : ' 高于 ') +
    show(rule.metric, rule.threshold)
  )
}
type Action =
  | { mode: 'new'; base?: Rule }
  | { mode: 'status'; rule: Rule }
  | { mode: 'ack'; rule: Rule; incident: Incident }
function Configure({ sources, base }: { sources: Source[]; base?: Rule }) {
  const [metric, setMetric] = useState<Metric>(base?.metric || 'ctr')
  const ratio = factor(metric) === 100
  const target = base?.release_id ? 'release/' + base.release_id : base?.scene ? 'scene/' + base.scene : ''
  return (
    <>
      <div className="dlv-rule-inputs">
        <Field label="规则名称">
          <input
            name="name"
            required
            maxLength={60}
            placeholder="例如，首页点击率下降"
            defaultValue={base ? base.name + ' 副本' : ''}
          />
        </Field>
        <Field label="负责人">
          <input name="owner" required maxLength={40} placeholder="成员或团队" defaultValue={base?.owner} />
        </Field>
      </div>
      <Field label="监测范围">
        <Choice name="target" defaultValue={target}>
          <option value="">全部场景</option>
          <optgroup label="按场景合并版本">
            {Array.from(new Set(sources.map((s) => s.scene))).map((name) => (
              <option key={name} value={'scene/' + name}>
                {name}
              </option>
            ))}
          </optgroup>
          <optgroup label="指定发布版本">
            {sources.map((s) => (
              <option key={s.release_id} value={'release/' + s.release_id}>
                {s.name} · {s.scene} · G{s.generation}
              </option>
            ))}
          </optgroup>
        </Choice>
      </Field>
      <Field label="指标">
        <Choice name="metric" value={metric} onValueChange={(choice) => setMetric(choice as Metric)}>
          {(Object.keys(catalog) as Metric[]).map((key) => (
            <option key={key} value={key}>
              {catalog[key][0]}
            </option>
          ))}
        </Choice>
      </Field>
      <div className="dlv-rule-inputs" key={metric}>
        <Field label="触发条件">
          <Choice
            name="compare"
            defaultValue={
              base?.metric === metric ? base.compare : catalog[metric][2] === '请求' ? 'gt' : 'lt'
            }
          >
            <option value="lt">低于</option>
            <option value="gt">高于</option>
          </Choice>
        </Field>
        <Field label={'阈值（' + catalog[metric][1] + '）'}>
          <input
            type="number"
            required
            name="threshold"
            min={0}
            max={ratio ? 100 : 1e9}
            step="any"
            defaultValue={
              base?.metric === metric ? Number((base.threshold * factor(metric)).toPrecision(12)) : undefined
            }
          />
        </Field>
        <Field label="窗口长度">
          <Choice name="window" defaultValue={base?.window_minutes || 5}>
            {[1, 5, 15, 60, 1440].map((n) => (
              <option key={n} value={n}>
                {n < 60 ? n + ' 分钟' : n / 60 + ' 小时'}
              </option>
            ))}
          </Choice>
        </Field>
        <Field label={'每窗最少' + catalog[metric][2] + '数'}>
          <input
            type="number"
            required
            name="minimum"
            min={1}
            max={1e9}
            defaultValue={base?.minimum || 100}
          />
        </Field>
        <Field label="连续窗口数">
          <input
            type="number"
            required
            name="consecutive"
            min={1}
            max={12}
            defaultValue={base?.consecutive || 1}
          />
        </Field>
        <Field label="恢复后静默（分钟）">
          <input
            type="number"
            required
            name="cooldown"
            min={0}
            max={10080}
            defaultValue={base?.cooldown_minutes ?? 30}
          />
        </Field>
      </div>
      <small>
        每次刷新按当前时刻向前划分相邻窗口。每窗均满足样本数且连续越界才触发，断流与低样本不触发恢复。仅在本工作区显示。
      </small>
    </>
  )
}
function ruleFrom(fields: FormData) {
  const [group, value] = String(fields.get('target')).split('/')
  const metric = String(fields.get('metric')) as Metric
  return {
    name: String(fields.get('name')).trim(),
    owner: String(fields.get('owner')).trim(),
    scene: group === 'scene' ? value : '',
    release_id: group === 'release' ? value : '',
    metric,
    compare: fields.get('compare'),
    threshold: Number(fields.get('threshold')) / factor(metric),
    minimum: Number(fields.get('minimum')),
    window_minutes: Number(fields.get('window')),
    consecutive: Number(fields.get('consecutive')),
    cooldown_minutes: Number(fields.get('cooldown')),
  }
}
function Readings({ rule, items }: { rule: Rule; items: Reading[] }) {
  if (items.length === 0) return null
  return (
    <div className="dlv-table">
      <table>
        <thead>
          <tr>
            <th>窗口起点</th>
            <th>截止</th>
            <th>{catalog[rule.metric][2]}数</th>
            <th>{catalog[rule.metric][0]}</th>
            <th>判定</th>
          </tr>
        </thead>
        <tbody>
          {items.map((x) => (
            <tr key={x.from}>
              <td>{time(x.from)}</td>
              <td>{time(x.until)}</td>
              <td>{x.samples.toLocaleString()}</td>
              <td>{show(rule.metric, x.value)}</td>
              <td data-signal={x.state}>{labels[x.state]}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
export function AlertCenter({
  api,
  notice,
  go,
  alerts,
  refresh,
  back,
  sources,
  interval,
  setInterval,
  error,
  loading,
}: Props) {
  const [action, setAction] = useState<Action>()
  const [selected, pick] = useState('')
  const [history, setHistory] = useState(false)
  const [busy, setBusy] = useState(false)
  const [problem, fail] = useState('')
  const rules = alerts?.items || []
  const list = selected ? rules.filter((a) => a.id === selected) : rules
  const incidents = list
    .flatMap((rule) => rule.history.map((event) => ({ rule, event })))
    .sort((a, b) => b.event.opened_at.localeCompare(a.event.opened_at))
  function open(mode: Action) {
    fail('')
    setAction(mode)
  }
  function acknowledge(rule: Rule, incident: Incident) {
    return (
      !incident.acknowledged_at &&
      !incident.closed_at && (
        <Button primary onClick={() => open({ mode: 'ack', rule, incident })}>
          <Check />
          确认告警
        </Button>
      )
    )
  }
  const title =
    action?.mode === 'new'
      ? '新建告警规则'
      : action?.mode === 'ack'
        ? '确认告警'
        : action?.rule.enabled
          ? '停用规则'
          : '启用规则'
  async function submit(fields: FormData) {
    if (!action) return
    fail('')
    setBusy(true)
    try {
      if (action.mode === 'new') {
        const result = await api<Rule>('/alerts', ruleFrom(fields))
        pick(result.id)
        setHistory(false)
      } else if (action.mode === 'ack') {
        await api(
          '/alerts/' + action.rule.id + '/ack',
          { incident_id: action.incident.id, note: fields.get('note') },
          'PUT',
        )
      } else {
        const rule = action.rule
        await api(
          '/alerts/' + rule.id + '/status',
          {
            expected_changed_at: rule.changed_at,
            enabled: !rule.enabled,
            incident_id: current(rule)?.id || '',
          },
          'PUT',
        )
      }
      setAction(undefined)
      refresh()
      notice(
        action.mode === 'new'
          ? '规则已保存，正在评估'
          : action.mode === 'ack'
            ? '已记录确认意见'
            : action.rule.enabled
              ? '规则已停用'
              : '规则已启用',
      )
    } catch (e) {
      fail((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Panel
      className="dlv-list"
      sidebar={
        <>
          <h2 className="side-title">监测规则</h2>
          <button className={'dlv-version ' + (!selected ? 'current' : '')} onClick={() => pick('')}>
            <b>全部规则 · {rules.length}</b>
            <small>{rules.filter((a) => current(a) && !current(a)?.acknowledged_at).length} 条待确认</small>
          </button>
          {rules.map((rule) => (
            <button
              className={'dlv-version ' + (selected === rule.id ? 'current' : '')}
              key={rule.id}
              onClick={() => pick(rule.id)}
            >
              <b>{rule.name}</b>
              <small>
                {scope(rule, sources)} · {labels[rule.state]}
              </small>
            </button>
          ))}
        </>
      }
      toolbar={
        <>
          <Button onClick={back}>
            <ArrowLeft />
            服务指标
          </Button>
          <Button className={history ? 'active' : ''} onClick={() => setHistory(!history)}>
            {history ? <Bell /> : <History />}
            {history ? '查看规则' : '事件历史'}
          </Button>
          <span className="spacer" />
          <Choice
            aria-label="告警刷新周期"
            className="dlv-period"
            value={interval}
            onValueChange={(choice) => setInterval(+choice)}
          >
            {[0, 5, 30, 60].map((n) => (
              <option key={n} value={n}>
                {n ? n + ' 秒刷新' : '手动刷新'}
              </option>
            ))}
          </Choice>
          <IconButton label="刷新告警" onClick={refresh}>
            <RefreshCw />
          </IconButton>
          <Button primary onClick={() => open({ mode: 'new' })}>
            <Plus />
            新建规则
          </Button>
        </>
      }
    >
      <div className="dlv-content stack dlv-monitor">
        <div className="row dlv-wrap">
          <h2>{history ? '事件历史' : '效果告警'}</h2>
          {selected && <Button onClick={() => pick('')}>全部规则</Button>}
          <span className="spacer" />
          {alerts && <small>评估于 {time(alerts.as_of)}</small>}
        </div>
        {error && <p role="alert">未能完成评估，数据可能已过期。{error}</p>}
        <small>
          工作台服务运行期间每 60 秒评估启用的规则，刷新页面时也会评估。点击与成交按曝光时点归属，观察曝光后
          24 小时内已上报的反馈。仅在工作区提醒。
        </small>
        {alerts?.background && (
          <small role={alerts.background.ok ? 'status' : 'alert'}>
            最近后台检查 {time(alerts.background.checked_at)} ·{' '}
            {alerts.background.ok ? '已完成' : '未完成，请检查工作区状态'}
          </small>
        )}
        {loading ? (
          <p>正在评估…</p>
        ) : history ? (
          <>
            {!incidents.length && <p className="dlv-empty">暂无告警事件</p>}
            {incidents.map(({ rule, event }) => (
              <div key={event.id} className="dlv-detail stack">
                <div className="row dlv-wrap">
                  <strong>{rule.name}</strong>
                  <span>{time(event.opened_at)}</span>
                  <span className="spacer" />
                  <b
                    data-signal={
                      event.reason === 'recovered' ? 'normal' : event.closed_at ? 'disabled' : 'firing'
                    }
                  >
                    {event.reason === 'recovered'
                      ? '已恢复'
                      : event.closed_at
                        ? '停用关闭'
                        : event.acknowledged_at
                          ? '处理中'
                          : '待确认'}
                  </b>
                  {acknowledge(rule, event)}
                </div>
                <div>
                  {scope(rule, sources)} · {condition(rule)} · 负责人 {rule.owner}
                </div>
                {event.note && event.acknowledged_at && (
                  <div>
                    <small>确认于 {time(event.acknowledged_at)}</small>
                    <p>{event.note}</p>
                  </div>
                )}
                {event.closed_at && (
                  <div>
                    关闭于 {time(event.closed_at)}
                    {event.recovery &&
                      ' · 恢复值 ' +
                        show(rule.metric, event.recovery.value) +
                        ' · 样本 ' +
                        event.recovery.samples}
                  </div>
                )}
                <details>
                  <summary>触发依据 · {show(rule.metric, event.evidence[0]?.value)}</summary>
                  <Readings rule={rule} items={event.evidence} />
                  <small>
                    事件号 {event.id} · {rule.metric_version}
                  </small>
                </details>
              </div>
            ))}
          </>
        ) : (
          <>
            {!list.length && !error && (
              <div className="dlv-empty">
                <Bell size={26} />
                <h2>为关键指标设置告警</h2>
                <p>从点击率、成交曝光率、空名单率和请求延迟等指标中选择，指定监测范围和样本量。</p>
                <Button primary onClick={() => open({ mode: 'new' })}>
                  创建第一条规则
                </Button>
              </div>
            )}
            {list.map((rule) => {
              const incident = current(rule)
              const latest = rule.readings[0]
              return (
                <div className="dlv-detail stack" key={rule.id}>
                  <div className="row dlv-wrap">
                    <strong>{rule.name}</strong>
                    <span data-signal={rule.state}>
                      {rule.state === 'normal' ? <CircleCheck size={14} /> : null}
                      {labels[rule.state]}
                    </span>
                    <span className="spacer" />
                    {incident && <b data-signal="firing">{incident.acknowledged_at ? '处理中' : '待确认'}</b>}
                    {incident && acknowledge(rule, incident)}
                    <IconButton
                      label={'复制规则 ' + rule.name}
                      onClick={() => open({ mode: 'new', base: rule })}
                    >
                      <Copy />
                    </IconButton>
                    <IconButton
                      label={(rule.enabled ? '停用规则 ' : '启用规则 ') + rule.name}
                      onClick={() => open({ mode: 'status', rule })}
                    >
                      {rule.enabled ? <BellOff /> : <Bell />}
                    </IconButton>
                  </div>
                  <div className="row dlv-wrap">
                    {rule.release_id ? (
                      <button className="dlv-link" onClick={() => go('deploy', rule.release_id)}>
                        {scope(rule, sources)}
                      </button>
                    ) : (
                      scope(rule, sources)
                    )}{' '}
                    · {condition(rule)} <span className="spacer" />
                    <small>负责人 {rule.owner}</small>
                  </div>
                  <div className="dlv-measures">
                    <div>
                      <small>当前值</small>
                      <b>{show(rule.metric, latest?.value)}</b>
                    </div>
                    <div>
                      <small>{catalog[rule.metric][2]}数 / 最少</small>
                      <b>
                        {latest?.samples ?? '—'} / {rule.minimum}
                      </b>
                    </div>
                    <div>
                      <small>连续越界 / 所需</small>
                      <b>
                        {rule.streak} / {rule.consecutive}
                      </b>
                    </div>
                    <div>
                      <small>窗口 / 静默期</small>
                      <b>
                        {rule.window_minutes} / {rule.cooldown_minutes} 分
                      </b>
                    </div>
                  </div>
                  {rule.quiet_until && <small>恢复后静默至 {time(rule.quiet_until)}</small>}
                  <div className="row dlv-wrap">
                    <small>{rule.metric_version}</small>
                    <span className="spacer" />
                    <Button
                      onClick={() => {
                        pick(rule.id)
                        setHistory(true)
                      }}
                    >
                      <History />
                      查看历史 · {rule.history.length}
                    </Button>
                  </div>
                  {latest && (
                    <details>
                      <summary>查看窗口明细</summary>
                      <Readings rule={rule} items={rule.readings} />
                    </details>
                  )}
                </div>
              )
            })}
          </>
        )}
      </div>
      {action && (
        <Modal
          title={title}
          close={() => {
            if (!busy) setAction(undefined)
          }}
        >
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault()
              void submit(new FormData(e.currentTarget))
            }}
          >
            {action.mode === 'new' ? (
              <Configure sources={sources} base={action.base} />
            ) : (
              <>
                <strong>
                  {action.rule.name} · {condition(action.rule)}
                </strong>
                {action.mode === 'ack' ? (
                  <>
                    <small>
                      触发于 {time(action.incident.opened_at)}。确认后事件仍保留，指标恢复时自动关闭。
                    </small>
                    <Field label="处置记录">
                      <textarea
                        required
                        name="note"
                        maxLength={400}
                        placeholder="记录影响范围和处理措施，避免填写敏感信息"
                      />
                    </Field>
                  </>
                ) : (
                  <p>
                    {action.rule.enabled
                      ? '将停止评估并关闭此规则的活跃事件，保留历史。'
                      : '下次刷新将用最近窗口重新评估。'}
                  </p>
                )}
              </>
            )}
            {problem && <p role="alert">{problem}</p>}
            <div className="row">
              <span className="spacer" />
              <Button disabled={busy} onClick={() => setAction(undefined)}>
                取消
              </Button>
              <Button busy={busy} primary type="submit">
                {action.mode === 'new' ? '保存并评估' : title}
              </Button>
            </div>
          </form>
        </Modal>
      )}
    </Panel>
  )
}
