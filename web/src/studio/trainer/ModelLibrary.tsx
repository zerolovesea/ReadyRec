import { Choice } from '../../shared/Choice'
import { useState } from 'react'
import { Check, GripVertical, Search } from 'lucide-react'
import { Button, Modal } from '../ui'
import { algorithm, catalog, multiRoute, neural, taskNames, routeKeys } from './catalog'
import { architecture, isTorch } from './torch'
import { supported } from '../spark/model'

type Entry = (typeof catalog)[number]
const stages: Record<string, string> = {
  retrieval: '推荐 · 召回',
  fusion: '推荐 · 多路融合',
  ranking: '推荐 · 精排',
  multi: '推荐 · 多任务与多场景',
  joint: '推荐 · 端到端',
  ...Object.fromEntries(Object.entries(taskNames).filter(([key]) => key !== 'recommendation')),
}
function stage(model: Entry) {
  if (model.task !== 'recommendation') return model.task
  if (model.key === 'hybrid') return 'fusion'
  if (model.key === 'torch_joint') return 'joint'
  if (isTorch(model.key)) {
    const spec = architecture(model.key)
    if (spec.scene || spec.secondary) return 'multi'
    return spec.retrieval ? 'retrieval' : 'ranking'
  }
  return routeKeys.includes(model.key) ? 'retrieval' : 'ranking'
}
export const modelGroups = Object.entries(stages).map(([key, title]) => ({
  key,
  title,
  items: catalog.filter((model) => stage(model) === key),
}))
export const modelStage = (key: string) => stages[stage(algorithm(key))]
export function environments(key: string) {
  if (isTorch(key)) return ['gpu']
  if (neural(key)) return ['spark']
  return supported.some((a) => a === key) ? ['cpu', 'spark'] : ['cpu']
}
const environmentName = (key: string) =>
  isTorch(key)
    ? 'Spark + PyTorch GPU'
    : neural(key)
      ? 'Spark CPU · Scala'
      : environments(key).includes('spark')
        ? '本机 / Spark'
        : '本机 CPU'

type Props = {
  current: string
  rule: (key: string) => string
  choose: (key: string) => void
  busy: boolean
  dialog?: boolean
  branch?: string
  scope?: typeof modelGroups
}
export function ModelLibrary({ current, rule, choose, busy, dialog = false, branch, scope }: Props) {
  const [query, search] = useState('')
  const [filter, select] = useState('')
  const [compatible, filterByInput] = useState(false)
  const [explain, explainModel] = useState('')
  const term = query.trim().toLowerCase()
  const activeStage = stage(algorithm(current))
  const sections = scope ?? modelGroups
  const reasons = new Map(
    sections.flatMap((group) => group.items.map(({ key }) => [key, rule(key)] as const)),
  )
  const available = [...reasons.values()].filter((reason) => !reason).length
  const groups = sections
    .filter((g) => (branch ? g.key === 'retrieval' : !filter || g.key === filter))
    .map((g) => ({
      ...g,
      items: g.items.filter((a) => {
        if (compatible && reasons.get(a.key)) return false
        const words = [
          a.name,
          a.key,
          taskNames[a.task],
          g.title,
          environmentName(a.key),
          isTorch(a.key) ? '深度学习' : '',
        ]
        return words.join(' ').toLowerCase().includes(term)
      }),
    }))
    .filter((g) => g.items.length)
    .sort((left, right) => {
      if (dialog) return Number(right.key === activeStage) - Number(left.key === activeStage)
      if (scope) return 0
      // Keep families in a stable order while editing. Put groups that
      // cannot use the current feature version below usable ones.
      const usable = (group: typeof left) => group.items.some((a) => !reasons.get(a.key))
      return Number(usable(right)) - Number(usable(left))
    })
  return (
    <>
      <div className="fit-model-filter">
        <div className="fit-search">
          <Search size={15} />
          <input
            type="search"
            placeholder="搜索模型"
            aria-label={dialog ? '搜索节点模型' : '搜索模型'}
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </div>
        {!branch && (
          <Choice
            aria-label={dialog ? '节点任务与环节' : '筛选任务与环节'}
            value={filter}
            onValueChange={select}
          >
            <option value="">{scope ? '全部可选模型' : '全部任务与环节'}</option>
            {sections.map((g) => (
              <option value={g.key} key={g.key}>
                {g.title}
              </option>
            ))}
          </Choice>
        )}
        {!scope && !branch && (
          <button
            type="button"
            className="fit-available"
            aria-label="只看适配当前特征的模型"
            aria-pressed={compatible}
            onClick={() => filterByInput(!compatible)}
          >
            <span>{compatible && <Check size={12} />}</span>
            只看适配模型
            <small>{available}</small>
          </button>
        )}
      </div>
      <div className={dialog ? 'fit-pick-list' : 'fit-library-results'}>
        {!groups.length && (
          <div className="stack pad">
            <small>没有匹配的模型</small>
            <Button
              onClick={() => {
                select('')
                search('')
                filterByInput(false)
              }}
            >
              清除筛选
            </Button>
          </div>
        )}
        {groups.map((group) => (
          <section key={group.key} className="fit-group" aria-label={group.title}>
            <strong>
              {group.title}
              <small>{group.items.length}</small>
            </strong>
            {group.items.map((a) => {
              const why = reasons.get(a.key)
              const selected = current === a.key
              const env = scope && !isTorch(a.key) ? 'Spark CPU' : environmentName(a.key)
              const replacesRoutes = !scope && multiRoute(current) && !multiRoute(a.key)
              const detail = replacesRoutes
                ? isTorch(a.key) && a.task === 'recommendation' && !architecture(a.key).retrieval
                  ? '改用内置热门与内容候选，替换现有分支。' + a.detail
                  : '替换现有多路方案。' + a.detail
                : a.detail
              return (
                <button
                  type="button"
                  key={a.key}
                  className={'fit-choice ' + (selected ? 'on' : '')}
                  title={why || env + ' · ' + detail}
                  aria-label={a.name}
                  aria-description={why || env + ' · ' + detail}
                  aria-pressed={selected}
                  aria-disabled={!!why || busy}
                  disabled={busy || (dialog && !!why)}
                  onClick={() => {
                    explainModel(why && explain !== a.key ? a.key : '')
                    if (!why) choose(a.key)
                  }}
                  draggable={!dialog && !why && !busy}
                  onDragStart={(e) => {
                    e.dataTransfer.setData('application/readyrec-algorithm', a.key)
                    e.dataTransfer.effectAllowed = 'copy'
                  }}
                >
                  {!dialog && <GripVertical className="fit-drag" size={14} />}
                  <a.icon size={16} />
                  {dialog ? (
                    <>
                      <span className="fit-pick-text">
                        <b>{a.name}</b>
                        <small>{why || detail}</small>
                      </span>
                      <small className="fit-pick-engine">{env}</small>
                      {selected && <Check size={14} />}
                    </>
                  ) : (
                    <>
                      <span>
                        {a.name}
                        {why && explain === a.key && <small className="fit-incompatible">{why}</small>}
                      </span>
                      {(isTorch(a.key) || neural(a.key)) && (
                        <small className="fit-model-badge">{isTorch(a.key) ? 'GPU' : 'Spark'}</small>
                      )}
                    </>
                  )}
                </button>
              )
            })}
          </section>
        ))}
      </div>
    </>
  )
}

export function NodePicker({
  branch,
  current,
  rule,
  choose,
  busy,
  whole,
  orchestrate,
  close,
}: Props & {
  whole: () => void
  orchestrate?: () => void
  close: () => void
}) {
  return (
    <Modal title={branch ? '替换召回分支' : '选择节点模型'} close={close} wide>
      <div className="fit-picker">
        <div className="row">
          <b>
            {modelStage(current)} · {algorithm(current).name}
          </b>
          <span className="spacer" />
          {branch && <Button onClick={whole}>改选完整模型</Button>}
          {orchestrate && (
            <Button primary onClick={orchestrate}>
              转入混合编排
            </Button>
          )}
        </div>
        <small>
          {orchestrate
            ? '转入混合编排可保留排序模型和召回路径，为每个分支单独选择模型与训练资源。'
            : branch
              ? '仅替换当前分支。多路融合接受热门、内容和 ItemCF 三种召回。'
              : '选择模型后自动匹配运行环境和参数。更换模型将按所选方案更新画布，保留特征版本与资源配置。'}
        </small>
        <ModelLibrary
          key={branch || 'all'}
          dialog
          current={current}
          rule={rule}
          choose={choose}
          busy={busy}
          branch={branch}
        />
      </div>
    </Modal>
  )
}
