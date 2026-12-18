import { useEffect, useRef, useState } from 'react'
import type { API } from '../ui'
import type { Flow, Recipe } from './types'

export type Draft = { base_revision: number; flow?: Flow; recipe?: Recipe }

// Only definitions reach the draft endpoint. Previews, input records and
// panel geometry are deliberately excluded from these revision comparisons.
export function useAutosave(api: API, draft: Draft | undefined, value: Flow | Recipe, enabled: boolean) {
  const [message, set] = useState(draft?.base_revision ? '草稿已恢复' : '')
  const revision = useRef(draft?.base_revision ?? 0)
  const saved = useRef(value)
  const lastRequested = useRef(value)
  const queue = useRef(Promise.resolve())
  // Switching pages during the debounce interval should not drop the last
  // field edit. The queued write still uses this snapshot's revision.
  const pending = useRef<(() => void) | undefined>(undefined)
  useEffect(() => () => pending.current?.(), [])
  const recipe = 'nodes' in value
  const endpoint = '/flows/' + (recipe ? 'features-' : 'data-') + value.snapshot_id + '/draft'
  useEffect(() => {
    if (!enabled || !draft) return
    let current = true
    const persist = () => {
      queue.current = queue.current.then(async () => {
        if (saved.current === value) {
          if (current) set('草稿已保存')
          return
        }
        try {
          const response = await api<Draft>(
            endpoint,
            {
              base_revision: revision.current,
              ...(recipe ? { recipe: value } : { flow: value }),
            },
            'PATCH',
          )
          revision.current = response.base_revision
          saved.current = value
          if (current) set('草稿已保存')
        } catch (e) {
          if (current) set((e as Error).message)
        }
      })
    }
    if (lastRequested.current === value) return
    lastRequested.current = value
    set('正在保存…')
    const flush = () => {
      clearTimeout(t)
      pending.current = undefined
      persist()
    }
    pending.current = flush
    const t = setTimeout(flush, 200)
    return () => {
      current = false
      clearTimeout(t)
    }
  }, [api, value, enabled, draft, recipe, endpoint])
  return message
}

export function useHistoryKeys(jump: (n: number) => void, at: number, total: number) {
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.isComposing || !(e.metaKey || e.ctrlKey) || e.key.toLowerCase() !== 'z') return
      if (
        document.querySelector('dialog[open]') ||
        (e.target instanceof Element && e.target.closest('input,select,textarea,[contenteditable]'))
      )
        return
      const n = at + (e.shiftKey ? 1 : -1)
      if (n >= 0 && n < total) {
        e.preventDefault()
        jump(n)
      }
    }
    document.addEventListener('keydown', key)
    return () => document.removeEventListener('keydown', key)
  }, [jump, at, total])
}
