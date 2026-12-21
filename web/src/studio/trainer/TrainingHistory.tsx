import { FlaskConical, Plus } from 'lucide-react'
import { Button, Modal, useResource, type StudioProps } from '../ui'
import { draftRoute, root, usesGPU, type SparkDraft } from '../spark/model'
import { nextVersion } from './catalog'
import type { Config, Run } from './types'

type Draft = Config & { id: string; created_at: string }
type Props = Pick<StudioProps, 'api' | 'go'> & {
  presetId?: string
  runs: Run[]
  restore: (c: Config) => void
  create: () => void
  close: () => void
}

export function TrainingHistory({ api, go, presetId, runs, restore, create, close }: Props) {
  const drafts = useResource<{ items: Draft[] }>(api, '/model-drafts')
  const sparkDrafts = useResource<{ items: SparkDraft[] }>(api, root + '/drafts')
  return (
    <Modal title="草稿与历史实验" close={close}>
      <div className="pad stack fit-modal">
        <h3>Spark 草稿</h3>
        <p className="muted">恢复特征版本、模型和集群资源。保存会新增草稿，提交前需重新预检。</p>
        {sparkDrafts.loading && <small role="status">读取项目草稿…</small>}
        {sparkDrafts.error && (
          <p role="alert" className="danger">
            {sparkDrafts.error}
            <Button onClick={sparkDrafts.refresh}>重试</Button>
          </p>
        )}
        {sparkDrafts.data && !sparkDrafts.data.items?.length && <p className="muted">还没有 Spark 草稿</p>}
        {sparkDrafts.data?.items?.map((item) => (
          <Button
            className="fit-spark-draft"
            key={item.id}
            disabled={presetId === item.id}
            onClick={() => {
              close()
              go('spark', draftRoute(item.id))
            }}
          >
            <span>
              {item.cascade && '混合编排 · '}
              {item.config.name} · {item.config.version_name}
              <small>
                {usesGPU(item) && 'PyTorch GPU · '}
                {item.hive ? 'Hive' : 'MovieLens'} · {item.feature_name} · {item.rows.toLocaleString('zh-CN')}{' '}
                行
              </small>
            </span>
            <span className="spacer" />
            {presetId === item.id ? '已打开' : new Date(item.created_at).toLocaleString()}
          </Button>
        ))}
        <h3>本机草稿</h3>
        {drafts.error && (
          <p role="alert" className="danger">
            {drafts.error}
            <Button onClick={drafts.refresh}>重试</Button>
          </p>
        )}
        {drafts.loading && <small role="status">读取本机草稿…</small>}
        {drafts.data && !drafts.data.items.length && <p className="muted">没有已保存的草稿</p>}
        {drafts.data?.items.map((item) => (
          <Button key={item.id} onClick={() => restore(item)}>
            {item.name} · {item.version_name}
            <span className="spacer" />
            {new Date(item.created_at).toLocaleString()}
          </Button>
        ))}
        <h3>复制实验</h3>
        {!runs.length && <p className="muted">完成第一次训练后可在这里复用参数。</p>}
        {runs.map((run) => (
          <Button key={run.id} onClick={() => restore({ ...run, version_name: nextVersion(run.name, runs) })}>
            <FlaskConical size={15} />
            {run.name} · {run.version_name}
            <span className="spacer" />
            {run.feature_name}
          </Button>
        ))}
        <Button onClick={create}>
          <Plus size={15} />
          新建配置
        </Button>
      </div>
    </Modal>
  )
}
