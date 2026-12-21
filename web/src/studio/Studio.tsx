import { useState, useEffect, useMemo, useRef, useCallback, lazy, Suspense } from 'react'
import { ProjectSwitcher } from './ProjectSwitcher'
import { databaseEngines } from './data/engines'
import {
  ChevronDown,
  ChevronRight,
  Cpu,
  Gpu,
  History,
  RefreshCw,
  Home,
  Database,
  Workflow,
  Boxes,
  FlaskConical,
  Box,
  Rocket,
  ChartNoAxesCombined,
  Settings,
  Server,
  Search,
  X,
  CircleHelp,
  PanelLeft,
  LogOut,
  PanelLeftClose,
  PanelLeftOpen,
  Cloud,
  FileUp,
  HardDrive,
  Moon,
  Sun,
} from 'lucide-react'
import { Button, IconButton, Modal, ViewHost, useResource, type Page, type StudioProps } from './ui'
import type { Graph } from './spark/model'
import { Indicator } from './Motion'
import { markFor } from './SourceMark'
import { ActivityContext, ActivityPanel, ActivityToggle, useActivity } from './Activity'
import { Chapters, Guide, Picker, Overview, type Cap } from './Journey'
import { session, request, forProject, type Project } from './request'
const Schedules = lazy(() => import('./Schedules'))
const Archive = lazy(() => import('./Archive'))
const Compute = lazy(() => import('./Compute'))
const Data = lazy(() => import('./data').then((m) => ({ default: m.Data })))
const Features = lazy(() => import('./data').then((m) => ({ default: m.Features })))
const Models = lazy(() => import('./trainer').then((m) => ({ default: m.Models })))
const Versions = lazy(() => import('./trainer').then((m) => ({ default: m.Versions })))
const Deploy = lazy(() => import('./delivery').then((m) => ({ default: m.Deploy })))
const Reports = lazy(() => import('./delivery').then((m) => ({ default: m.Reports })))
const Experiments = lazy(() => import('./Experiments'))
const Spark = lazy(() => import('./Spark'))

const sections = {
  home: ['工作台', Home, Overview],
  data: ['数据源', Database, Data],
  features: ['特征工程', Workflow, Features],
  models: ['模型训练', Boxes, Models],
  experiments: ['实验对比', FlaskConical, Experiments],
  versions: ['模型仓库', Box, Versions],
  deploy: ['部署与推理', Rocket, Deploy],
  reports: ['监控报表', ChartNoAxesCombined, Reports],
  spark: ['集群任务', Server, Spark],
  settings: ['计算与设置', Settings, Resources],
} as const
const rail: Page[] = [
  'home',
  'data',
  'features',
  'models',
  'experiments',
  'versions',
  'deploy',
  'reports',
  'settings',
]
const searchLinks: [string, typeof Database, Page, string][] = [
  ['添加数据源', Database, 'data', 'connect'],
  ['导入本地文件', FileUp, 'data', 'upload'],
  ...databaseEngines.map(([key, name]): [string, typeof Database, Page, string] => [
    name,
    Database,
    'data',
    key,
  ]),
  ['云托管数据库', Cloud, 'data', 'cloud'],
  ['经 SSH 连接数据库', Database, 'data', 'ssh'],
  ['BigQuery 云数仓', Cloud, 'data', 'warehouse'],
  ['对象存储', HardDrive, 'data', 'object'],
  ['Hive 数据表', Database, 'data', 'hive'],
  ['Spark 计算资源', Server, 'settings', ''],
  ['多模型编排', Workflow, 'spark', 'graph-cascade'],
  ['CUDA 训练', Gpu, 'spark', 'graph-gpu'],
]
const pages = Object.keys(sections) as Page[]
type Route = { project: string; page: Page; id: string }
function route(): Route {
  const q = new URLSearchParams(location.search),
    page = q.get('page') as Page
  return {
    project: q.get('project') ?? '',
    page: pages.includes(page) ? page : 'home',
    id: q.get('id') || '',
  }
}
function visit(r: Route, replace = false) {
  const q = new URLSearchParams({ project: r.project, page: r.page })
  if (r.id) q.set('id', r.id)
  history[replace ? 'replaceState' : 'pushState'](null, '', '/?' + q.toString())
  localStorage.setItem('rr.last', q.toString())
}
function Resources({ api, go, notice }: StudioProps) {
  const caps = useResource<Cap>(request, '/v3/capabilities', 12000)
  const graph = useResource<Graph>(api, '/spark/graph', 30000)
  const device = graph.data?.torch
  const audit = useResource<{ items: { at: string; action: string; status: number; trace: string }[] }>(
    api,
    '/audit',
  )
  return (
    <Chapters labels={['执行环境', '定时训练', 'GPU 模拟', '操作记录']}>
      <>
        <div className="row rr-home-title">
          <h1>计算与设置</h1>
          <span className="spacer" />
          <Button
            onClick={() => {
              graph.refresh()
              audit.refresh()
              caps.refresh()
            }}
          >
            <RefreshCw /> 刷新
          </Button>
        </div>
        <h2>计算资源</h2>
        <p className="muted">
          训练时选择计算资源。访问内网数据库可以走 SSH 通道，集群任务经已登记的提交服务器运行。
        </p>
        {caps.error && <p role="alert">{caps.error}</p>}
        <ul className="rr-runtime">
          <li>
            <Cpu />
            <div>
              <b>本机 CPU</b>
              <small>数据处理、模型训练与发布</small>
            </div>
            <span data-ready="true">可用</span>
          </li>
          <li>
            <Server />
            <div>
              <b>Spark / YARN</b>
              <small>本机 → SSH 提交服务器 → YARN 集群，执行 Spark 训练、推理和 Hive 交付</small>
            </div>
            <span data-ready={!!caps.data?.spark_graph && !caps.error}>
              {caps.error
                ? '状态未知'
                : caps.loading
                  ? '检查中'
                  : caps.data?.spark_graph
                    ? '已登记'
                    : '未连接'}
            </span>
            <Button onClick={() => go('spark')}>{caps.data?.spark_graph ? '查看任务' : '连接说明'}</Button>
          </li>
          <li>
            <Gpu />
            <div>
              <b>远程 GPU · CUDA</b>
              <small>
                {graph.error ||
                  (graph.loading
                    ? '正在检查运行环境…'
                    : !graph.data?.enabled
                      ? graph.data?.reason || 'Spark 提交端不可用'
                      : device?.enabled
                        ? device.device +
                          ' · PyTorch ' +
                          device.version +
                          ' · 空闲显存 ' +
                          device.free_mb.toLocaleString() +
                          ' / ' +
                          device.memory_mb.toLocaleString() +
                          ' MiB'
                        : device?.reason || '未连接授权 GPU')}
              </small>
              {device?.enabled && device.memory_mb > 0 && !graph.error && (
                <div className="rr-memory" aria-hidden="true">
                  <i
                    style={{
                      width: Math.min(100, Math.max(0, (100 * device.free_mb) / device.memory_mb)) + '%',
                    }}
                  />
                </div>
              )}
            </div>
            <span data-ready={!!device?.enabled && !graph.error}>
              {graph.error ? '状态未知' : graph.loading ? '检查中' : device?.enabled ? '可用' : '未连接'}
            </span>
            <Button onClick={() => go('spark', 'graph-gpu')}>打开模型画布</Button>
          </li>
        </ul>
        <h2>数据与连接</h2>
        <ul className="rr-runtime">
          <li>
            <Database />
            <div>
              <b>数据源</b>
              <small>本地文件、MySQL、PostgreSQL、云数仓及对象存储</small>
            </div>
            <Button onClick={() => go('data', 'library')}>管理数据源</Button>
          </li>
          <li>
            <Database />
            <div>
              <b>Hive 数据源</b>
              <small>查看授权目录、字段、分区与样例</small>
            </div>
            <Button onClick={() => go('data', 'hive')}>浏览目录</Button>
          </li>
          <li>
            <History />
            <div>
              <b>模板回放</b>
              <small>查看原推荐模板和交付记录</small>
            </div>
            <Button onClick={() => go('spark', 'template')}>
              {caps.data?.spark ? '查看模板' : '连接说明'}
            </Button>
          </li>
        </ul>
      </>
      <Schedules api={api} go={go} notice={notice} />
      <Compute api={api} />
      <>
        <h2>项目操作记录</h2>
        <p>仅显示最近 100 条操作，记录时间、接口和返回状态。</p>
        {audit.error && <p role="alert">{audit.error}</p>}
        <table>
          <thead>
            <tr>
              <th>本地时间</th>
              <th>操作</th>
              <th>状态</th>
            </tr>
          </thead>
          <tbody>
            {audit.data?.items.map((a) => (
              <tr key={a.trace}>
                <td>{new Date(a.at).toLocaleString()}</td>
                <td title={a.trace}>{a.action}</td>
                <td>{a.status}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </>
    </Chapters>
  )
}
export function Studio() {
  const [projects, setProjects] = useState<Project[]>(),
    [r, setRoute] = useState(route),
    [failure, fail] = useState(''),
    [modal, open] = useState(''),
    [search, query] = useState(''),
    [message, setMessage] = useState('')
  const [historyOnly, setHistoryOnly] = useState(false)
  const [dark, theme] = useState(() => localStorage.getItem('rr.theme') === 'dark')
  const t = useRef(0)
  const notice = useCallback((m: string) => {
    setMessage(m)
    clearTimeout(t.current)
    t.current = window.setTimeout(() => setMessage(''), 3000)
  }, [])
  const [compact, collapse] = useState(() => localStorage.getItem('rr.nav') === 'compact')
  const remembered = useRef(new Map<string, Route>())

  const project = projects?.find((p) => p.id === r.project)
  const api = useMemo(() => forProject(r.project), [r.project])
  const [host, setHost] = useState<HTMLDivElement | null>(null)
  const [monitor, watch] = useState(false)
  const activity = useActivity(api, !historyOnly && project ? project.id : '', r.page + '/' + r.id)
  const go = useCallback(
    (page: Page, id = '') => {
      const next = { project: r.project, page, id: page === 'spark' && !id ? 'graph' : id }
      visit(next)
      setRoute(next)
      open('')
      watch(false)
    },
    [r.project],
  )
  function onDeleted(removed: Project) {
    const remaining = (projects ?? []).filter((p) => p.id !== removed.id)
    setProjects(remaining)
    for (const key of remembered.current.keys()) {
      if (key.startsWith(removed.id + '/')) remembered.current.delete(key)
    }
    if (removed.id === r.project) {
      const next: Route = { project: remaining[0]?.id ?? '', page: 'home', id: '' }
      visit(next, true)
      setRoute(next)
      if (!remaining.length) document.title = '新建项目 · ReadyRec'
    }
    watch(false)
    open('')
    notice('项目已移至回收站')
  }
  function onRestored(restored: Project) {
    setProjects((prev) => [restored, ...(prev ?? []).filter((p) => p.id !== restored.id)])
    enter(restored)
    notice('已恢复项目')
  }
  function enter(p: Project, choice = '') {
    const next: Route = {
      project: p.id,
      page: choice === 'spark' ? 'spark' : !choice || choice === 'home' ? 'home' : 'data',
      id: choice === 'spark' ? 'graph' : choice === 'home' ? '' : choice,
    }
    setMessage('')
    if (choice) setProjects((prev) => [p, ...(prev ?? [])])
    visit(next)
    watch(false)
    setRoute(next)
    open('')
  }
  useEffect(() => {
    const expired = () => fail('会话已结束，请重新运行本机启动器。')
    const pop = () => {
      open('')
      watch(false)
      setRoute(route())
    }
    const shortcuts = (e: KeyboardEvent) => {
      if (e.isComposing) return
      if (
        (e.ctrlKey || e.metaKey) &&
        e.key.toLowerCase() === 'k' &&
        document.querySelector('.rr-rail') &&
        !document.querySelector('dialog[open]')
      ) {
        e.preventDefault()
        query('')
        open('command')
      }
    }
    window.addEventListener('studio-expired', expired)
    window.addEventListener('popstate', pop)
    window.addEventListener('keydown', shortcuts)
    session()
      .then((session) => {
        setHistoryOnly(!!session.history_only)
        return request<{ items: Project[] }>('/v3/projects')
      })
      .then(({ items }) => {
        if (items.length && !items.some((p) => p.id === route().project)) {
          const q = new URLSearchParams(localStorage.getItem('rr.last') || ''),
            p = items.find((it) => it.id === q.get('project')),
            page = q.get('page') as Page
          const next: Route = {
            project: (p ?? items[0]).id,
            page: p && pages.includes(page) ? page : 'home',
            id: p ? q.get('id') || '' : '',
          }
          visit(next, true)
          setRoute(next)
        }
        setProjects(items)
      })
      .catch((e) => fail(e.message))
    return () => {
      window.removeEventListener('studio-expired', expired)
      window.removeEventListener('popstate', pop)
      window.removeEventListener('keydown', shortcuts)
    }
  }, [])
  useEffect(() => {
    if (!project) return
    document.title = sections[r.page][0] + ' · ' + project.name + ' · ReadyRec'
    remembered.current.set(r.project + '/' + r.page, r)
    if (r.page === 'spark') remembered.current.set(r.project + '/models', r)
  }, [r, project])
  const View = sections[r.page][2]
  const modelPage = r.page === 'spark' ? 'models' : r.page
  const resume = (page: Page) => {
    const last = remembered.current.get(r.project + '/' + page)
    if (page === 'data') return go('data', 'library')
    if (page === 'models' && modelPage === 'models') return
    go(last?.page ?? page, last?.id)
  }
  const matching: [string, typeof Database, Page, string][] = [
    ...searchLinks,
    ...rail.map((k): [string, typeof Database, Page, string] => [
      sections[k][0],
      sections[k][1],
      k,
      k === 'data' ? 'library' : '',
    ]),
  ]
  const results = matching.filter(([title]) => title.toLowerCase().includes(search.trim().toLowerCase()))
  if (failure)
    return (
      <div className="rr signedout">
        <img src="/favicon.svg" alt="ReadyRec" />
        <h1>从本机启动器打开</h1>
        <p>{failure}</p>
        <code>scripts/start-studio.command</code>
      </div>
    )
  if (historyOnly && projects)
    return (
      <Suspense fallback={<div className="loading">正在打开只读副本…</div>}>
        <Archive projects={projects} />
      </Suspense>
    )
  return (
    <ActivityContext.Provider value={activity}>
      <ViewHost.Provider value={host}>
        <div
          className={'rr ' + (dark ? 'night' : '')}
          data-view={project ? r.page : 'create'}
          data-compact={compact}
        >
          <header className="rr-top">
            <div className="rr-brand-area">
              <button
                className="rr-brand"
                type="button"
                aria-label={project ? 'ReadyRec 工作台' : 'ReadyRec'}
                disabled={!project}
                onClick={() => go('home')}
              >
                <svg
                  viewBox="0 0 32 32"
                  aria-hidden="true"
                  className="rr-emblem"
                  fill="currentColor"
                  stroke="none"
                >
                  <path d="M3 9a7 7 0 0 1 7-7h9.4a10.2 10.2 0 0 1 4.1 19.54L30 30h-9.25L8.5 14.2h10.8a2.6 2.6 0 1 0 0-5.2Z" />
                  <circle cx="8" cy="24.8" r="5.2" fill="#FAC908" />
                </svg>
                <span className="rr-name">
                  <img alt="" src={dark ? '/ReadyRec-dark.svg' : '/ReadyRec.svg'} />
                </span>
              </button>
              {project && (
                <IconButton
                  className="rr-collapse"
                  label={compact ? '展开导航' : '收起导航'}
                  onClick={() => {
                    collapse(!compact)
                    localStorage.setItem('rr.nav', compact ? 'full' : 'compact')
                  }}
                >
                  {compact ? <PanelLeftOpen /> : <PanelLeftClose />}
                </IconButton>
              )}
            </div>
            {project && (
              <div className="rr-location">
                <Button
                  aria-expanded={modal === 'project'}
                  className="project-switch"
                  onClick={() => open(modal === 'project' ? '' : 'project')}
                >
                  <span>{project.name}</span>
                  <ChevronDown />
                </Button>
                <ChevronRight aria-hidden="true" />
                <span className="rr-page-label" key={r.page}>
                  {sections[r.page][0]}
                </span>
              </div>
            )}
            <div className="spacer" />
            {project && (
              <ActivityToggle
                open={monitor}
                toggle={() => {
                  open('')
                  watch(!monitor)
                }}
              />
            )}
            {project && (
              <IconButton
                className="rr-find"
                label="搜索工作区 ⌘ K"
                onClick={() => {
                  query('')
                  open('command')
                }}
              >
                <Search />
                <span>搜索</span>
                <kbd>⌘ K</kbd>
              </IconButton>
            )}
            <IconButton
              label={dark ? '浅色模式' : '深色模式'}
              onClick={() => {
                theme(!dark)
                localStorage.setItem('rr.theme', dark ? 'day' : 'dark')
              }}
            >
              {dark ? <Sun /> : <Moon />}
            </IconButton>
            <IconButton label="操作指南" onClick={() => open('guide')}>
              <CircleHelp />
            </IconButton>
            <button className="avatar" aria-label="个人工作区" onClick={() => open('account')}>
              <span aria-hidden>R</span>
            </button>
          </header>
          {project && (
            <nav className="rr-rail" aria-label="项目导航">
              <Indicator value={modelPage} selector='button[aria-current="page"]' />
              {rail.map((page) => {
                const [name, Icon] = sections[page]
                return (
                  <button
                    key={page}
                    data-section={page}
                    aria-label={name}
                    aria-current={page === modelPage ? 'page' : undefined}
                    title={name}
                    onClick={() => resume(page)}
                  >
                    <Icon />
                    <span>{name}</span>
                  </button>
                )
              })}
            </nav>
          )}
          <main className="rr-work" style={project ? undefined : { gridColumn: '1/-1' }}>
            {message && (
              <div className="rr-notice" role="status">
                <span>{message}</span>
                <IconButton label="关闭通知" onClick={() => setMessage('')}>
                  <X />
                </IconButton>
              </div>
            )}
            {project && monitor && <ActivityPanel go={go} close={() => watch(false)} />}
            {project && modelPage === 'models' && (
              <nav className="rr-model-path" aria-label="训练方式">
                <Indicator value={r.page} />
                <Button
                  aria-pressed={r.page === 'models'}
                  onClick={() =>
                    go(
                      'models',
                      r.id.startsWith('graph-feature-') ? r.id.slice(14) : r.page === 'models' ? r.id : '',
                    )
                  }
                >
                  模型开发
                </Button>
                <Button
                  aria-pressed={r.page === 'spark'}
                  onClick={() =>
                    go(
                      'spark',
                      r.id.startsWith('feature_')
                        ? 'graph-feature-' + r.id
                        : (remembered.current.get(r.project + '/spark')?.id ?? 'graph'),
                    )
                  }
                >
                  集群训练与交付
                </Button>
              </nav>
            )}
            <div className="rr-content-slot">
              <div className="rr-pages" ref={setHost} />
              <div className="rr-current">
                {!projects ? (
                  <div className="loading">正在打开工作区…</div>
                ) : !project ? (
                  <div className="first">
                    <Picker done={enter} restore={onRestored} />
                  </div>
                ) : (
                  <Suspense fallback={<div className="loading">加载视图…</div>}>
                    <View
                      key={[r.project, r.page, r.id].join('/')}
                      api={api}
                      projectName={project.name}
                      project={r.project}
                      id={r.id}
                      notice={notice}
                      go={go}
                    />
                  </Suspense>
                )}
              </div>
            </div>
          </main>
          {modal && (
            <Modal
              inline={modal !== 'create'}
              wide={modal === 'create'}
              title={
                (
                  {
                    command: '查找操作',
                    guide: '工作台指南',
                    account: '个人工作区',
                    project: '切换项目',
                    create: '新建项目',
                  } as Record<string, string>
                )[modal]
              }
              close={() => open('')}
            >
              {modal === 'guide' && <Guide go={project ? go : undefined} />}
              {modal === 'create' && <Picker done={enter} cancel={() => open('project')} />}
              {modal === 'project' && project && (
                <ProjectSwitcher
                  projects={projects ?? []}
                  current={project}
                  onSwitch={enter}
                  onCreate={() => open('create')}
                  onDeleted={onDeleted}
                  onRestored={onRestored}
                />
              )}
              {modal === 'command' && (
                <div className="menu-list">
                  <input
                    aria-label="搜索操作"
                    placeholder="搜索操作，如 MySQL、SSH、训练…"
                    value={search}
                    onChange={(e) => query(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' && results.length && !e.nativeEvent.isComposing)
                        go(results[0][2], results[0][3])
                    }}
                  />
                  {results.map(([name, Icon, k, id]) => (
                    <Button key={name} onClick={() => go(k, id)}>
                      {k === 'data' ? (markFor(id) ?? <Icon />) : <Icon />}
                      {name}
                    </Button>
                  ))}
                  {!results.length && <p>没有匹配的操作。</p>}
                </div>
              )}
              {modal === 'account' && (
                <div className="menu-list">
                  <div className="row">
                    <PanelLeft />
                    <strong>本机用户</strong> · 个人工作区
                  </div>
                  {project && (
                    <Button onClick={() => go('settings')}>
                      <Settings />
                      计算与设置
                    </Button>
                  )}
                  <Button
                    onClick={() =>
                      void request('/v3/session', {}, 'DELETE')
                        .then(() => fail('已安全退出工作区。'))
                        .catch((e) => notice(e.message))
                    }
                  >
                    <LogOut />
                    退出工作区
                  </Button>
                </div>
              )}
            </Modal>
          )}
        </div>
      </ViewHost.Provider>
    </ActivityContext.Provider>
  )
}
