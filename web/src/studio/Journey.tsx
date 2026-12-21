import { useId, useLayoutEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { RecycleBin } from './ProjectSwitcher'
import { databaseEngines } from './data/engines'
import {
  Check,
  ChevronRight,
  Database,
  FileSpreadsheet,
  Workflow,
  Blocks,
  Box,
  Rocket,
  Cloud,
  Clapperboard,
  HardDrive,
} from 'lucide-react'
import { ActionLabel, Indicator } from './Motion'
import { MarkGroup, markFor } from './SourceMark'
import { gsap } from 'gsap'
import { ScrollTrigger } from 'gsap/ScrollTrigger'
import { Button, Field, useResource, type StudioProps } from './ui'
import { request, type Project } from './request'
export { Overview } from './Workflow'

gsap.registerPlugin(ScrollTrigger)
export type Cap = { spark: boolean; spark_graph: boolean; movies: boolean; gpu: boolean }

const sources = [
  ['upload', '本地文件', 'CSV、Excel、TSV 或 TXT', FileSpreadsheet],
  ['mysql', '连接数据库', 'MySQL、PostgreSQL、ClickHouse、DuckDB、Flink', Database],
  ['connect', '云端与数仓', '云托管、Hive、BigQuery 与对象存储', Cloud],
] as const
const connectors: Record<string, [string, string, string][]> = {
  mysql: databaseEngines.map(([key, name]) => [key, name, '连接 ' + name]),
  connect: [
    ['hive', 'Hive', '选择 Hive 表'],
    ['warehouse', 'BigQuery', '连接 BigQuery'],
    ['cloud', '云托管', '选择云数据库'],
    ['object', '对象存储', '选择对象存储'],
  ],
}
const guide = [
  ['data', '接入数据并确认关联', '导入表，核对字段。多张表可按键连接。', Database],
  ['features', '处理特征', '定义标签、算子顺序与样本切分，保存特征版本。', Workflow],
  ['models', '配置训练', '选模型和计算资源，点击结构节点编辑参数。', Blocks],
  ['versions', '评估与审批', '对比实验与样本，批准合适的版本。', Box],
  ['deploy', '部署与推理', '选择在线查询或离线交付，预检后审批发布。', Rocket],
] as const

export function Picker({
  done,
  restore,
  cancel,
}: {
  done: (p: Project, choice: string) => void
  restore?: (p: Project) => void
  cancel?: () => void
}) {
  const [binOpen, showBin] = useState(false)
  const caps = useResource<Cap>(request, '/v3/capabilities')
  const [choice, choose] = useState('upload'),
    [preferred, prefer] = useState<Record<string, string>>({}),
    [name, setName] = useState(''),
    [error, setError] = useState(''),
    [busy, setBusy] = useState(false)
  const methods = connectors[choice]
  const method = methods?.find(([key]) => preferred[choice] === key) ?? methods?.[0]
  async function create(empty: boolean) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const p = await request<Project>('/v3/projects', {
        name: name.trim() || (choice === 'movies' ? '电影推荐' : '我的建模项目'),
      })
      done(p, empty ? 'home' : (method?.[0] ?? choice))
    } catch (e) {
      setError((e as Error).message)
      setBusy(false)
    }
  }
  return (
    <form
      className="rr-onboard"
      onSubmit={(e: FormEvent) => {
        e.preventDefault()
        void create(false)
      }}
    >
      <div className="rr-onboard-intro">
        <small>建模流程</small>
        <h1>从数据到推理</h1>
        <p>一个项目可以接入多个来源。先选第一份数据，也可以稍后再添加。</p>
        <ol>
          {guide.map(([, title, , Icon], i) => (
            <li key={title} aria-current={i === 0 ? 'step' : undefined}>
              <Icon />
              {title}
            </li>
          ))}
        </ol>
      </div>
      <div className="rr-start-form">
        <Field label="项目名称">
          <input
            maxLength={60}
            value={name}
            placeholder={choice === 'movies' ? '电影推荐' : '我的建模项目'}
            disabled={busy}
            onChange={(e) => setName(e.target.value)}
          />
        </Field>
        <fieldset disabled={busy}>
          <legend>先接入一份数据</legend>
          {sources.map(([id, title, detail, Icon]) => (
            <Button key={id} aria-pressed={choice === id} onClick={() => choose(id)}>
              <Icon />
              <span>
                <b>{title}</b>
                <small>{detail}</small>
              </span>
              {id !== 'upload' && <MarkGroup kind={id} />}
              <span className="rr-picked">{choice === id && <Check />}</span>
            </Button>
          ))}
        </fieldset>
        {method && (
          <div className="rr-methods" key={choice} role="group" aria-label="连接方式">
            <Indicator value={method[0]} />
            {methods.map(([key, title]) => (
              <Button
                key={key}
                aria-pressed={method[0] === key}
                disabled={busy}
                onClick={() => prefer({ ...preferred, [choice]: key })}
              >
                {key === 'cloud' ? <Cloud /> : key === 'object' ? <HardDrive /> : markFor(key)}
                {title}
              </Button>
            ))}
          </div>
        )}
        {caps.data?.movies && (
          <Button
            className="rr-demo"
            aria-pressed={choice === 'movies'}
            disabled={busy}
            onClick={() => choose('movies')}
          >
            <Clapperboard />
            先用 MovieLens 公开样例体验{choice === 'movies' && <Check />}
          </Button>
        )}
        {error && <p role="alert">{error}</p>}
        <div className="row">
          {cancel && (
            <Button onClick={cancel} disabled={busy}>
              取消
            </Button>
          )}
          <Button disabled={busy} onClick={() => create(true)}>
            仅创建项目
          </Button>
          <Button type="submit" primary busy={busy}>
            <ActionLabel>
              {'创建项目，' + (method?.[2] ?? (choice === 'movies' ? '预览样例' : '导入文件'))}
            </ActionLabel>
          </Button>
        </div>
        {restore && (
          <details className="rr-bin-open" onToggle={(event) => showBin(event.currentTarget.open)}>
            <summary>从回收站恢复项目</summary>
            {binOpen && <RecycleBin onRestored={restore} />}
          </details>
        )}
      </div>
    </form>
  )
}
export function Guide({ go }: { go?: StudioProps['go'] }) {
  return (
    <div className="guide">
      {guide.map(([page, title, desc, Icon]) => (
        <button type="button" key={page} disabled={!go} onClick={() => go?.(page)}>
          <Icon />
          <span>
            <b>{title}</b>
            <small>{desc}</small>
          </span>
          {go && <ChevronRight />}
        </button>
      ))}
    </div>
  )
}
// Keep keyboard navigation and native scroll physics. ScrollTrigger drives
// only the progress rule and the section reveals, never the scroll position.
export function Chapters({ labels, children }: { labels: string[]; children: ReactNode[] }) {
  const root = useRef<HTMLDivElement>(null)
  const [index, select] = useState(0)
  const id = useId()
  useLayoutEffect(() => {
    const scroller = root.current!
    const body = scroller.querySelector<HTMLElement>('.rr-chapter-body')!
    const chapters = Array.from(body.children) as HTMLElement[]
    const motion = gsap.matchMedia()
    motion.add(
      '(prefers-reduced-motion: no-preference)',
      () => {
        gsap.fromTo(
          '.rr-chapter-meter i',
          { scaleX: 0 },
          {
            scaleX: 1,
            ease: 'none',
            scrollTrigger: {
              trigger: scroller.firstElementChild,
              scroller,
              start: 'top top',
              end: 'bottom bottom',
              scrub: 0.25,
            },
          },
        )
        chapters.forEach((section) => {
          gsap.from(section, {
            y: 16,
            opacity: 0.35,
            duration: 0.48,
            ease: 'power2.out',
            clearProps: 'transform,opacity',
            scrollTrigger: { trigger: section, scroller, start: 'top 98%', once: true },
          })
        })
      },
      root,
    )
    function update() {
      if (!scroller.clientHeight) return
      const top = scroller.getBoundingClientRect().top + scroller.clientHeight * 0.32
      const atEnd =
        scroller.scrollTop > 0 && scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 3
      select(
        atEnd
          ? chapters.length - 1
          : Math.max(0, chapters.filter((c) => c.getBoundingClientRect().top <= top).length - 1),
      )
    }
    const resize = new ResizeObserver(() => {
      update()
      ScrollTrigger.refresh()
    })
    resize.observe(body)
    resize.observe(scroller)
    scroller.addEventListener('scroll', update, { passive: true })
    update()
    return () => {
      resize.disconnect()
      scroller.removeEventListener('scroll', update)
      motion.revert()
    }
  }, [])
  return (
    <div className="rr-journey" ref={root}>
      <div className="rr-chapters">
        <nav aria-label="页面目录">
          <div className="rr-chapter-meter">
            <i />
          </div>
          {labels.map((name, i) => (
            <button
              key={name}
              aria-current={index === i ? 'step' : undefined}
              onClick={() => {
                const target = root.current?.querySelector('.rr-chapter-body')?.children[i] as HTMLElement
                target?.scrollIntoView({
                  block: 'start',
                  behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth',
                })
                target?.focus({ preventScroll: true })
              }}
              aria-controls={id + i}
            >
              <small>0{i + 1}</small>
              {name}
            </button>
          ))}
        </nav>
        <div className="rr-chapter-body">
          {children.map((section, i) => (
            <section key={labels[i]} tabIndex={-1} id={id + i} aria-label={labels[i]}>
              {section}
            </section>
          ))}
        </div>
      </div>
    </div>
  )
}
