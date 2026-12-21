import { useId, useState } from 'react'
import { ArrowLeft, Check, Folder, Plus, RotateCcw, Trash2 } from 'lucide-react'
import { request, type Project } from './request'
import { Button, IconButton, useResource } from './ui'
import './projects.css'

export function RecycleBin({
  onRestored,
  back,
}: {
  onRestored: (project: Project) => void
  back?: () => void
}) {
  const bin = useResource<{ items: Project[] }>(request, '/v3/projects?deleted=true')
  const [busy, setBusy] = useState('')
  const [error, warn] = useState('')
  async function restore(project: Project) {
    setBusy(project.id)
    warn('')
    try {
      const restored = await request<Project>(
        '/v3/projects/' + encodeURIComponent(project.id) + '/restore',
        {},
      )
      onRestored(restored)
    } catch (e) {
      warn((e as Error).message)
    } finally {
      setBusy('')
    }
  }
  return (
    <div className="rr-bin">
      {back && (
        <Button autoFocus disabled={!!busy} onClick={back}>
          <ArrowLeft size={15} />
          已删除项目
        </Button>
      )}
      {bin.loading && <small>读取中…</small>}
      {bin.error && <Button onClick={bin.refresh}>重试</Button>}
      {(error || bin.error) && <p role="alert">{error || bin.error}</p>}
      {!bin.data?.items.length && bin.data && <small>没有已删除的项目</small>}
      {bin.data?.items.map((p) => (
        <div className="rr-project-row" key={p.id}>
          <div>
            <b>{p.name}</b>
            <small>创建于 {new Date(p.created_at).toLocaleDateString()}</small>
          </div>
          <Button
            disabled={!!busy}
            busy={busy === p.id}
            aria-label={'恢复项目 ' + p.name}
            onClick={() => restore(p)}
          >
            <RotateCcw size={15} />
            恢复
          </Button>
        </div>
      ))}
    </div>
  )
}

type Props = {
  projects: Project[]
  current: Project
  onSwitch: (p: Project) => void
  onCreate: () => void
  onDeleted: (p: Project) => void
  onRestored: (p: Project) => void
}
type View =
  | { page: 'list'; focus?: 'bin' | { deleteId: string } }
  | { page: 'bin' }
  | { page: 'confirm'; project: Project }

export function ProjectSwitcher({ projects, current, onSwitch, onCreate, onDeleted, onRestored }: Props) {
  const [view, setView] = useState<View>({ page: 'list' })
  const promptId = useId()
  const [error, warn] = useState('')
  const [busy, wait] = useState(false)
  async function remove(p: Project) {
    wait(true)
    warn('')
    try {
      await request<Project>('/v3/projects/' + encodeURIComponent(p.id), {}, 'DELETE')
      setView({ page: 'list' })
      onDeleted(p)
    } catch (e) {
      warn((e as Error).message)
    } finally {
      wait(false)
    }
  }
  if (view.page === 'bin')
    return (
      <RecycleBin
        onRestored={(p) => {
          setView({ page: 'list' })
          onRestored(p)
        }}
        back={() => setView({ page: 'list', focus: 'bin' })}
      />
    )
  if (view.page === 'confirm')
    return (
      <div className="rr-project-check" role="group" aria-labelledby={promptId}>
        <b id={promptId}>删除「{view.project.name}」？</b>
        <small>项目将移入回收站，可随时恢复。外部数据不会被删除。</small>
        {error && <p role="alert">{error}</p>}
        <div className="row">
          <Button
            autoFocus
            disabled={busy}
            onClick={() => setView({ page: 'list', focus: { deleteId: view.project.id } })}
          >
            取消
          </Button>
          <Button danger busy={busy} onClick={() => remove(view.project)}>
            <Trash2 size={15} />
            确认删除
          </Button>
        </div>
      </div>
    )
  return (
    <div className="rr-projects">
      {projects.map((p) => (
        <div key={p.id} className="rr-project-row" data-active={current.id === p.id}>
          <Button className="rr-project-name" onClick={() => onSwitch(p)} aria-current={current.id === p.id}>
            <Folder size={16} />
            <span>{p.name}</span>
            {current.id === p.id && <Check size={15} />}
          </Button>
          <IconButton
            label={'删除项目 ' + p.name}
            className="rr-project-delete"
            autoFocus={view.focus !== 'bin' && view.focus?.deleteId === p.id}
            onClick={() => {
              warn('')
              setView({ page: 'confirm', project: p })
            }}
          >
            <Trash2 size={15} />
          </IconButton>
        </div>
      ))}
      <div className="rr-project-actions">
        <Button autoFocus={view.focus === 'bin'} onClick={() => setView({ page: 'bin' })}>
          <Trash2 size={15} />
          回收站
        </Button>
        <Button primary onClick={onCreate}>
          <Plus size={15} />
          新建项目
        </Button>
      </div>
    </div>
  )
}
