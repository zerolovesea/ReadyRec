import { useState } from 'react'
import {
  ChartNoAxesColumn,
  ChartSpline,
  ChevronDown,
  Group,
  ListFilter,
  Network,
  Radar,
  Split,
} from 'lucide-react'
import type { components } from './contracts'
import type { StudioProps } from './ui'
import { intents, modelIntentRoute, type ModelIntent } from './trainer/intents'
import './task-start.css'

const symbols = {
  strategy: ChartNoAxesColumn,
  recommendation: Network,
  classification: Split,
  regression: ChartSpline,
  clustering: Group,
  anomaly: Radar,
  selection: ListFilter,
}

type Props = { flow: components['schemas']['Workflow']; go: StudioProps['go'] }

export function TaskStart({ flow, go }: Props) {
  const [more, expand] = useState(false)
  function start(task: ModelIntent) {
    const { data, features } = flow
    if (features) return go('models', modelIntentRoute(task, features.id))
    if (!data) return go('data', modelIntentRoute(task, 'connect'))
    go(data.unlinked ? 'data' : 'features', modelIntentRoute(task, data.id))
  }
  return (
    <nav className="rr-task-start" aria-label="按目标开始">
      <b>按目标开始</b>
      {intents.map(({ key, title, outcome }) => {
        const Icon = symbols[key]
        if (!more && ['clustering', 'anomaly', 'selection'].includes(key)) return null
        return (
          <button type="button" key={key} aria-description={outcome} onClick={() => start(key)}>
            <Icon aria-hidden />
            {key === 'regression' ? '数值回归' : key === 'recommendation' ? '推荐建模' : title}
          </button>
        )
      })}
      <button type="button" aria-expanded={more} onClick={() => expand(!more)}>
        {more ? '收起' : '更多任务'}
        <ChevronDown aria-hidden />
      </button>
    </nav>
  )
}
