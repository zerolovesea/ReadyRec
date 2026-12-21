import { ChevronRight, Database, Server } from 'lucide-react'
import { Choice } from '../../shared/Choice'
import { Button, Field } from '../ui'
import type { PreparationGoal } from './preparation'
import type { FeatureSummary, Recipe, Preview, Snapshot } from './types'
import { isWindow } from './featureRecipe'

export function SplitSummary({ summary }: { summary?: FeatureSummary }) {
  const groups = [
    ['训练', summary?.counts.train ?? 0],
    ['验证', summary?.counts.valid ?? 0],
    ['测试', summary?.counts.test ?? 0],
  ] as const
  return (
    <div className="fx-counts" aria-label="实际样本切分">
      <div aria-hidden="true">
        {groups.map(([name, n]) => (
          <i key={name} style={{ width: summary?.rows ? (100 * n) / summary.rows + '%' : '0%' }} />
        ))}
      </div>
      <div>
        {groups.map(([name, n]) => (
          <span key={name}>
            {name}
            <b>{summary ? n.toLocaleString() : '—'}</b>
          </span>
        ))}
      </div>
    </div>
  )
}

type SampleProps = {
  goal?: PreparationGoal
  recipe: Recipe
  snap: Snapshot
  source: Preview
  data?: FeatureSummary
  update: (patch: Partial<Recipe>) => void
  select: (tab: number) => void
}

export function SampleSettings({ goal, recipe, snap, source, data, update, select }: SampleProps) {
  const hive = snap.tables.length > 0 && snap.tables.every((t) => t.source === 'hive')
  const train = recipe.train_percent ?? 80
  const valid = recipe.valid_percent ?? 10
  const columns = source.columns
  const columnOptions = columns.map((c) => (
    <option key={c} disabled={c === recipe.label}>
      {c}
    </option>
  ))
  const windows = recipe.nodes.some((n) => isWindow(n.op))
  const required = [
    !recipe.user && '主体编号',
    !recipe.item && '物品编号',
    !recipe.time && '事件时间',
  ].filter(Boolean)
  const helper =
    recipe.label_kind === 'none'
      ? '无标签可用于聚类、异常检测或特征筛选，也可用已训练的分类或回归模型预测。'
      : recipe.label_kind === 'regression'
        ? '以数值标签为预测目标，保留原始数值。'
        : required.length
          ? '分类可继续。推荐还需要' + required.join('、') + '。'
          : '已指定推荐所需的主体、物品和事件时间。'

  return (
    <>
      <h2>标签与样本</h2>
      {goal && (
        <small className="fx-helper">
          <b>{goal.title}</b> · {goal.fields}
        </small>
      )}
      <div className="fx-origin">
        <span>
          {hive ? <Server size={15} /> : <Database size={15} />} {hive ? 'Hive · ' : ''}
          {snap.base}
        </span>
        <Button onClick={() => select(3)}>
          {source.total.toLocaleString()} 行 · {columns.length} 列 <ChevronRight />
        </Button>
      </div>
      <Field label="目标类型">
        <Choice
          value={recipe.label_kind}
          onValueChange={(choice) => {
            const kind = choice as Recipe['label_kind']
            update({
              label_kind: kind,
              label: kind === 'none' ? '' : recipe.label,
              ...(kind === 'none' ? { label_ready: '', label_window_hours: 0 } : {}),
            })
            select(kind !== 'none' && !recipe.label ? 3 : 2)
          }}
        >
          <option value="binary">二元标签 · 推荐或分类</option>
          <option value="regression">连续值 · 回归</option>
          <option value="none">无标签 · 聚类或筛选</option>
        </Choice>
      </Field>
      <small className="fx-helper">{helper}</small>
      {recipe.label_kind !== 'none' && (
        <Field label="标签字段">
          <Choice
            value={recipe.label}
            onValueChange={(choice) => {
              update({ label: choice })
              select(2)
            }}
          >
            <option value="">选择数值列</option>
            <optgroup label="数值列">
              {source.stats
                .filter((s) => s.numeric)
                .map((s) => (
                  <option key={s.name}>{s.name}</option>
                ))}
            </optgroup>
            <optgroup label="其他列 · 需确认标签为数值">
              {columns
                .filter((c) => !source.stats.some((s) => s.name === c && s.numeric))
                .map((c) => (
                  <option key={c}>{c}</option>
                ))}
            </optgroup>
          </Choice>
        </Field>
      )}
      {recipe.label_kind === 'binary' &&
        data &&
        (data.positive === 0 || data.positive === data.counts.train) && (
          <small className="ds-error">
            训练样本只有{data.positive ? '正例' : '负例'}。请核对标签和阈值。
          </small>
        )}
      {recipe.label_kind === 'binary' && (
        <Field
          label="正例阈值（含）"
          hint={
            data
              ? '训练正例 ' + data.positive.toLocaleString() + ' / ' + data.counts.train.toLocaleString()
              : undefined
          }
        >
          <input
            type="number"
            step="any"
            value={recipe.threshold}
            onChange={(e) => update({ threshold: +e.target.value })}
          />
        </Field>
      )}
      <h3>样本字段</h3>
      {windows && (!recipe.user || !recipe.time) && (
        <small className="ds-error">窗口算子需要主体编号和事件时间。</small>
      )}
      {(
        [
          ['user', '主体编号'],
          ['item', '物品编号'],
          ['group', '物品分组'],
          ['time', '事件时间'],
          ['available', '可知时间'],
          ['weight', '样本权重'],
        ] as const
      ).map(([field, name]) => (
        <Field key={field} label={name}>
          <Choice
            value={recipe[field]}
            disabled={field === 'available' && !recipe.time}
            onValueChange={(choice) =>
              update({
                [field]: choice,
                ...(field === 'time' && !choice
                  ? { available: '', label_ready: '', label_window_hours: 0, as_of: '' }
                  : {}),
              })
            }
          >
            <option value="">
              {field === 'available' ? '与事件时间相同' : field === 'weight' ? '统一权重 1' : '不指定'}
            </option>
            {columns.map((c) => (
              <option
                key={c}
                disabled={
                  c === recipe.label ||
                  (field === 'user' && c === recipe.item) ||
                  (field === 'item' && c === recipe.user)
                }
              >
                {c}
              </option>
            ))}
          </Choice>
        </Field>
      ))}
      {recipe.time && (
        <details
          className="ds-maturity"
          open={!!(recipe.label_ready || recipe.label_window_hours || recipe.as_of)}
        >
          <summary>截止水位与标签成熟度</summary>
          <div className="stack">
            {recipe.label_kind !== 'none' && (
              <>
                <Field label="标签完整时间" hint="记录来源首次确认标签完整的时间。空值不参与训练或评估。">
                  <Choice
                    value={recipe.label_ready ?? ''}
                    onValueChange={(choice) => {
                      update({ label_ready: choice })
                      select(2)
                    }}
                  >
                    <option value="">不指定完整时间列</option>
                    {columnOptions}
                  </Choice>
                </Field>
                <Field label="最短成熟窗口（小时）" hint="从事件时间起算，已有正反馈也需等待。">
                  <input
                    type="number"
                    min={0}
                    max={87600}
                    step={1}
                    value={recipe.label_window_hours ?? 0}
                    onChange={(e) => {
                      update({ label_window_hours: +e.target.value })
                      select(2)
                    }}
                  />
                </Field>
              </>
            )}
            <Field label="截止水位" hint="填写带时区的时间或 Unix 时间戳。仅保留此前的事件，最迟在此刻成熟。">
              <input
                placeholder="2026-01-01T00:00:00Z"
                value={recipe.as_of ?? ''}
                onChange={(e) => {
                  update({ as_of: e.target.value })
                  select(2)
                }}
              />
            </Field>
            <Button onClick={() => select(2)}>查看各分区排除原因</Button>
          </div>
        </details>
      )}
      <h3>样本切分</h3>
      <SplitSummary summary={data} />
      <div className="ds-form-grid">
        <Field label="训练占比 (%)">
          <input
            type="number"
            min="1"
            max="98"
            value={train}
            onChange={(e) => {
              update({ train_percent: +e.target.value, valid_percent: valid })
              select(2)
            }}
          />
        </Field>
        <Field label="验证占比 (%)">
          <input
            type="number"
            min="1"
            max="98"
            value={valid}
            onChange={(e) => {
              update({ train_percent: train, valid_percent: +e.target.value })
              select(2)
            }}
          />
        </Field>
      </div>
      {train + valid < 100 && train > 0 && valid > 0 && (
        <small>
          测试占 {100 - train - valid}%。
          {recipe.time ? '同一时刻的事件进入同一分区。' : '按快照顺序切分。'}
        </small>
      )}
      {snap.tables.some((t) => t.source === 'movielens') && <small>模拟评分标签不能解释为点击率。</small>}
      <Button onClick={() => select(2)}>核对样本分布</Button>
    </>
  )
}
