import { Run, RunPage, Replay, OutcomeEvaluation } from '../api/check-trainer'
import { Release, Releases } from '../api/check-delivery'
import type { API } from './ui'
import type { components } from './contracts'
export type Project = components['schemas']['Project']
export type Session = components['schemas']['Session']
// Match the project root exactly. Spark and warehouse jobs have their own contracts.
function conforms(path: string, method: string, value: unknown) {
  const route = path.split('?')[0].replace(/^\/v3\/projects\/[^/]+/, '')
  if (route === '/runs') return method === 'GET' ? RunPage(value) : Run(value)
  if (/^\/runs\/[^/]+$/.test(route) || route === '/searches') return Run(value)
  if (/^\/model-versions\/[^/]+\/replay$/.test(route)) return Replay(value)
  if (/^\/model-versions\/[^/]+\/replays\/[^/]+\/evaluation$/.test(route)) return OutcomeEvaluation(value)
  if (route === '/releases') return method === 'GET' ? Releases(value) : Release(value)
  if (/^\/releases\/[^/]+(\/(validate|submit|approval|routing))?$/.test(route)) return Release(value)
  return value === null || (typeof value === 'object' && !Array.isArray(value))
}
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
  // A truncated 2xx response may already have committed. Keep its operation key
  // until the complete acknowledgement has passed the contract check.
  const acknowledge = () => {
    if (mutating && pending.get(k)?.key === headers.get('Idempotency-Key')) pending.delete(k)
  }
  if (!res.ok && res.status < 500 && res.status !== 429) acknowledge()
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
  if (!conforms(path, method, v)) throw Error('工作区数据格式不符。')
  acknowledge()
  return v as T
}
export function forProject(project: string): API {
  return (path, body, method) => request('/v3/projects/' + encodeURIComponent(project) + path, body, method)
}
