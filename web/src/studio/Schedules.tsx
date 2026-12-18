import { Choice } from '../shared/Choice'
import { useState } from 'react'
import { CalendarClock, Plus, ArrowRight, Pause, Play } from 'lucide-react'
import { Button, Field, Modal, type StudioProps, useResource } from './ui'
import type { Run } from './trainer/types'
import type { components } from './contracts'

const periods = { once: '仅一次', daily: '每天', weekly: '每周' }
const states = { armed: '已启用', paused: '已暂停', cancelled: '已取消', done: '已结束' }
const outcomes = { failed: '未提交', skipped: '已跳过', submitted: '已提交' }
type Job = components['schemas']['Schedule']
export function localInput(now: Date) {
  return new Date(now.valueOf() - now.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
function NewSchedule({ api, close, done }: { api: StudioProps['api']; close: () => void; done: () => void }) {
  const runs = useResource<{ items: Run[] }>(api, '/runs')
  const approved = runs.data?.items.filter((r) => r.approved && r.state === 'succeeded') ?? []
  const [id, choose] = useState(''),
    [period, repeat] = useState<keyof typeof periods>('once')
  const [when, first] = useState(() => localInput(new Date(Date.now() + 3600000)))
  const [remaining, times] = useState(3),
    [latest, follow] = useState(false)
  const [busy, wait] = useState(false),
    [error, fail] = useState('')
  const source = approved.find((r) => r.id === id) ?? approved[0]
  async function submit() {
    if (!source || busy) return
    wait(true)
    fail('')
    try {
      const next = new Date(when)
      if (!Number.isFinite(next.valueOf()) || next.valueOf() <= Date.now())
        throw Error('请选择未来的首次执行时间。')
      await api('/schedules', {
        source_id: source.id,
        digest: source.digest,
        period,
        next_at: next.toISOString(),
        remaining: period === 'once' ? 1 : remaining,
        latest_matching: latest,
      } satisfies components['schemas']['ScheduleRequest'])
      done()
    } catch (e) {
      fail((e as Error).message)
    } finally {
      wait(false)
    }
  }
  return (
    <Modal title="新建训练计划" close={close}>
      {!source ? (
        <p>{runs.error || (runs.loading ? '正在读取模型…' : '请先在模型仓库批准一个基准模型。')}</p>
      ) : (
        <form
          className="stack"
          onSubmit={(e) => {
            e.preventDefault()
            void submit()
          }}
        >
          <Field label="已批准的基准模型">
            <Choice value={source.id} onValueChange={choose}>
              {approved.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.name} · {r.version_name}
                </option>
              ))}
            </Choice>
          </Field>
          <Field label="训练输入">
            <Choice
              value={latest ? 'latest' : 'fixed'}
              onValueChange={(choice) => follow(choice === 'latest')}
            >
              <option value="fixed">固定版本 · {source.feature_name}</option>
              <option value="latest">执行时选用同配方的最新已保存版本</option>
            </Choice>
          </Field>
          <Field
            label="首次执行时间（本机）"
            hint="周期按 UTC 时间计算。工作台关闭期间错过的执行最多补跑 15 分钟内的任务。"
          >
            <input type="datetime-local" required value={when} onChange={(e) => first(e.target.value)} />
          </Field>
          <div className="schedule-grid">
            <Field label="重复">
              <Choice value={period} onValueChange={(choice) => repeat(choice as keyof typeof periods)}>
                {Object.entries(periods).map(([id, title]) => (
                  <option key={id} value={id}>
                    {title}
                  </option>
                ))}
              </Choice>
            </Field>
            <Field label="执行次数">
              <input
                required
                type="number"
                min={1}
                max={30}
                disabled={period === 'once'}
                value={period === 'once' ? 1 : remaining}
                onChange={(e) => times(+e.target.value)}
              />
            </Field>
          </div>
          <p>
            使用本机 CPU 和已选参数，单次最长 {source.params.timeout} 秒。训练结果进入待审列表，不自动发布。
          </p>
          {error && <p role="alert">{error}</p>}
          <div className="row">
            <span className="spacer" />
            <Button type="button" onClick={close}>
              取消
            </Button>
            <Button primary type="submit" busy={busy}>
              确认启用
            </Button>
          </div>
        </form>
      )}
    </Modal>
  )
}

export default function Schedules({ api, go, notice }: Pick<StudioProps, 'api' | 'go' | 'notice'>) {
  const { data, error, refresh } = useResource<{ items: Job[] }>(api, '/schedules', 10000)
  const [dialog, open] = useState(false),
    [busy, wait] = useState(''),
    [cancel, ask] = useState<Job>()
  async function change(item: Job, action: string) {
    wait(item.id)
    try {
      await api('/schedules/' + item.id, { revision: item.revision, action }, 'PUT')
      notice('训练计划已更新。')
    } catch (e) {
      notice((e as Error).message)
    } finally {
      ask(undefined)
      wait('')
      refresh()
    }
  }
  return (
    <section className="stack schedule" aria-label="定时训练">
      <div className="row">
        <CalendarClock />
        <h2>定时训练</h2>
        <span className="spacer" />
        <Button onClick={() => open(true)}>
          <Plus />
          新建计划
        </Button>
      </div>
      {error && <p role="alert">{error}</p>}
      {data?.items.length === 0 && (
        <small>按已批准的模型参数定时训练。启动器运行时生效，可关闭浏览器。</small>
      )}
      {data?.items.map((item) => (
        <div key={item.id} className="card stack">
          <div className="row">
            <b>{item.model}</b>
            <small>{states[item.state]}</small>
            <span className="spacer" />
            {['armed', 'paused'].includes(item.state) && (
              <>
                <Button
                  disabled={!!busy}
                  onClick={() => void change(item, item.state === 'armed' ? 'pause' : 'resume')}
                >
                  {item.state === 'armed' ? (
                    <>
                      <Pause />
                      暂停
                    </>
                  ) : (
                    <>
                      <Play />
                      恢复
                    </>
                  )}
                </Button>
                <Button disabled={!!busy} onClick={() => ask(item)}>
                  取消计划
                </Button>
              </>
            )}
          </div>
          <small>
            {periods[item.period]} · {item.feature} · {item.latest_matching ? '同配方最新版本' : '固定版本'}
            {['armed', 'paused'].includes(item.state) &&
              ' · 下次 ' + new Date(item.next_at).toLocaleString() + ' · 剩余 ' + item.remaining + ' 次'}
          </small>
          {item.history.length > 0 && (
            <details>
              <summary>执行记录 · {item.history.length}</summary>
              {item.history.map((h) => (
                <div key={h.at} className="row">
                  <small>
                    {new Date(h.at).toLocaleString()} · {outcomes[h.state]}
                  </small>
                  {h.message}
                  <span className="spacer" />
                  {h.run_id && (
                    <Button onClick={() => go('experiments', h.run_id)}>
                      查看实验
                      <ArrowRight />
                    </Button>
                  )}
                </div>
              ))}
            </details>
          )}
        </div>
      ))}
      {dialog && (
        <NewSchedule
          api={api}
          close={() => open(false)}
          done={() => {
            open(false)
            refresh()
            notice('已启用定时训练。')
          }}
        />
      )}
      {cancel && (
        <Modal title="取消后续训练" close={() => ask(undefined)}>
          <div className="stack">
            <p>停止「{cancel.model}」的后续计划。已提交的实验继续运行，历史记录保留。</p>
            <div className="row">
              <span className="spacer" />
              <Button onClick={() => ask(undefined)}>返回</Button>
              <Button busy={!!busy} danger onClick={() => void change(cancel, 'cancel')}>
                确认取消
              </Button>
            </div>
          </div>
        </Modal>
      )}
    </section>
  )
}
