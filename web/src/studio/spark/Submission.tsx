import { Choice } from '../../shared/Choice'
import { architecture, isTorch, networkSummary, torchDefaults } from '../trainer/torch'
import { Play, Server } from 'lucide-react'
import { Button, Field, Modal, type StudioProps } from '../ui'
import { algorithm } from '../trainer/catalog'
import {
  isSelection,
  time,
  quantity,
  resourceText,
  usesGPU,
  type Graph,
  type Plan,
  type Resources,
} from './model'
import './graph.css'
import { CascadeFacts } from './CascadeDetails'
export function MovieLensSize({ rows, change }: { rows: number; change: (rows: number) => void }) {
  return (
    <Field label="公开输入规模" hint="10 万行为原始数据。扩展档用于容量验证，请独立解读模型指标。">
      <Choice value={rows} onValueChange={(choice) => change(+choice)}>
        <option value="100000">10 万行 · 原始</option>
        <option value="1000000">100 万行 · 扩展</option>
        <option value="1800000">180 万行 · 压力</option>
      </Choice>
    </Field>
  )
}
export function CapacityFields({
  resources: r,
  featureId,
  hive,
  torch,
  fixed,
  change,
  graph,
  error,
  go,
}: {
  resources: Resources
  featureId?: string
  hive: boolean
  torch?: boolean
  fixed?: boolean
  change: (v: Resources) => void
  graph?: Graph
  error: string
  go: StudioProps['go']
}) {
  return (
    <div id={torch ? 'fit-routes' : undefined} className="stack sg-settings">
      <div className="row">
        <Server size={15} />
        <b>Spark / YARN · client 模式</b>
        <span className="spacer" />
        <small>{graph?.queue || 'default'} 队列</small>
      </div>
      {error || (graph && !graph.enabled) ? (
        <p role="alert">{error || graph?.reason || '请先连接集群提交端。'}</p>
      ) : (
        <small>
          {graph
            ? 'Driver 运行在受信提交端，队列分配执行器。支持授权 Hive 或公开 MovieLens 特征版本。'
            : '正在读取资源授权…'}
        </small>
      )}
      {fixed ? (
        <small>
          全图共用{hive ? ' Hive' : ' MovieLens'} 输入 · {quantity(r.rows)} 行
        </small>
      ) : hive ? (
        <Field
          label="Hive 实际输入"
          hint={
            torch
              ? '仅支持获 GPU 授权的源表，每次最多 10 万行。'
              : '按已保存的特征快照训练，不复制样本或扩容。'
          }
        >
          <input value={quantity(r.rows) + ' 行'} readOnly />
        </Field>
      ) : torch ? (
        <Field label="公开输入规模" hint="PyTorch 使用原始 MovieLens 数据，不扩展样本。">
          <input value={quantity(r.rows) + ' 行'} readOnly />
        </Field>
      ) : (
        <MovieLensSize rows={r.rows} change={(rows) => change({ ...r, rows })} />
      )}
      <div className="fit-pair">
        <Field label="执行器数量">
          <Choice
            value={r.executors}
            onValueChange={(choice) => change({ ...r, executors: +choice as 1 | 2 })}
          >
            <option>1</option>
            <option>2</option>
          </Choice>
        </Field>
        <Field label="每个执行器核数">
          <Choice value={r.cores} onValueChange={(choice) => change({ ...r, cores: +choice as 1 | 2 })}>
            <option>1</option>
            <option>2</option>
          </Choice>
        </Field>
      </div>
      <Field label="每个执行器内存">
        <Choice
          value={r.memory_mb}
          onValueChange={(choice) => change({ ...r, memory_mb: +choice as Resources['memory_mb'] })}
        >
          <option value="1024">1 GiB</option>
          <option value="2048">2 GiB</option>
        </Choice>
      </Field>
      {!fixed && (
        <div className="row">
          <Button onClick={() => go('features', featureId)}>管理特征版本</Button>
          <Button onClick={() => go('data', 'hive')}>浏览 Hive 目录</Button>
        </div>
      )}
    </div>
  )
}
export function PlanFacts({ plan: p }: { plan: Plan }) {
  if (p.cascade) return <CascadeFacts plan={p} />
  const c = p.config,
    m = c.params,
    summary = networkSummary(c, p.columns),
    network = isTorch(c.algorithm) ? architecture(c.algorithm) : undefined
  return (
    <div className="stack sg-facts">
      <div className="row">
        <b>
          {c.name} · {c.version_name}
        </b>
        <small>{algorithm(c.algorithm).name}</small>
      </div>
      <div className="sg-kpis">
        <div>
          <small>输入行数</small>
          <b>{quantity(p.rows)}</b>
        </div>
        <div>
          <small>特征列</small>
          <b>{p.columns?.length ?? 0}</b>
        </div>
        <div>
          <small>执行核数</small>
          <b>{p.cores * p.executors}</b>
        </div>
      </div>
      <dl>
        <dt>数据来源</dt>
        <dd>
          {p.hive
            ? 'Hive 已授权快照 · 实际输入，无扩容'
            : 'MovieLens · ' + (p.rows === 100000 ? '原始输入' : '扩展输入')}
        </dd>
        <dt>特征版本</dt>
        <dd>
          {p.feature_name} · {c.feature_version}
        </dd>
        {p.folds && (
          <>
            <dt>成熟样本</dt>
            <dd>
              训练 {quantity(p.folds.train)} · 验证 {quantity(p.folds.valid)} · 测试 {quantity(p.folds.test)}
            </dd>
          </>
        )}
        <dt>输入列</dt>
        <dd>{p.columns?.join('、') || '—'}</dd>
        <dt>执行步骤</dt>
        <dd>{p.operators?.join(' → ') || '—'}</dd>
        {!!m.routes?.length && (
          <>
            <dt>召回路径</dt>
            <dd>{m.routes.map((k) => algorithm(k).name).join('、')}</dd>
          </>
        )}
        {m.top_k > 0 && (
          <>
            <dt>名单约束</dt>
            <dd>
              Top {m.top_k} · 非空分组每类最多 {m.group_limit} · 候选池 {m.pool}
            </dd>
          </>
        )}
        {p.gpu && m.torch && network && (
          <>
            <dt>训练与推理</dt>
            <dd>
              PyTorch {p.gpu.version} · {p.gpu.device} · {quantity(p.gpu.memory_mb)} MiB
            </dd>
            {summary && (
              <>
                <dt>模型结构</dt>
                <dd>{summary}</dd>
              </>
            )}
            <dt>训练参数</dt>
            <dd>
              {m.torch.optimizer.toUpperCase()} · 批大小 {m.torch.batch_size} ·{' '}
              {m.torch.amp ? '混合精度' : '单精度'} ·{' '}
              {m.torch.patience ? '早停 ' + m.torch.patience + ' 轮' : '关闭早停'}
            </dd>
            {network.recommendation && (
              <>
                <dt>候选来源</dt>
                <dd>
                  {network.retrieval ? '全目录检索' : '热门与内容候选'} · 嵌入 {m.torch.embedding_dim} 维
                </dd>
              </>
            )}
            {!network.regression && (
              <>
                <dt>训练负例</dt>
                <dd>
                  {{ uniform: '均匀采样', popular: '按热度采样', observed: '已观测负例' }[m.torch.sampling]} ·{' '}
                  {m.negative_ratio ? '每个正例最多 ' + m.negative_ratio + ' 个' : '全部保留'}
                </dd>
              </>
            )}
            {network.secondary && (
              <>
                <dt>次目标版本</dt>
                <dd>
                  {m.torch.secondary_version} · 损失权重 {m.torch.secondary_weight} · 融合权重{' '}
                  {m.torch.utility}
                </dd>
              </>
            )}
            {network.scene && (
              <>
                <dt>场景字段</dt>
                <dd>{p.columns[m.torch.scene_index]}</dd>
              </>
            )}
          </>
        )}
        {m.hidden?.length && (!network || network.hidden) && (
          <>
            <dt>隐藏层</dt>
            <dd>
              {network ? 'GELU · ' : 'ReLU · '}
              {m.hidden.join(' → ')}
            </dd>
          </>
        )}
        {m.forest && (
          <>
            <dt>{c.algorithm === 'isolation_forest' ? '孤立森林' : '随机森林'}</dt>
            <dd>
              {m.forest.trees} 棵树 · 最大深度 {m.forest.depth}
              {c.algorithm === 'isolation_forest' && (
                <>
                  {' '}
                  · 每棵最多 {quantity(m.forest.max_samples)} 条 · 预期异常比例{' '}
                  {quantity(m.forest.contamination * 100)}%
                </>
              )}
            </dd>
          </>
        )}
        {isSelection(c.algorithm) && (
          <>
            <dt>独立筛选</dt>
            <dd>
              方差下限 {m.variance}
              {c.algorithm === 'correlation' && <> · 绝对相关系数上限 {m.correlation}</>}
            </dd>
          </>
        )}
        {m.clusters ? (
          <>
            <dt>聚类</dt>
            <dd>
              {m.clusters} 簇 · 最多 {m.epochs} 轮 · 容差 {m.tolerance}
            </dd>
          </>
        ) : (
          m.epochs > 0 && (
            <>
              <dt>优化</dt>
              <dd>
                {m.loss.toUpperCase()} · 最多 {m.epochs} 轮 · 学习率 {m.learning_rate} ·{' '}
                {network ? '权重衰减' : 'L2'} {m.l2}
              </dd>
            </>
          )
        )}
        <dt>default 队列</dt>
        <dd>
          YARN client 模式 · {resourceText(p)} · 最长 {m.timeout} 秒
        </dd>
      </dl>
      <details>
        <summary>核对全部参数与签名</summary>
        <pre>{JSON.stringify(c.params, null, 2)}</pre>
        <small>特征签名 {p.signature}</small>
        <br />
        <small>计划摘要 {p.digest}</small>
        {p.gpu?.secondary_digest && <p>次目标摘要 {p.gpu.secondary_digest}</p>}
        {p.gpu?.code_digest && <p>GPU 代码摘要 {p.gpu.code_digest}</p>}
        {p.gpu?.site_digest && <p>GPU 环境摘要 {p.gpu.site_digest}</p>}
      </details>
    </div>
  )
}
// Compare exactly the expanded scalar settings, including explicit false and
// zero values. The same-model baseline is the most recent submitted plan.
function TorchChanges({ plan, jobs }: { plan: Plan; jobs: Graph['items'] }) {
  const c = plan.config
  if (!isTorch(c.algorithm)) return null
  const previous = jobs
    .filter(({ plan: p }) => !p.cascade && p.config.algorithm === c.algorithm && p.config.name === c.name)
    .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))[0]?.plan
  const baseline = previous ? previous.config.version_name : '算法默认值'
  function expanded({ torch, ...rest }: Plan['config']['params']) {
    return new Map(
      Object.entries({ ...rest, ...torch }).map(([k, v]) => [
        k,
        Array.isArray(v) ? v.join(' → ') : String(v),
      ]),
    )
  }
  const before = expanded(previous?.config.params ?? torchDefaults(c.algorithm))
  const after = expanded(c.params)
  const diff = [...after].filter(([k, v]) => v !== before.get(k))
  return (
    <details>
      <summary>
        与{previous ? '上次提交的 ' : ''}
        {baseline} 对比 · {diff.length} 项参数变化
      </summary>
      {previous && previous.config.feature_version !== c.feature_version && (
        <small>输入版本已更换，上次使用 {previous.feature_name}。</small>
      )}
      {diff.length ? (
        <div className="sg-table" role="region" aria-label="训练参数变化" tabIndex={0}>
          <table>
            <thead>
              <tr>
                <th>参数</th>
                <th>{baseline}</th>
                <th>{c.version_name}</th>
              </tr>
            </thead>
            <tbody>
              {diff.map(([key, value]) => (
                <tr key={key}>
                  <td>{key}</td>
                  <td>{before.get(key) || '—'}</td>
                  <td>{value || '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <small>所有训练参数一致。</small>
      )}
    </details>
  )
}
export function ConfirmSpark({
  plan,
  jobs,
  busy,
  error,
  submit,
  close,
}: {
  plan: Plan
  jobs?: Graph['items']
  busy: boolean
  error: string
  submit: () => void
  close: () => void
}) {
  return (
    <Modal
      title="确认 Spark 计划"
      wide={!!plan.cascade}
      close={() => {
        if (!busy) close()
      }}
    >
      <div className="stack">
        <PlanFacts plan={plan} />
        {plan.gpu && <TorchChanges plan={plan} jobs={jobs ?? []} />}
        <p>
          {plan.cascade
            ? '确认后按节点提交训练。' +
              (usesGPU(plan) ? 'PyTorch 节点会向授权 GPU 发送特征投影，推理时还会发送上游候选。' : '') +
              '全部训练完成后审批整图版本，推理、发布和落表需单独操作。'
            : isSelection(plan.config.algorithm)
              ? '仅在训练分区拟合，完成后查看保留列与未保留列。不会修改已有特征版本或提交推理。'
              : plan.gpu
                ? 'Spark 将特征处理后的数值投影发送到授权 GPU，使用 PyTorch 训练。审批后可提交 GPU 推理，再发布与交付 Hive。'
                : '确认后提交集群训练。训练完成需单独审批，发布和 Hive 写入均需后续确认。'}
        </p>
        <small>计划有效期至 {time(plan.expires)}</small>
        {error && <p role="alert">{error}</p>}
        <div className="row">
          <span className="spacer" />
          <Button onClick={close} disabled={busy}>
            返回修改
          </Button>
          <Button primary busy={busy} onClick={submit}>
            <Play />
            提交训练
          </Button>
        </div>
      </div>
    </Modal>
  )
}
