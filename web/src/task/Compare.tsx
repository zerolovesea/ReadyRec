import { useState, useEffect } from 'react'
import { Search } from 'lucide-react'
import type { Client, V1, V2 } from '../api/client'
import * as one from '../api/check-v1'
import * as two from '../api/check-v2'
import { useAction } from '../shared/hooks'
import { Grid, Select, Failure, NumberInput, display } from '../shared/ui'

const reasons: Record<string, string> = {
  TITLE_SIMILAR: '标题相近',
  SAME_CATEGORY: '同栏目',
  SAME_VALUE: '同一属性',
  SHARED_TAGS: '共同标签',
  VECTOR_SIMILAR: '向量相似',
  INTEREST_MATCH: '符合兴趣',
  LEARNED_NEXT: '单步预测',
  OFTEN_NEXT: '经常接着看',
  ITEM_CF: '相似学习记录',
  POPULAR: '热门补位',
  PERSONALIZED: '个性化推荐',
  INACTIVE: '内容已下架',
  BLOCKED: '已停荐',
  GROUP_LIMIT: '达到分组上限',
  EMPTY_INTEREST: '未填写兴趣',
  NO_MATCH: '没有匹配内容',
  POOL_EXHAUSTED: '候选不足',
  NO_ELIGIBLE_ITEMS: '没有符合条件的内容',
  INSUFFICIENT_ELIGIBLE_ITEMS: '符合条件的内容不足',
  SEED_UNAVAILABLE: '查询对象不可用',
}
const entries = {
  seed_item_id: '内容编号',
  subject_id: '人员编号',
  interest_tags: '临时兴趣',
  recent_item_ids: '近期内容',
}
type Entry = keyof typeof entries
type Props = { client: Client; live: V1['Live'] } & (
  | { protocol: 'v1'; build: V1['Build'] }
  | { protocol: 'v2'; build: V2['Build']; standalone?: boolean; maxResults?: number }
)
type Result = {
  id: string
  items: V1['Result']['items'] | V2['List']['items']
  reasons: string[]
  details: string[]
}

/** 每次更改查询条件即销毁上次请求和结果。管理预览不会创建线上决策。 */
export function Compare(props: Props) {
  const { build, client, live } = props
  const reports = props.protocol === 'v1' ? props.build.report?.scene_reports : props.build.coverage
  const scenes = reports?.map((s) => s.scene) ?? []
  const [scene, selectScene] = useState(scenes.includes('default') ? 'default' : (scenes[0] ?? 'default'))
  const keys: Entry[] =
    props.protocol === 'v1'
      ? (props.build.report?.scene_reports.find((s) => s.scene === scene)?.entries ?? [])
      : ['subject_id']
  const [selected, setEntry] = useState<Entry>()
  const entry =
    selected && keys.includes(selected) ? selected : keys.includes('subject_id') ? 'subject_id' : keys[0]
  const [published, setPublished] = useState<{
    scenes: string[]
    entries?: V1['SceneReport'][]
    date?: string
    maxResults?: number
  }>()
  const { run: read, error: readError } = useAction()
  const protocol = props.protocol
  const other =
    !(props.protocol === 'v2' && props.standalone) && live.active_id !== build.build_id
      ? live.active_id
      : null
  useEffect(() => {
    if (!other) return
    const path = '/' + protocol + '/builds/' + encodeURIComponent(other)
    void read(async (signal) => {
      if (protocol === 'v2') {
        const liveBuild = await client.request(path, two.Build, { signal })
        return {
          maxResults: liveBuild.strategy?.top_k,
          scenes: liveBuild.coverage?.map((c) => c.scene) ?? [],
        }
      }
      const liveBuild = await client.request(path, one.Build, { signal })
      const entries = liveBuild.report?.scene_reports ?? []
      return { scenes: entries.map((s) => s.scene), entries, date: liveBuild.observed_at }
    }, setPublished)
  }, [protocol, other, client, read])
  const removed = published?.scenes.filter((s) => !scenes.includes(s)) ?? []
  const comparable = published?.entries
    ? published.entries.some((r) => r.scene === scene && r.entries.includes(entry))
    : published?.scenes.includes(scene)
  const maximum = props.protocol === 'v2' ? props.maxResults : undefined
  const [k, setK] = useState(maximum ?? 3)
  const limit = (id: string) => (id === other ? Math.min(k, published?.maxResults ?? k) : k)
  const [value, set] = useState('')
  const [query, submit] = useState<{ text: string }>()
  const split = entry === 'interest_tags' || entry === 'recent_item_ids'
  const reset = () => {
    clear()
    set('')
  }
  function params(text: string): V1['Query'] {
    const values = text
      .split(/[,，]/)
      .map((v) => v.trim())
      .filter(Boolean)
    const base = { scene, top_k: k }
    switch (entry) {
      case 'subject_id':
        return { ...base, subject_id: text }
      case 'interest_tags':
        return { ...base, interest_tags: values }
      case 'recent_item_ids':
        return { ...base, recent_item_ids: values }
      case 'seed_item_id':
        return { ...base, seed_item_id: text }
    }
  }
  async function preview(id: string, signal: AbortSignal): Promise<Result> {
    if (props.protocol === 'v2') {
      const body: V2['Preview'] = { build_id: id, subject_id: value, scene, top_k: limit(id) }
      const result = await client.request('/v2/previews', two.List, {
        method: 'POST',
        body: JSON.stringify(body),
        signal,
      })
      if (result.build_id !== id) throw new Error('返回版本不匹配，请刷新后重试。')
      return { id, items: result.items, reasons: result.reasons, details: [] }
    }
    const body = { build_id: id, query: params(value) }
    const response = await client.request('/v1/previews', one.previewBuild, {
      method: 'POST',
      body: JSON.stringify(body),
      signal,
    })
    if (response.view === 'tags' || response.result.build_id !== id)
      throw new Error('返回版本不匹配，请刷新后重试。')
    if (response.result.generation !== live.generation) throw new Error('工作区代次已变化，请刷新后再查询。')
    const { items, shortfall_reason } = response.result
    return {
      id,
      items,
      details: response.details,
      reasons: response.reason_codes?.length
        ? response.reason_codes
        : shortfall_reason
          ? [shortfall_reason]
          : [],
    }
  }
  const action = useAction()
  const [results, show] = useState<PromiseSettledResult<Result>[]>([])
  const ids = other && comparable ? [build.build_id, other] : [build.build_id]
  const clear = () => {
    action.cancel()
    show([])
    submit(undefined)
  }
  const samples = props.protocol === 'v1' && entry === 'seed_item_id' ? props.build.report?.sample_ids : []
  return (
    <>
      <h2>核对推荐结果</h2>
      <Failure error={readError} />
      {removed.length > 0 && <p className="warning">发布后将移除场景 {removed.join('、')}</p>}
      {other && published && !comparable && <p>正在使用的版本未开放此场景或查询方式，仅显示待核对结果。</p>}
      <form
        onSubmit={(e) => {
          e.preventDefault()
          const text = value
          show([])
          submit({ text })
          void action.run((signal) => Promise.allSettled(ids.map((id) => preview(id, signal))), show)
        }}
      >
        <div className="fields">
          <Select
            label="场景"
            items={scenes}
            value={scene}
            onChange={(v) => {
              reset()
              selectScene(v)
              setEntry(undefined)
            }}
          />
          <Select
            label="查询方式"
            items={keys}
            value={entry ?? ''}
            labels={entries}
            onChange={(v) => {
              reset()
              setEntry(v)
            }}
          />
          <NumberInput
            label="最多返回"
            max={maximum ?? 20}
            value={k}
            onChange={(v) => {
              clear()
              setK(v)
            }}
          />
        </div>
        <div className="query">
          <input
            value={value}
            aria-label="查询内容"
            placeholder={split ? '输入多项，用逗号分隔' : '输入' + (entries[entry] ?? '查询键')}
            required
            autoComplete="off"
            onChange={(e) => {
              clear()
              set(e.target.value)
            }}
          />
          <button className="primary" disabled={!entry || (action.busy && !!query)}>
            <Search size={16} />
            查结果
          </button>
        </div>
      </form>
      {!!samples?.length && (
        <div className="samples">
          样例编号{' '}
          {samples.map((id) => (
            <button
              key={id}
              onClick={() => {
                clear()
                set(id)
              }}
            >
              {id}
            </button>
          ))}
        </div>
      )}
      {query && (
        <div className="comparisons" aria-live="polite">
          {action.busy && <span>正在查询…</span>}
          <Failure error={action.error} />
          {results.map((r, i) => (
            <section key={ids[i]}>
              <h3>
                {ids[i] === live.active_id ? '正在使用' : '待核对'} · {query.text}
              </h3>
              <small>
                {ids[i]} ·{' '}
                {ids[i] === live.active_id
                  ? published?.date
                    ? '采集于 ' + display(published.date)
                    : '有效至 ' + display(live.valid_until)
                  : props.protocol === 'v1'
                    ? '采集于 ' + display(props.build.observed_at)
                    : scene}
              </small>
              {r.status === 'rejected' ? (
                <Failure error={r.reason} />
              ) : (
                <>
                  {r.value.items.length > 0 && (
                    <Grid
                      labels={['排名', '编号', '理由']}
                      rows={r.value.items.map((item) => [
                        item.rank,
                        <b>{item.item_id}</b>,
                        reasons[item.reason] ?? item.reason,
                      ])}
                    />
                  )}
                  {r.value.items.length < limit(ids[i]) && (
                    <p>
                      {r.value.items.length
                        ? '符合条件的内容只有 ' + r.value.items.length + ' 条'
                        : '没有符合条件的内容'}
                    </p>
                  )}
                  <p>{r.value.reasons.map((code) => reasons[code] ?? code).join(' · ')}</p>
                  {r.value.details.map((line, index) => (
                    <small key={index}>{line}</small>
                  ))}
                </>
              )}
            </section>
          ))}
        </div>
      )}
    </>
  )
}

/** 每个场景的覆盖和训练指标独立核对。 */
export function BuildReport({ build }: { build: V1['Build'] }) {
  const report = build.report
  if (!report) return null
  return (
    <section>
      <h3>完整目录与场景</h3>
      <p>
        上架 {report.active_count} · 覆盖 {report.covered_count} · 空结果{' '}
        {report.active_count
          ? ((1 - report.covered_count / report.active_count) * 100).toFixed(1) + '%'
          : '未提供'}{' '}
        · 计算受限 {report.limited_count} · 有效至 {display(build.valid_until)}
      </p>
      {!!report.subject_count && (
        <p>
          共 {report.subject_count} 人 · 有兴趣 {report.nonempty_subjects ?? '未提供'} · 命中{' '}
          {report.matched_subjects ?? '未提供'}
        </p>
      )}
      {report.changes.length > 0 && (
        <Grid
          labels={['目录变化', '数量', '样例编号']}
          rows={report.changes.map((c) => [
            { added: '新增', removed: '移除', status_changed: '状态变更' }[c.kind],
            c.count,
            c.sample_ids.join('、') || '—',
          ])}
        />
      )}
      <Grid
        labels={['场景', '内容覆盖', '人员命中', '计算受限']}
        rows={report.scene_reports.map((s) => [
          s.scene,
          s.covered_count,
          s.matched_subjects,
          s.limited_count,
        ])}
      />
      {report.scene_reports.map(
        (s) =>
          s.training && (
            <details key={s.scene}>
              <summary>{s.scene} · 行为评估</summary>
              <code>{s.training_digest}</code>
              <p>
                训练对 {s.training.train_pairs} · 验证对 {s.training.valid_pairs} · 测试对{' '}
                {s.training.test_pairs} · 冷启动 {s.training.cold_pairs}
              </p>
              <Grid
                labels={['方法', 'Hit@5', 'MRR@5']}
                rows={['counts', 'torch'].flatMap((k) => {
                  const m = k === 'counts' ? s.training?.counts : s.training?.torch?.metrics
                  return m ? [[k === 'counts' ? '转移计数' : '单步模型', m.hit_rate_at_5, m.mrr_at_5]] : []
                })}
              />
            </details>
          ),
      )}
      {!!report.feature_stats.length && (
        <Grid
          labels={['特征', '有效', '缺失', '截断', '用途']}
          rows={report.feature_stats.map((f) => [f.key, f.valid, f.missing, f.clipped, f.uses.join(' · ')])}
        />
      )}
    </section>
  )
}
