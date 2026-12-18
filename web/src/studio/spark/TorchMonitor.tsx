import { Choice } from '../../shared/Choice'
import { lazy, Suspense, useState } from 'react'
import { ChartLine, Table2 } from 'lucide-react'
import { Button, Modal } from '../ui'
import { palette } from '../plotPalette'
import type { PlotLine } from '../MetricPlot'
import { caption, display } from './measures'
import { type Job } from './model'
import '../experiments.css'

const MetricPlot = lazy(() => import('../MetricPlot').then((module) => ({ default: module.MetricPlot })))
type Epoch = Record<string, number>
const groups = [
  ['损失', 'train/loss', 'valid/loss'],
  ['AUC', 'valid/auc', 'valid/secondary/auc'],
  ['RMSE', 'valid/rmse'],
  ['MAE', 'valid/mae'],
  ['准确率', 'valid/accuracy', 'valid/secondary/accuracy'],
  ['F1', 'valid/f1', 'valid/secondary/f1'],
  ['LogLoss', 'valid/logloss', 'valid/secondary/logloss'],
  ['学习率', 'lr'],
  ['梯度范数', 'grad_norm'],
  ['GPU 显存 (MiB)', 'gpu_memory_mb'],
  ['吞吐量 (行/秒)', 'rows_per_second'],
  ['累计耗时 (ms)', 'elapsed_ms'],
]
const known = new Set(groups.flatMap((group) => group.slice(1)))
function charts(epochs: Epoch[], keys: string[]) {
  const extra = keys.filter((key) => !known.has(key)).map((key) => [caption(key), key])
  return [...groups, ...extra].flatMap(([title, ...series]) => {
    const lines = series.flatMap((key, index): PlotLine[] => {
      const rows = epochs.filter((row) => Number.isFinite(row[key]))
      if (!rows.length) return []
      const name = key.startsWith('train/')
        ? '训练'
        : key.startsWith('valid/secondary/')
          ? '次目标验证'
          : key.startsWith('valid/')
            ? '验证'
            : '实测'
      return [
        {
          run: { id: key, name, version_name: '', metrics: { [title]: rows.map((row) => row[key]) } },
          epochs: rows.map((row) => row.epoch),
          color: palette[index],
        },
      ]
    })
    return lines.length ? [{ title, lines }] : []
  })
}

type NodeState = NonNullable<Job['node_runs']>[number]['state']
export function TorchMonitor({ job, nodeState }: { job: Job; nodeState?: NodeState }) {
  const [expanded, expand] = useState('')
  const [all, more] = useState(false)
  const [table, showTable] = useState(false)
  const t = job.torch,
    gpu = job.plan.gpu
  const total = job.plan.config.params.epochs
  const rows = (t?.epochs ?? []).filter(
    (row) => Number.isInteger(row.epoch) && row.epoch > 0 && row.epoch <= total,
  )
  const latest = rows.at(-1)
  const best = rows.find((row) => row.epoch === t?.best_epoch)
  const keys = [...new Set(rows.flatMap((row) => Object.keys(row)))].filter((k) => k !== 'epoch')
  const plots = charts(rows, keys)
  const selected = plots.find((p) => p.title === expanded)
  const epoch = latest?.epoch ?? 0
  const running = (nodeState ?? job.state) === 'training'
  const completed = !!job.model_digest || nodeState === 'trained'
  const count = 3
  const plot = ({ title, lines }: (typeof plots)[number], full = false) => (
    <MetricPlot
      key={title}
      metric={title}
      horizontal="epoch"
      lines={lines}
      highlight=""
      alpha={0}
      expand={full ? undefined : () => expand(title)}
      sync={full ? '' : 'torch-' + job.id}
    />
  )
  return (
    <section className="stack sg-torch" aria-label="PyTorch 训练监控">
      <div className="row">
        <b>PyTorch 训练监控</b>
        <small>
          {t?.device || gpu?.device} · PyTorch {t?.torch_version || gpu?.version}
        </small>
        <span className="spacer" />
        <small role="status">
          Epoch {epoch} / {total}
          {completed && epoch > 0 && epoch < total && ' · 提前结束'}
        </small>
      </div>
      <div
        role="progressbar"
        className="sg-epoch"
        aria-label="已完成训练轮数"
        aria-valuemin={0}
        aria-valuemax={total}
        aria-valuenow={epoch}
      >
        <span style={{ width: (100 * epoch) / total + '%' }} />
      </div>
      {!latest ? (
        <small className="muted">
          {running ? '等待 GPU 返回首轮实测值，训练期间自动刷新。' : '本次任务没有可用的训练轮次记录。'}
        </small>
      ) : (
        <>
          <div className="sg-kpis">
            <div>
              <small>训练损失</small>
              <b>{display('loss', latest['train/loss'])}</b>
            </div>
            <div>
              <small>验证损失</small>
              <b>{display('loss', latest['valid/loss'])}</b>
            </div>
            <div>
              <small>最佳检查点</small>
              <b>{best ? 'Epoch ' + best.epoch : '—'}</b>
              {best && <small>验证损失 {display('loss', best['valid/loss'])}</small>}
            </div>
            <div>
              <small>GPU 显存</small>
              <b>{display('gpu_memory_mb', latest.gpu_memory_mb)}</b>
              <small>{display('rows_per_second', latest.rows_per_second)}</small>
            </div>
          </div>
          <div className="row">
            <div className="fit-toggle" role="group" aria-label="轮次视图">
              <button type="button" aria-pressed={!table} onClick={() => showTable(false)}>
                <ChartLine size={14} /> 曲线
              </button>
              <button type="button" aria-pressed={table} onClick={() => showTable(true)}>
                <Table2 size={14} /> 明细
              </button>
            </div>
            <small>
              {display('elapsed_ms', latest.elapsed_ms)} · 学习率 {display('lr', latest.lr)}
            </small>
            <span className="spacer" />
            {!table && plots.length > count && (
              <Button aria-expanded={all} onClick={() => more(!all)}>
                {all ? '收起曲线' : '全部曲线 · ' + plots.length}
              </Button>
            )}
          </div>
          {job.plan.config.params.loss === 'bpr' && (
            <small>训练损失来自成对排序，验证损失来自已观测样本的对数损失。最佳检查点按验证损失选择。</small>
          )}
          {table ? (
            <div className="sg-table" role="region" tabIndex={0} aria-label="各轮训练明细">
              <table>
                <thead>
                  <tr>
                    <th>Epoch</th>
                    {keys.map((k) => (
                      <th key={k} title={k}>
                        {caption(k)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => (
                    <tr key={row.epoch}>
                      <td>
                        {row.epoch}
                        {row === best && ' · 最佳'}
                      </td>
                      {keys.map((k) => (
                        <td key={k} title={String(row[k] ?? '')}>
                          {display(k, row[k])}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <Suspense fallback={<small>正在加载训练曲线…</small>}>
              <div className="sg-torch-plots">
                {plots.slice(0, all ? undefined : count).map((p) => plot(p))}
              </div>
              {selected && (
                <Modal wide title={selected.title + ' · 训练轮次'} close={() => expand('')}>
                  {plot(selected, true)}
                </Modal>
              )}
            </Suspense>
          )}
        </>
      )}
    </section>
  )
}

// Keep the selected versions fixed while live epoch records arrive. The metric
// picker is limited to what was actually reported for at least one selection.
export function CompareEpochs({ jobs }: { jobs: Job[] }) {
  const [selected, choose] = useState<string[]>()
  const [measure, select] = useState('valid/loss')
  const [focus, highlight] = useState('')
  const [open, show] = useState(false)
  const runs = jobs.flatMap(({ id, plan, node_runs, torch }) => {
    const feature = plan.feature_name
    if (!plan.cascade)
      return torch?.epochs?.length
        ? [
            {
              id,
              feature,
              name: plan.config.name,
              version_name: plan.config.version_name,
              epochs: torch.epochs,
            },
          ]
        : []
    return plan.cascade.nodes.flatMap((n) => {
      const epochs = node_runs?.find((r) => r.id === n.id)?.torch?.epochs
      if (!epochs?.length) return []
      return [
        {
          id: id + ':' + n.id,
          feature,
          name: plan.config.name + ' · ' + plan.config.version_name + ' / ' + n.id + ' · ' + n.config.name,
          version_name: n.config.version_name,
          epochs,
        },
      ]
    })
  })
  if (runs.length < 2) return null
  const ids =
    selected?.filter((id) => runs.some((job) => job.id === id)) ?? runs.slice(0, 3).map((job) => job.id)
  // The palette is indexed by the selection, not by the entire history:
  // e.g. versions 1 and 10 can be displayed side by side.
  const colors = new Map(ids.map((id, index) => [id, palette[index]]))
  const active = runs.filter((job) => colors.has(job.id))
  const keys = [...new Set(active.flatMap((job) => job.epochs.flatMap((row) => Object.keys(row))))].filter(
    (k) => k !== 'epoch',
  )
  const key = keys.includes(measure) ? measure : keys[0]
  const lines = active.flatMap((job): PlotLine[] => {
    const rows = job.epochs.filter((row) => Number.isFinite(row[key]))
    const { name, version_name } = job
    if (!rows.length) return []
    return [
      {
        run: { id: job.id, name, version_name, metrics: { [key]: rows.map((row) => row[key]) } },
        epochs: rows.map((row) => row.epoch),
        color: colors.get(job.id)!,
      },
    ]
  })
  return (
    <details className="sg-trace-compare" open={open} onToggle={(e) => show(e.currentTarget.open)}>
      <summary>对比 PyTorch 训练曲线 · {runs.length} 个版本</summary>
      {open && (
        <div className="stack">
          <div className="row sg-controls">
            <Choice aria-label="训练曲线指标" value={key || ''} onValueChange={select}>
              {keys.map((k) => (
                <option key={k} value={k}>
                  {caption(k)}
                </option>
              ))}
            </Choice>
            <small>已选 {active.length} / 6 · 仅比较上报过此指标的版本</small>
          </div>
          <div role="group" aria-label="选择训练曲线版本" className="sg-trace-list">
            {runs.map((job) => {
              const checked = colors.has(job.id)
              return (
                <label
                  key={job.id}
                  className="row"
                  onMouseEnter={() => highlight(job.id)}
                  onMouseLeave={() => highlight('')}
                  onFocus={() => highlight(job.id)}
                  onBlur={() => highlight('')}
                >
                  <input
                    type="checkbox"
                    checked={checked}
                    disabled={!checked && ids.length >= 6}
                    onChange={() => choose(checked ? ids.filter((id) => id !== job.id) : [...ids, job.id])}
                  />
                  <i aria-hidden className="sg-swatch" style={{ background: colors.get(job.id) }} />
                  {job.name} · {job.version_name}
                  <small>{job.feature}</small>
                </label>
              )
            })}
          </div>
          {lines.length ? (
            <Suspense fallback={<small>正在加载训练曲线…</small>}>
              <MetricPlot
                metric={key}
                lines={lines}
                horizontal="epoch"
                sync=""
                alpha={0}
                highlight={lines.some((line) => line.run.id === focus) ? focus : ''}
              />
            </Suspense>
          ) : (
            <small>请选择要对比的模型版本。</small>
          )}
        </div>
      )}
    </details>
  )
}
