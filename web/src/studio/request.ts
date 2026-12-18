import type { API } from './ui'
import type { components } from './contracts'
export type Project = components['schemas']['Project']
export type Session = components['schemas']['Session']
let csrf = ''
let exchange: Promise<Session> | undefined
export function session() {
  if (!exchange) {
    const proof = new URLSearchParams(location.hash.slice(1)).get('launch')
    if (proof) history.replaceState(null, '', location.pathname + location.search)
    exchange = request<Session>('/v3/session', proof ? { proof } : undefined).then((result) => {
      if (!result.csrf || result.mode !== 'personal') throw Error('请重新打开工作台。')
      csrf = result.csrf
      return result
    })
  }
  return exchange
}
const pending = new Map<string, { body: string; key: string }>()
export async function request<T>(
  path: string,
  body?: unknown,
  method = body === undefined ? 'GET' : 'POST',
): Promise<T> {
  const headers = new Headers(),
    mutating = method !== 'GET'
  const payload = body instanceof FormData ? body : JSON.stringify(body)
  const k = method + ' ' + path,
    prior = pending.get(k)
  if (mutating) {
    if (csrf) headers.set('X-Studio-CSRF', csrf)
    if (typeof payload === 'string') headers.set('Content-Type', 'application/json')
    const key = prior && prior.body === payload ? prior.key : crypto.randomUUID()
    if (typeof payload === 'string') pending.set(k, { key, body: payload })
    headers.set('Idempotency-Key', key)
  }
  let res: Response
  try {
    res = await fetch(path, {
      body: payload,
      method,
      headers,
      cache: 'no-store',
      credentials: 'same-origin',
      redirect: 'error',
      mode: 'same-origin',
    })
  } catch {
    throw Error('连接中断，请核对任务状态后重试。')
  }
  if (mutating && res.status < 500 && pending.get(k)?.key === headers.get('Idempotency-Key'))
    pending.delete(k)
  if (res.status === 401) {
    if (csrf) window.dispatchEvent(new Event('studio-expired'))
    throw Error('请从本机启动器重新打开工作台。')
  }
  const v: unknown =
    res.status === 204
      ? null
      : await res.json().catch(() => {
          throw Error('响应格式异常，请核对服务版本。')
        })
  if (!res.ok)
    throw Error(
      v && typeof v === 'object' && 'message' in v && typeof v.message === 'string'
        ? v.message
        : '无法完成操作，请刷新后重试。',
    )
  if (v !== null && typeof v !== 'object') throw Error('工作区数据格式不符。')
  return v as T
}
export function forProject(project: string): API {
  return (path, body, method) => request('/v3/projects/' + encodeURIComponent(project) + path, body, method)
}
