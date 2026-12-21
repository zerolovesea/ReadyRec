import { ArrowRight, FlaskConical } from 'lucide-react'
import { Button, Panel, useResource } from '../ui'
import type { FeatureVersion } from '../data/types'
import { SparkHistory } from '../spark/History'
import { matchesDraft } from '../spark/model'
import { requirements } from './catalog'
import { intents, modelIntentRoute, readModelIntent } from './intents'
import { ModelEditor, type ModelProps } from './ModelEditor'
import type { Run } from './types'
export { Versions } from './Versions'

export function Models(props: ModelProps) {
  const versions = useResource<{ items: FeatureVersion[] }>(props.api, '/feature-versions')
  const runs = useResource<{ items: Run[] }>(props.api, '/runs')
  const error = versions.error || runs.error
  if (error)
    return (
      <Panel>
        <div className="stack pad">
          <p className="danger">{error}</p>
          <Button
            onClick={() => {
              versions.refresh()
              runs.refresh()
            }}
          >
            重新加载
          </Button>
        </div>
      </Panel>
    )
  if (!versions.data || !runs.data)
    return (
      <Panel>
        <div className="pad muted">正在读取模型与特征版本…</div>
      </Panel>
    )
  const items = versions.data.items
  const routeGoal = readModelIntent(props.id)
  const goal = intents.find((item) => item.key === routeGoal?.intent)
  const copy = !props.cluster && props.id ? runs.data.items.find((r) => r.id === props.id) : undefined
  const requested =
    props.preset?.config.feature_version || copy?.feature_version || (routeGoal?.featureId ?? props.id)
  const matching =
    goal &&
    items.filter(
      (v) => !requirements(goal.start, v) && !(goal.start === 'rank_lr' && v.hive && !v.columns?.length),
    )
  const chosen = requested ? items.find((v) => v.id === requested) : matching?.[0]
  if (goal && !matching?.some((v) => v.id === chosen?.id)) {
    return (
      <Panel>
        <div className="fit-empty stack">
          <FlaskConical size={24} />
          <h2>
            {goal.title} · {goal.outcome}
          </h2>
          <p>{goal.fields}</p>
          {chosen && (
            <p className="muted">
              {chosen.name} · {requirements(goal.start, chosen) || '需要数值特征列'}
            </p>
          )}
          {matching?.map((v) => (
            <Button key={v.id} onClick={() => props.go('models', modelIntentRoute(goal.key, v.id))}>
              使用 {v.name}
            </Button>
          ))}
          <Button primary onClick={() => props.go('features', modelIntentRoute(goal.key, chosen?.id))}>
            {chosen ? '调整标签与特征' : '准备特征'} <ArrowRight size={15} />
          </Button>
        </div>
      </Panel>
    )
  }
  if (!items.length || (requested && !items.some((v) => v.id === requested)))
    return (
      <Panel>
        <div className="fit-empty stack">
          {props.cluster && (
            <div className="row">
              <SparkHistory api={props.api} go={props.go} offerSnapshot />
              <Button onClick={() => props.go('spark', 'legacy')}>模板回放</Button>
            </div>
          )}
          <FlaskConical size={24} />
          <h2>{requested ? '找不到所选特征版本' : '选择第一份训练特征'}</h2>
          <p className="muted">
            {props.cluster
              ? '接入授权 Hive 表或公开 MovieLens 三表，在特征工程保存标签、特征和切分后即可配置 Spark 训练。'
              : '先创建标签和特征版本，训练会锁定该版本的输入与切分。'}
          </p>
          {!!items.length && requested && (
            <Button onClick={() => (props.cluster ? props.go('spark', 'graph') : props.go('models'))}>
              改选已有特征
            </Button>
          )}
          {props.cluster && (
            <div className="row">
              <Button onClick={() => props.go('data', 'hive')}>浏览 Hive 目录</Button>
              <Button onClick={() => props.go('data', 'movies')}>接入 MovieLens 100K</Button>
            </div>
          )}
          <Button primary onClick={() => props.go('features')}>
            打开特征工程
            <ArrowRight size={15} />
          </Button>
        </div>
      </Panel>
    )
  const saved = props.preset
  const original = chosen
  if (
    saved &&
    'created_at' in saved &&
    (!original ||
      !matchesDraft(saved, saved, original) ||
      !original.snapshot_id ||
      original.recipe?.snapshot_id !== original.snapshot_id)
  )
    return (
      <Panel>
        <div className="fit-empty stack">
          <p role="alert">草稿与当前特征快照不匹配，请重新选择输入。</p>
          <Button onClick={() => props.go('spark', 'graph')}>返回集群训练与交付</Button>
        </div>
      </Panel>
    )
  return (
    <ModelEditor
      key={props.project + props.id}
      {...props}
      cluster={props.cluster || !!(goal && original?.hive)}
      versions={items}
      runs={runs.data.items}
      initial={
        original ??
        (props.cluster ? (items.find((v) => v.hive) ?? items.find((v) => v.recommendation)) : undefined) ??
        items[0]
      }
    />
  )
}
