import type { components, operations } from './v1'
import type { components as Batch } from './v2'
import * as check from './check-v1'

/** V1 和 V2 分别绑定各自协议，公用发现接口只定义在 v1。 */
export type V1 = components['schemas']
/** V2 包含批处理数据、模型与名单。 */
export type V2 = Batch['schemas']
type ResponseOf<T extends keyof operations> = operations[T] extends {
  responses: { 200: { content: { 'application/json': infer R } } }
}
  ? R
  : never
/** Workspace 只表示小表工作区。 */
export type Workspace = ResponseOf<'getWorkspace'>
/** Discovery 只包含已授权、已脱敏的逻辑资源。 */
export type Discovery = {
  models: ResponseOf<'listModels'>
  sources: ResponseOf<'listSources'>['items']
  sinks: ResponseOf<'listSinks'>
}
/** Guard 由 OpenAPI 预编译生成，所有网络结果均从 unknown 开始收窄。 */
export type Guard<T> = (value: unknown) => value is T

/** 只显示服务端已验证的修复建议，不带请求体或连接信息。 */
export class RequestError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly detail?: V1['Error'],
  ) {
    super(message)
  }
}
const messages: Record<number, string> = {
  401: '管理令牌无效或已过期，请重新登录。',
  403: '当前令牌没有此操作的权限。',
  404: '找不到资源，请确认工作区和任务编号。',
  409: '当前状态已变化，请刷新后重新核对。',
  413: '超过容量限制，请减少列数或缩小数据范围。',
  422: '请根据提示修复数据或配置。',
  503: '服务暂不可用，请检查版本是否过期。',
}

/** 单次登录会话。令牌与未决创建仅驻留内存，退出时一起释放。 */
export class Client {
  private readonly pending = new Map<string, { body: string; key: string }>()
  constructor(
    private readonly token: string,
    private readonly expired: () => void,
  ) {}

  private async send(path: string, opts: RequestInit) {
    const headers = new Headers(opts.headers)
    headers.set('Authorization', 'Bearer ' + this.token)
    if (typeof opts.body === 'string') headers.set('Content-Type', 'application/json')
    // v2 提交、审批与预览会重新核验受信快照，给服务端三分钟的限时预留回包余量。
    // 工作区读取、作业轮询和手动取消仍使用短超时，调用者可随时中止等待。
    const verifySnapshot =
      path.startsWith('/v2/') &&
      (opts.method === 'POST' || opts.method === 'PUT') &&
      !path.endsWith('/cancel')
    // Hive 按已签收的交付号启动 Spark SQL 回查，服务端最长等待 160 秒。
    const hivePreview = path.startsWith('/v2/deliveries/') && path.endsWith('/preview')
    const timeout = AbortSignal.timeout(hivePreview ? 175000 : verifySnapshot ? 150000 : 30000)
    const signal = opts.signal ? AbortSignal.any([opts.signal, timeout]) : timeout
    let response: Response
    try {
      response = await fetch(path, {
        ...opts,
        headers,
        signal,
        cache: 'no-store',
        redirect: 'error',
        credentials: 'omit',
        mode: 'same-origin',
      })
    } catch {
      if (opts.signal?.aborted) throw new DOMException('操作已中止', 'AbortError')
      throw new RequestError(0, '连接中断或请求超时。请先核对当前进度，创建任务可用原参数重试。')
    }
    if (!response.ok) {
      if (response.status === 401) this.expired()
      const body: unknown = await response.json().catch(() => null)
      const detail = check.Error(body) ? body : undefined
      throw new RequestError(
        response.status,
        detail?.message ?? messages[response.status] ?? '服务暂时无法处理请求。',
        detail,
      )
    }
    return response
  }

  /** 请求 JSON，错误响应不流入成功分支。 */
  async request<T>(path: string, guard: Guard<T>, opts: RequestInit = {}) {
    const response = await this.send(path, opts)
    const body: unknown = await response.json().catch(() => null)
    if (!guard(body)) throw new RequestError(0, '响应与接口契约不符，请核对工作区版本并刷新。')
    return body
  }

  /** 只对同一路径同一意图保留未决请求，手工重试复用原文和键。 */
  async create<T>(path: string, guard: Guard<T>, spec: object) {
    const body = JSON.stringify(spec)
    const previous = this.pending.get(path)
    const intent = previous?.body === body ? previous : { body, key: crypto.randomUUID() }
    this.pending.set(path, intent)
    try {
      const result = await this.request(path, guard, {
        method: 'POST',
        body: intent.body,
        headers: { 'Idempotency-Key': intent.key },
      })
      if (this.pending.get(path) === intent) this.pending.delete(path)
      return result
    } catch (error) {
      if (
        error instanceof RequestError &&
        error.status >= 400 &&
        error.status < 500 &&
        this.pending.get(path) === intent
      )
        this.pending.delete(path)
      throw error
    }
  }

  /** 按服务端游标加载授权关系，每次查找最多读取 100 页。 */
  async sources(signal: AbortSignal) {
    const items: Discovery['sources'] = []
    let cursor: string | null = null
    for (let page = 0; page < 100; page++) {
      const url: string = '/v1/sources?limit=100' + (cursor ? '&cursor=' + encodeURIComponent(cursor) : '')
      const result = await this.request(url, check.listSources, { signal })
      items.push(...result.items)
      if (!result.next_cursor) return items
      cursor = result.next_cursor
    }
    throw new RequestError(413, '授权关系过多，请缩小范围。')
  }

  /** 下载响应仅用于当前手工导出，立即回收对象地址。 */
  async download(query: URLSearchParams) {
    const response = await this.send('/v1/export?' + query, {})
    const file = await response.blob()
    const url = URL.createObjectURL(file)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = 'ReadyRec-' + query.get('scene') + '.' + query.get('format')
    anchor.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
}
