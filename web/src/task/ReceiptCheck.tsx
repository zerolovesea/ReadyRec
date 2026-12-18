import { useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { RequestError, type V1, type Client } from '../api/client'
import { Delivery } from '../api/check-v1'

type Receipt = V1['Delivery']
const backoff = [2000, 4000, 8000]

/** 失联和提交未决都不是交付失败，未核实的目标不能再次发送。 */
export function unfinished(d: Receipt) {
  return ['pending', 'staging', 'committing', 'unknown'].includes(d.status)
}

/** 只对网络、限流和暂时不可用的服务自动重试，其他响应须人工核对。 */
export function transient(error: unknown) {
  return error instanceof RequestError && [0, 408, 429, 500, 502, 503, 504].includes(error.status)
}

type Props = {
  client: Client
  protocol: 'v1' | 'v2'
  id: string
  receive: (record: Receipt) => void
}

/** 每个未决交付号独立计时。工作区刷新不能清空重试预算，手动查收只读取原交付号。 */
export function ReceiptCheck({ client, protocol, id, receive }: Props) {
  const [round, restart] = useState(0)
  const [reading, mark] = useState(false)
  const [notice, notify] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let timer: number
    let retries = 0
    async function read() {
      mark(true)
      try {
        const path = '/' + protocol + '/deliveries/' + encodeURIComponent(id)
        const result = await client.request(path, Delivery, { signal, method: 'GET' })
        if (signal.aborted) return
        if (result.delivery_id !== id) throw new Error('回执编号不符')
        notify('')
        retries = 0
        receive(result)
        if (unfinished(result)) timer = window.setTimeout(read, 2000)
      } catch (error) {
        if (signal.aborted) return
        const delay = transient(error) ? backoff[retries++] : undefined
        if (delay) {
          notify('暂时未能查收，' + delay / 1000 + ' 秒后重试（' + retries + '/' + backoff.length + '）。')
          timer = window.setTimeout(read, delay)
        } else notify('尚未核实交付结果。请检查连接和权限后重新查收。')
      } finally {
        if (!signal.aborted) mark(false)
      }
    }
    timer = window.setTimeout(read, round ? 0 : 2000)
    return () => {
      controller.abort()
      window.clearTimeout(timer)
    }
  }, [client, protocol, id, receive, round])
  return (
    <div className="receipt-check">
      <div>
        <span role="status">{notice || '正在核对交付回执。'}不会重复发送名单。</span>
        <code>{id}</code>
      </div>
      <button type="button" disabled={reading} onClick={() => restart((n) => n + 1)}>
        <RefreshCw size={15} className={reading ? 'spin' : ''} />
        重新查收
      </button>
    </div>
  )
}
