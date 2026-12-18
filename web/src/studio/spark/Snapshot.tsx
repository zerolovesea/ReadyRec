import { Choice } from '../../shared/Choice'
import { useRef, useState, type FormEvent } from 'react'
import { Cpu, Database, LockKeyhole, Play } from 'lucide-react'
import { Button, Field, Modal, type StudioProps } from '../ui'
import type { components } from './contracts'
import { quantity, root, route, stateText, type Graph, type Job } from './model'
import './snapshot.css'

type Snapshot = components['schemas']['TrainingSnapshot']
type Training = components['schemas']['SnapshotTraining']

export const jobStateText = (job: Job) =>
  job.plan.snapshot && job.state === 'trained' ? '训练完成' : stateText(job.plan.config.algorithm, job.state)

function date(value: string) {
  return value?.replace(/^(\d{4})(\d{2})(\d{2})$/, '$1-$2-$3') || '—'
}

function complete(source: Snapshot) {
  const { train, valid, test } = source.folds || {}
  return !!(
    source.id &&
    source.digest &&
    source.feature_date &&
    source.label_date &&
    source.columns?.length &&
    [train, valid, test, source.positive, source.negative].every((n) => Number.isSafeInteger(n) && n > 0) &&
    train + valid + test === source.positive + source.negative
  )
}

export function SnapshotFacts({ source }: { source: Snapshot }) {
  const { train, valid, test } = source.folds || {}
  const total = train + valid + test
  const ratio = (n: number) => (total > 0 ? Math.round((1000 * n) / total) / 10 + '%' : '—')
  return (
    <section className="sg-snapshot-facts stack" aria-label="快照信息">
      <div className="row">
        <Database size={15} />
        <b>{source.name}</b>
        <span className="spacer" />
        <small>{quantity(source.positive + source.negative)} 个主体</small>
      </div>
      <div className="sg-snapshot-counts">
        <div>
          <small>特征快照日</small>
          <b>{date(source.feature_date)}</b>
        </div>
        <div>
          <small>标签日</small>
          <b>{date(source.label_date)}</b>
        </div>
        <div>
          <small>正样本</small>
          <b>{quantity(source.positive)}</b>
        </div>
        <div>
          <small>负样本</small>
          <b>{quantity(source.negative)}</b>
        </div>
      </div>
      <div className="sg-snapshot-split">
        <b>单时点 · 按主体随机切分</b>
        <div
          aria-hidden="true"
          style={{ gridTemplateColumns: [train, valid, test].map((n) => (n || 0) + 'fr').join(' ') }}
        >
          <i />
          <i />
          <i />
        </div>
        <div className="row">
          <span>
            训练 {ratio(train)} · {quantity(train)}
          </span>
          <span>
            验证 {ratio(valid)} · {quantity(valid)}
          </span>
          <span>
            测试 {ratio(test)} · {quantity(test)}
          </span>
        </div>
      </div>
      <details>
        <summary>数值特征与来源 · {source.columns?.length ?? 0} 列</summary>
        <div className="stack">
          <div className="row">
            {source.columns?.map((name, i) => (
              <code key={i}>{name}</code>
            ))}
          </div>
          <small>YARN · {source.app || '—'}</small>
          <small>快照摘要 · {source.digest}</small>
        </div>
      </details>
    </section>
  )
}

type SnapshotProps = Pick<StudioProps, 'api' | 'go'> & {
  source: Snapshot
  graph?: Graph
  error: string
  back: () => void
  done: () => void
}

export function SnapshotTraining({ source, graph, error, api, go, back, done }: SnapshotProps) {
  const [selected, select] = useState(source)
  const [issue, fail] = useState('')
  const [busy, wait] = useState(false)
  const sending = useRef(false)
  const snapshots = graph?.snapshots ?? []
  const current = snapshots.find((s) => s.id === selected.id)
  const blocked =
    error ||
    (!graph?.enabled && (graph?.reason || '未连接 Spark 提交端。')) ||
    (graph?.torch && !graph.torch.enabled && (graph.torch.reason || '授权 GPU 暂不可用。')) ||
    (!current || current.digest !== selected.digest ? '快照已变更，请返回任务记录重新选择。' : '') ||
    (!complete(selected) && '快照信息不完整，请核对样本数量、日期和特征。')

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (sending.current || blocked || !e.currentTarget.reportValidity()) return
    const fields = new FormData(e.currentTarget)
    const body: Training = {
      digest: selected.digest,
      version_name: String(fields.get('version_name') ?? '').trim(),
      epochs: Number(fields.get('epochs')),
      batch_size: Number(fields.get('batch_size')),
      learning_rate: Number(fields.get('learning_rate')),
    }
    if (!body.version_name) return fail('请填写版本名。')
    if (['.', '..'].includes(body.version_name) || /[/\\]/.test(body.version_name))
      return fail('版本名不能为单独的点号或包含路径分隔符。')
    if (!(body.learning_rate > 0)) return fail('学习率必须大于 0。')
    sending.current = true
    wait(true)
    fail('')
    try {
      const job = await api<Job>(root + '/snapshots/' + encodeURIComponent(selected.id) + '/train', body)
      if (
        !job.id ||
        job.plan?.snapshot?.id !== selected.id ||
        job.plan.snapshot.digest !== selected.digest ||
        job.plan.config?.algorithm !== 'torch_mlp' ||
        job.plan.config.version_name !== body.version_name
      )
        throw Error('返回的任务与快照或版本不一致，请返回任务记录核对。')
      done()
      go('spark', route(job.id))
    } catch (err) {
      fail((err as Error).message)
    } finally {
      sending.current = false
      wait(false)
    }
  }

  return (
    <Modal
      wide
      title="集群快照训练"
      close={() => {
        if (!sending.current) back()
      }}
    >
      <form className="stack sg-dialog sg-snapshot" onSubmit={submit}>
        <div className="sg-snapshot-grid">
          <div className="stack">
            {snapshots.length > 1 && (
              <Field label="已登记快照">
                <Choice
                  disabled={busy}
                  value={selected.id}
                  onValueChange={(choice) => {
                    const next = snapshots.find((s) => s.id === choice)
                    if (next) {
                      select(next)
                      fail('')
                    }
                  }}
                >
                  {!current && <option value={selected.id}>{selected.name} · 已失效</option>}
                  {snapshots.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.name} · {date(s.feature_date)}
                    </option>
                  ))}
                </Choice>
              </Field>
            )}
            <SnapshotFacts source={selected} />
          </div>
          <div className="stack">
            <div className="row">
              <Cpu size={15} />
              <b>PyTorch · MLP 二分类</b>
            </div>
            <small>隐藏层 64 → 32 · AdamW · {graph?.torch?.device || '授权 GPU'}</small>
            <Field label="版本名">
              <input name="version_name" placeholder="例如 mlp-v1" required maxLength={32} disabled={busy} />
            </Field>
            <div className="sg-snapshot-params">
              <Field label="训练轮数">
                <input
                  name="epochs"
                  type="number"
                  min={1}
                  max={100}
                  required
                  defaultValue={10}
                  disabled={busy}
                />
              </Field>
              <Field label="批大小">
                <input
                  name="batch_size"
                  type="number"
                  min={16}
                  max={1024}
                  required
                  defaultValue={128}
                  disabled={busy}
                />
              </Field>
              <Field label="学习率">
                <input
                  name="learning_rate"
                  type="number"
                  step="any"
                  min={0}
                  max={1}
                  required
                  defaultValue="0.001"
                  disabled={busy}
                />
              </Field>
            </div>
          </div>
        </div>
        {(blocked || issue) && <p role="alert">{blocked || issue}</p>}
        <div className="row sg-snapshot-actions">
          <LockKeyhole size={14} />
          <small>仅限训练与评估，页面只展示汇总指标和日志。</small>
          <span className="spacer" />
          <Button onClick={back} disabled={busy}>
            返回记录
          </Button>
          <Button type="submit" primary disabled={!!blocked} busy={busy}>
            {!busy && <Play />}
            {busy ? '正在提交…' : '提交训练'}
          </Button>
        </div>
      </form>
    </Modal>
  )
}
