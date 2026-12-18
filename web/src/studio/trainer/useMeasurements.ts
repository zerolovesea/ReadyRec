import { useState } from 'react'
import type { Node, NodeChange } from '@xyflow/react'

// The trainer derives fresh nodes on every configuration or resource change.
// React Flow drops handle bounds when a controlled node loses its measured
// dimensions. Preserve measurements in memory, outside the saved draft.
export function useMeasurements() {
  const [measured, set] = useState<Record<string, Node['measured']>>({})
  function measure(changes: Iterable<NodeChange>) {
    const updates: typeof measured = {}
    for (const change of changes)
      if (change.type === 'dimensions' && change.dimensions) updates[change.id] = change.dimensions
    if (Object.keys(updates).length) set((old) => ({ ...old, ...updates }))
  }
  return { measured, measure }
}
