import { ConfirmProvider, useConfirmation } from './shared/Confirm'
import { useState, useEffect, useCallback } from 'react'
import {
  ArrowRight,
  LogOut,
  RefreshCw,
  ShieldCheck,
  Eye,
  EyeOff,
  Moon,
  Sun,
  ArrowLeft,
  LoaderCircle,
} from 'lucide-react'
import { Client, type Workspace, type V2, type Discovery } from './api/client'
import * as v1 from './api/check-v1'
import * as v2 from './api/check-v2'
import { Failure, Select } from './shared/ui'
import { useAction } from './shared/hooks'
import { Task } from './task/Task'
import { Spark } from './task/batch/Spark'
import { Batch } from './task/batch/Batch'
import { Sequence } from './dashboard/Sequence'
import { type Observation, sample } from './dashboard/insight'

type Session = { client: Client } & (
  { protocol: 'v1'; workspace: Workspace } | { protocol: 'v2'; workspace: V2['Workspace'] }
)

function Brand() {
  return <div className="brand" role="img" aria-label="ReadyRec" />
}

function Theme() {
  const [dark, toggle] = useState(() => document.documentElement.classList.contains('dark'))
  function change() {
    document.documentElement.classList.toggle('dark', !dark)
    toggle(!dark)
  }
  return (
    <button
      className="quiet icon"
      aria-label={dark ? '切换浅色' : '切换深色'}
      title={dark ? '切换浅色' : '切换深色'}
      onClick={change}
    >
      {dark ? <Sun size={18} /> : <Moon size={18} />}
    </button>
  )
}

async function authenticate(
  client: Client,
  protocol: Session['protocol'],
  signal: AbortSignal,
): Promise<Session> {
  return protocol === 'v1'
    ? { client, protocol, workspace: await client.request('/v1/workspace', v1.getWorkspace, { signal }) }
    : { client, protocol, workspace: await client.request('/v2/workspace', v2.Workspace, { signal }) }
}

function Login({ login, expired }: { login: (value: Session) => void; expired: () => void }) {
  const [token, enter] = useState('')
  const [visible, show] = useState(false)
  const urlProtocol = new URLSearchParams(location.search).get('protocol')
  const [protocol, set] = useState<Session['protocol']>(
    (urlProtocol ?? import.meta.env.VITE_PROTOCOL) === 'v2' ? 'v2' : 'v1',
  )
  const action = useAction()
  return (
    <main className="entry">
      <div className="login-theme">
        <Theme />
      </div>
      <Brand />
      <div className="login-frame">
        <section className="intro">
          <div>
            <h1>推荐工作台</h1>
            <p key={protocol}>
              {protocol === 'v1'
                ? '连接内容表，生成推荐并核对每一条结果。'
                : '按学习历史生成课程名单，审核模型并跟踪交付。'}
            </p>
          </div>
          <Sequence batch={protocol === 'v2'} />
        </section>
        <form
          className="login"
          onSubmit={(event) => {
            event.preventDefault()
            const client = new Client(token, expired)
            void action.run((signal) => authenticate(client, protocol, signal), login)
          }}
        >
          <fieldset disabled={action.busy}>
            <h2>进入工作区</h2>

            <Select
              label="工作区类型"
              value={protocol}
              items={['v1', 'v2'] as const}
              labels={{ v1: '小表推荐 · v1', v2: '课程批处理 · v2' }}
              onChange={set}
            />
            <label htmlFor="token">管理令牌</label>
            <div className="password">
              <input
                type={visible ? 'text' : 'password'}
                id="token"
                required
                autoCapitalize="none"
                spellCheck={false}
                autoComplete="off"
                placeholder="输入管理令牌"
                value={token}
                onChange={(e) => enter(e.target.value)}
              />
              <button
                type="button"
                aria-label={visible ? '隐藏令牌' : '显示令牌'}
                onClick={() => show(!visible)}
              >
                {visible ? <EyeOff size={18} /> : <Eye size={18} />}
              </button>
            </div>
            <Failure error={action.error} />
            <button type="submit" className="primary">
              {action.busy ? '正在验证…' : '进入工作区'}
              {action.busy ? <LoaderCircle className="spin" size={17} /> : <ArrowRight size={17} />}
            </button>
          </fieldset>
          <div className="info">
            <ShieldCheck size={16} />
            令牌仅存于页面内存，刷新后需重新登录
          </div>
        </form>
      </div>
      <span className="entry-footer">
        ReadyRec <span>·</span> Make recommendations simple.
      </span>
    </main>
  )
}

function Console({ session, logout }: { session: Session; logout: () => void }) {
  const ask = useConfirmation()
  const [current, replace] = useState(session)
  const { client, protocol, workspace } = current
  const { run, busy, error } = useAction()
  const [samples, observe] = useState<Observation[]>([])
  const refresh = useCallback(() => {
    const start = performance.now()
    void run(
      (signal) => authenticate(client, protocol, signal),
      (next) => {
        const point = sample(performance.now() - start)
        observe((prev) => [...prev.slice(-59), point])
        replace(next)
      },
    )
  }, [run, client, protocol])
  const [discovery, set] = useState<Discovery>({ models: [], sources: [], sinks: [] })
  const { run: discover, error: discoveryError } = useAction()
  const query = useCallback(
    () =>
      void discover(async (signal) => {
        const parts = await Promise.allSettled([
          client.sources(signal),
          client.request('/v1/models', v1.listModels, { signal }),
          client.request('/v1/sinks', v1.listSinks, { signal }),
        ])
        if (!signal.aborted)
          set({
            sources: parts[0].status === 'fulfilled' ? parts[0].value : [],
            models: parts[1].status === 'fulfilled' ? parts[1].value : [],
            sinks: parts[2].status === 'fulfilled' ? parts[2].value : [],
          })
        const failure = parts.find((p) => p.status === 'rejected')
        if (failure?.status === 'rejected') throw failure.reason
      }),
    [discover, client],
  )
  useEffect(() => query(), [query, workspace.live.generation])
  const extras = { samples, discovery }
  return (
    <div className="console">
      <header className="bar">
        <button
          className="quiet leave"
          aria-label="退出"
          onClick={async () => {
            if (
              await ask({
                title: '退出工作区？',
                message: '退出后未提交的草稿将丢失，重新登录需要管理令牌。',
                label: '确认退出',
              })
            )
              logout()
          }}
        >
          <ArrowLeft className="wide" size={16} />
          <LogOut className="compact" size={17} />
          <span className="wide">退出工作区</span>
        </button>
        <Brand />
        <div className="tools">
          <span className="workspace">
            {protocol === 'v1'
              ? '小表推荐'
              : 'spark' in workspace && workspace.spark
                ? 'Spark 批处理'
                : '课程批处理'}
          </span>
          <button
            className="quiet icon"
            aria-label="刷新"
            title="刷新工作区"
            disabled={busy}
            onClick={() => {
              refresh()
              query()
            }}
          >
            <RefreshCw size={16} className={busy ? 'spin' : ''} />
          </button>
          <Theme />
        </div>
      </header>
      <main className="layout">
        <Failure error={error} />
        <Failure error={discoveryError} />
        {current.protocol === 'v1' ? (
          <Task client={client} workspace={current.workspace} refresh={refresh} {...extras} />
        ) : current.workspace.spark ? (
          <Spark
            profile={current.workspace.spark}
            client={client}
            workspace={current.workspace}
            refresh={refresh}
            {...extras}
          />
        ) : (
          <Batch client={client} workspace={current.workspace} refresh={refresh} {...extras} />
        )}
      </main>
    </div>
  )
}

/** 鉴权失败时销毁已加载的页面和会话，地址仅保留任务编号。 */
export function App() {
  const [session, set] = useState<Session>()
  return session ? (
    <ConfirmProvider>
      <Console session={session} logout={() => set(undefined)} />
    </ConfirmProvider>
  ) : (
    <Login login={set} expired={() => set(undefined)} />
  )
}
