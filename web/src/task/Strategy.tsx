import { ArrowRight } from 'lucide-react'
import type { V1, Workspace } from '../api/client'
import * as guard from '../api/check-v1'
import { Grid, JsonEditor, NumberInput, Select } from '../shared/ui'
import { Ranking } from './Ranking'
import type { Rules } from './reducer'

type Strategy = V1['Strategy']
type Recall = Strategy['recall'][number]
function key(item: Recall) {
  return typeof item === 'string' ? item : 'feature:' + item.feature
}
const names = {
  title: '标题相近',
  category: '同栏目',
  transition_count: '经常接着看',
  next_item_v1: '单步模型 · CPU',
}
function options(dataset: V1['Dataset'], workspace: Workspace) {
  const output = dataset.spec.outputs
  const catalog = output?.catalog
  const mapping = catalog && 'mapping' in catalog ? catalog.mapping : undefined
  const caps = workspace.capabilities ?? []
  const content: Recall[] = []
  const behavior: Recall[] = []
  if (mapping?.title) content.push('title')
  if (mapping?.category_id) content.push('category')
  for (const feat of mapping?.features ?? []) {
    if (['tags', 'category', 'vector'].includes(feat.kind)) content.push({ feature: feat.key })
  }
  if (output?.events && caps.includes('transition_count')) behavior.push('transition_count')
  if (
    output?.events &&
    caps.includes('next_item_v1') &&
    workspace.training_devices.includes('cpu') &&
    workspace.model_catalog?.length
  )
    behavior.push('next_item_v1')
  const tag = mapping?.features?.find((f) => f.kind === 'tags')?.key
  const useInterest = !!(output?.subjects && tag)
  const defaults: Strategy = {
    recall: useInterest ? [{ feature: tag }] : [...behavior.slice(0, 1), ...content].slice(0, 3),
    merge: 'priority',
    max_per_group: null,
    interest_feature: useInterest ? tag : undefined,
  }
  return { options: [...behavior, ...content], defaults, mapping, tag }
}

/** 保留场景配置的显式顺序。只有服务器确认的数据集可以发起构建。 */
export function StrategyForm({
  dataset,
  workspace,
  rules,
  onChange,
  build,
  busy,
}: {
  dataset: V1['Dataset']
  workspace: Workspace
  rules?: Rules
  onChange: (value: Rules) => void
  build: (value: Rules) => void
  busy: boolean
}) {
  const { options: choices, defaults, mapping, tag } = options(dataset, workspace)
  const { strategy, scenes } = rules ?? { strategy: defaults }
  const change = (patch: Partial<Strategy>) => onChange({ strategy: { ...strategy, ...patch }, scenes })
  const named = workspace.capabilities?.includes('named_scenes')
  const detail: Strategy = {
    recall: choices.filter((c) => typeof c === 'object' || c === 'title' || c === 'category').slice(0, 3),
    merge: 'round_robin',
    max_per_group: null,
  }
  return (
    <fieldset disabled={busy}>
      <h2>按什么依据推荐？</h2>
      <p>按勾选顺序召回候选，最多三路。默认只使用规则，不启动模型训练。</p>
      <div className="routes">
        {choices.map((c) => {
          const selected = strategy.recall.findIndex((value) => key(value) === key(c))
          return (
            <label className="choice" key={key(c)}>
              <input
                type="checkbox"
                checked={selected >= 0}
                disabled={selected < 0 && strategy.recall.length >= 3}
                onChange={(event) => {
                  const recall = event.target.checked
                    ? [...strategy.recall, c]
                    : strategy.recall.filter((v) => key(v) !== key(c))
                  change({
                    recall,
                    next_model: recall.includes('next_item_v1') ? strategy.next_model : undefined,
                  })
                }}
              />
              {typeof c === 'string'
                ? names[c]
                : (mapping?.features?.find((f) => f.key === c.feature)?.column ?? c.feature)}
              {selected >= 0 && <small>第 {selected + 1} 路</small>}
            </label>
          )
        })}
      </div>
      {!choices.length && (
        <p className="warning">
          请先增加标题、栏目、标签或向量。若复用已有目录，可在高级策略中指定可用匹配列。
        </p>
      )}
      {tag && workspace.capabilities?.includes('subject_match') && (
        <label className="check">
          <input
            type="checkbox"
            checked={!!strategy.interest_feature}
            onChange={(e) => change({ interest_feature: e.target.checked ? tag : undefined })}
          />
          开放兴趣匹配 · {tag}
        </label>
      )}
      {dataset.spec.outputs?.subjects && !tag && (
        <p className="warning">按人生成名单需要目录标签，请返回上一步添加。</p>
      )}
      <div className="fields">
        <Select
          label="合并顺序"
          items={['priority', 'round_robin'] as const}
          value={strategy.merge}
          labels={{ priority: '按优先级补齐', round_robin: '轮流取一条' }}
          onChange={(merge) => change({ merge })}
        />
        <NumberInput
          label="每组最多条数（0 不限制）"
          min={0}
          value={strategy.max_per_group ?? 0}
          onChange={(v) => change({ max_per_group: v || null })}
        />
      </div>
      <Ranking
        features={mapping?.features ?? []}
        rules={strategy.rank ?? []}
        update={(rank) => change({ rank })}
      />
      <JsonEditor
        label="高级策略 · 分数权重和模型参数"
        value={strategy}
        check={guard.Strategy}
        onChange={(strategy) => onChange({ strategy, scenes })}
      />
      {named && (
        <>
          <label className="check">
            <input
              type="checkbox"
              checked={!!scenes}
              onChange={(e) => onChange({ strategy, scenes: e.target.checked ? { detail } : undefined })}
            />
            增加独立场景策略
          </label>
          {scenes && (
            <JsonEditor
              label="编辑场景 · 与默认场景一起发布"
              value={scenes}
              check={guard.Scenes}
              onChange={(scenes) => onChange({ strategy, scenes })}
            />
          )}
        </>
      )}
      <div className="actions">
        <button
          className="primary"
          disabled={
            !strategy.recall.length ||
            strategy.recall.every((c) => c === 'transition_count' || c === 'next_item_v1')
          }
          onClick={() => build({ strategy, scenes })}
        >
          生成推荐 <ArrowRight size={16} />
        </button>
      </div>
    </fieldset>
  )
}

/** 预演与完整物化显示各自的核对范围，避免混淆。 */
export function DataReport({ dataset }: { dataset: V1['Dataset'] }) {
  const r = dataset.report
  if (!r) return null
  return (
    <details open={dataset.mode !== 'materialize'}>
      <summary>
        {dataset.mode === 'materialize' ? '已保存数据' : dataset.mode === 'profile' ? '源表结构' : '配方预演'}{' '}
        · {r.exact ? '完整核对' : '抽样或元数据'}
      </summary>
      <code>{dataset.dataset_id}</code>
      {r.subjects !== undefined && (
        <p>
          人员 {r.subjects} · 空兴趣 {r.empty_subjects ?? '未提供'} · 去重 {r.duplicates_removed ?? '未提供'}
        </p>
      )}
      {r.inputs?.length ? (
        <Grid
          labels={['来源', '行数', '字节', '结构变化']}
          rows={r.inputs.map((i) => [
            i.name,
            i.rows_read,
            i.bytes_read,
            i.changed === undefined ? '未比较' : i.changed ? '有' : '无',
          ])}
        />
      ) : null}
      {r.columns.length > 0 && (
        <Grid
          labels={['来源', '字段', '类型', '空值', '不同值', '依据']}
          rows={r.columns.map((c) => [
            c.input,
            c.column,
            c.logical_type,
            c.missing,
            c.distinct_count,
            c.evidence,
          ])}
        />
      )}
      {r.joins.length > 0 && (
        <Grid
          labels={['步骤', '左表', '匹配', '未匹配', '多值', '孤立', '直接展开', '归集后']}
          rows={r.joins.map((j) => [
            j.name,
            j.left_rows,
            j.matched_rows,
            j.left_rows - j.matched_rows,
            j.multi_rows,
            j.orphan_rows,
            j.expanded_rows,
            j.output_rows,
          ])}
        />
      )}
      {r.tag_stats?.length ? (
        <Grid
          labels={['标签', '有值', '空', '待核对']}
          rows={r.tag_stats.map((t) => [t.key, t.rows_with_tags, t.empty_rows, t.review_rows])}
        />
      ) : null}
    </details>
  )
}
