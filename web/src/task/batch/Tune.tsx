import { useState } from 'react'
import { Blend, ChevronDown, Flame, Network, Tags, RotateCcw, SlidersHorizontal } from 'lucide-react'
import type { V2 } from '../../api/client'
import {
  algorithms,
  defaults,
  included,
  limits,
  minimum,
  problem,
  type Strategy,
  type Algorithm,
  type Field,
} from './strategy'

const choices = [
  { key: 'hybrid', icon: Blend, info: '协同与内容两路召回' },
  { key: 'item_cf', icon: Network, info: '按共同学习记录推荐' },
  { key: 'content', icon: Tags, info: '匹配兴趣与内容标签' },
  { key: 'popular', icon: Flame, info: '优先推荐热门内容' },
] as const

/** 展示服务端封存值。审批和预览使用同一份策略，隐藏未启用通道。 */
export function StrategySummary({ strategy }: { strategy: Strategy }) {
  const [expanded, setExpanded] = useState(false)
  const advanced: Field[] = ['max_sessions', 'max_items', 'cf_limit', 'content_limit', 'fallback_limit']
  return (
    <div
      className="tune-summary"
      data-algorithm={strategy.algorithm}
      data-top-k={strategy.top_k}
      data-group-limit={strategy.max_per_group}
    >
      <strong>{algorithms[strategy.algorithm]}</strong>
      <span>每人最多 {strategy.top_k} 项</span>
      <span>每类最多 {strategy.max_per_group} 项</span>
      {strategy.algorithm === 'popular' ? (
        <span>热门候选 {strategy.fallback_limit}</span>
      ) : (
        <span>候选池 {strategy.pool_size}</span>
      )}
      {strategy.algorithm !== 'popular' && (
        <>
          <button
            className="quiet"
            aria-expanded={expanded}
            type="button"
            onClick={() => setExpanded(!expanded)}
          >
            {expanded ? '收起参数' : '更多参数'}
            <ChevronDown size={15} />
          </button>
          {expanded && (
            <dl className="strategy-detail">
              {advanced
                .filter((key) => included(strategy, key))
                .map((key) => (
                  <div key={key}>
                    <dt>{limits[key][0]}</dt>
                    <dd>{strategy[key]}</dd>
                  </div>
                ))}
            </dl>
          )}
        </>
      )}
    </div>
  )
}

/** 只编辑算法、配额与历史上限。每次修改通知上层使此前结果失效。 */
export function Tune({
  profile,
  value,
  update,
}: {
  profile: V2['SparkWorkspace']
  value: Strategy
  update: (next: Strategy) => void
}) {
  const [expanded, setExpanded] = useState(false)
  const issue = problem(value)
  const popular = value.algorithm === 'popular'
  function select(algorithm: Algorithm) {
    const base = defaults(profile)
    update({
      ...value,
      algorithm,
      cf_limit: value.cf_limit || base.cf_limit,
      content_limit: value.content_limit || base.content_limit,
    })
  }
  function input(key: Field) {
    const [label, max] = limits[key]
    const min = minimum(value, key)
    const n = value[key]
    return (
      included(value, key) && (
        <label key={key}>
          {label}
          <span className="parameter">
            <input
              type="number"
              aria-label={label}
              aria-invalid={n < min || n > max || !Number.isInteger(n)}
              min={min}
              max={max}
              value={n || ''}
              onChange={(e) => update({ ...value, [key]: e.currentTarget.valueAsNumber || 0 })}
            />
            <small>
              {min}–{max}
            </small>
          </span>
        </label>
      )
    )
  }
  return (
    <div className="tune">
      <div className="title">
        <h2>推荐算法</h2>
        <button className="quiet" type="button" onClick={() => update(defaults(profile))}>
          <RotateCcw size={15} />
          使用默认值
        </button>
      </div>
      <div className="algorithm-grid" role="group" aria-label="推荐算法">
        {choices.map(({ key, icon: Icon, info }) => (
          <button
            key={key}
            aria-label={algorithms[key]}
            aria-pressed={value.algorithm === key}
            type="button"
            onClick={() => select(key)}
          >
            <Icon size={21} strokeWidth={1.75} />
            <strong>{algorithms[key]}</strong>
            <small>{info}</small>
          </button>
        ))}
      </div>
      <div className="fields">
        {input('top_k')}
        {input('max_per_group')}
        {input(popular ? 'fallback_limit' : 'pool_size')}
      </div>
      {popular ? (
        <p className="popular-tip">热门候选已排除学过的内容，按热度排序，同类内容受上限约束。</p>
      ) : (
        <button
          className="quiet tune-more"
          aria-expanded={expanded}
          type="button"
          onClick={() => setExpanded(!expanded)}
        >
          <SlidersHorizontal size={15} />
          {expanded ? '收起高级参数' : included(value, 'max_sessions') ? '调整会话与候选数' : '调整候选数'}
        </button>
      )}
      {expanded && !popular && (
        <div className="fields tune-extra">
          {input('max_sessions')}
          {input('max_items')}
          {input('cf_limit')}
          {input('content_limit')}
          {input('fallback_limit')}
        </div>
      )}
      {issue && (
        <p role="alert" className="warning">
          {issue}
        </p>
      )}
    </div>
  )
}
