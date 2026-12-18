import { useEffect, useState, useRef, useCallback } from 'react'
import { RequestError, type V1, type V2, type Client } from '../api/client'
import * as small from '../api/check-v1'
import * as batch from '../api/check-v2'

/** 控制请求独立于重任务。每次操作只接纳最后一次发出的响应。 */
export function useAction() {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const current = useRef<AbortController | undefined>(undefined)
  useEffect(() => () => current.current?.abort(), [])
  const run = useCallback(
    async <T>(request: (signal: AbortSignal) => Promise<T>, done?: (result: T) => void) => {
      current.current?.abort()
      const controller = new AbortController()
      current.current = controller
      setBusy(true)
      setError(undefined)
      try {
        const value = await request(controller.signal)
        if (!controller.signal.aborted) done?.(value)
      } catch (error) {
        if (!controller.signal.aborted) setError(error)
      } finally {
        if (!controller.signal.aborted) setBusy(false)
      }
    },
    [],
  )
  const cancel = useCallback(() => {
    current.current?.abort()
    setBusy(false)
    setError(undefined)
  }, [])
  return { run, busy, error, cancel }
}

/** 只在未提交草稿即将离开当前页面时提醒。 */
export function useDraft(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault()
      event.returnValue = true
    }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty])
}

/** 任务地址只包含协议和服务端返回的非个人任务号。 */
export type Address = { kind: 'datasets' | 'models' | 'builds'; id: string }

/** 刷新后只认领同一协议下已知的任务。 */
export function address(protocol: string): Address | undefined {
  const query = new URLSearchParams(location.search)
  const id = query.get('id')
  const kind = query.get('job')
  if (
    query.get('protocol') === protocol &&
    id &&
    (kind === 'datasets' || kind === 'builds' || (kind === 'models' && protocol === 'v2'))
  )
    return { kind, id }
}

/** 禁止通过 URL 恢复任何预览键、模板或会话数据。 */
export function saveAddress(protocol: string, job?: Address) {
  const query = job ? '?' + new URLSearchParams({ protocol, job: job.kind, id: job.id }) : ''
  history.replaceState(null, '', location.pathname + query)
}

/** 进度和错误是两种协议里都可读取的部分。 */
export type Job = {
  status: V2['Dataset']['status']
  stage?: string
  progress: number
  error?: V1['Error'] | null
}

/** 轮询只在当前任务未结束时运行。离页中止读取不触发服务端取消。 */
export function usePolling(
  client: Client,
  protocol: string,
  job: Address | undefined,
  active: boolean,
  revision: number,
  onDone: (job: Address) => void,
) {
  const [error, setError] = useState<unknown>()
  const [progress, setProgress] = useState<Job>()
  const [restart, setRestart] = useState(0)
  const [cancellation, setCancellation] = useState<string>()
  const current = useRef(onDone)
  useEffect(() => {
    current.current = onDone
  }, [onDone])
  const kind = job?.kind,
    id = job?.id
  const path = '/' + protocol + '/' + kind + '/' + encodeURIComponent(id ?? '')
  const read = useCallback(
    async (signal: AbortSignal, cancel = false): Promise<Job> => {
      const url = path + (cancel ? '/cancel' : '')
      const options = { signal, method: cancel ? 'POST' : 'GET' }
      if (protocol === 'v1') {
        if (kind === 'datasets') return client.request(url, small.Dataset, options)
        return client.request(url, small.Build, options)
      }
      if (kind === 'datasets') return client.request(url, batch.Dataset, options)
      if (kind === 'models') return client.request(url, batch.Model, options)
      return client.request(url, batch.Build, options)
    },
    [path, kind, protocol, client],
  )
  useEffect(() => {
    setProgress(undefined)
    setError(undefined)
    if (!active || !id || !kind) return
    const controller = new AbortController()
    let timer: number
    async function poll() {
      try {
        const result = await read(controller.signal)
        if (controller.signal.aborted) return
        setProgress(result)
        if (result.status === 'running') timer = window.setTimeout(poll, 2000)
        else if (id && kind) current.current({ kind, id })
      } catch (error) {
        if (controller.signal.aborted) return
        if (error instanceof RequestError && error.detail?.code === 'BUSY')
          timer = window.setTimeout(poll, 5000)
        else setError(error)
      }
    }
    timer = window.setTimeout(poll, 2000)
    return () => {
      controller.abort()
      window.clearTimeout(timer)
    }
  }, [active, kind, id, restart, revision, read])
  const control = useAction()
  return {
    progress,
    error: error ?? control.error,
    retry: () => {
      control.cancel()
      setRestart((n) => n + 1)
    },
    cancelling: control.busy || cancellation === path,
    cancel: () =>
      control.run(
        (signal) => read(signal, true),
        () => {
          // 取消请求已受理时继续轮询原地址，避免在等待远端终态时重复取消。
          setCancellation(path)
          setRestart((n) => n + 1)
        },
      ),
  }
}
