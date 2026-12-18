import { useEffect, useRef } from 'react'
import { useReactFlow, useViewportStore, type FitViewOptions } from '@xyflow/react'

// React Flow fits on mount. Refit only when the available workspace changes,
// never on pan, zoom, moving a node, or editing a parameter.
export function CanvasFrame({ options }: { options: FitViewOptions }) {
  const width = useViewportStore((state) => state.width)
  const height = useViewportStore((state) => state.height)
  const { fitView } = useReactFlow()
  const size = useRef({ width: 0, height: 0 })
  useEffect(() => {
    if (!width || !height) return
    const last = size.current
    if (!last.width) {
      size.current = { width, height }
      return
    }
    if (last.width === width && last.height === height) return
    const timer = window.setTimeout(() => {
      size.current = { width, height }
      void fitView(options)
    }, 90)
    return () => window.clearTimeout(timer)
  }, [width, height, fitView, options])
  return null
}
