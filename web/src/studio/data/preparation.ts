import { intents, modelIntentRoute, readModelIntent } from '../trainer/intents'
import type { StudioProps } from '../ui'

export type PreparationGoal = (typeof intents)[number]

// Keep the goal in the route while forms and requests see only real project IDs.
export function prepareTask<T extends StudioProps>(input: T) {
  const route = readModelIntent(input.id)
  const goal = intents.find((item) => item.key === route?.intent)
  if (!route || !goal) return { ...input, goal: undefined }
  const go: StudioProps['go'] = (page, id) => {
    if (page === 'data' || page === 'features' || page === 'models')
      return input.go(page, modelIntentRoute(goal.key, id))
    input.go(page, id)
  }
  return { ...input, id: route.featureId, go, goal }
}
