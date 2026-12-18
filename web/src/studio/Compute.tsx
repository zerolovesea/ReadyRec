import { Choice } from '../shared/Choice'
import { useState } from 'react'
import { Cpu, RefreshCw } from 'lucide-react'
import { Button, Field, IconButton, useResource, type API } from './ui'

type Device = { model: string; count: number; memory_mib: number; driver: string }
type Resource = {
  name: string
  provider: string
  observed_at: string
  devices: Device[]
  frameworks: string[]
  exclusive_only: boolean
  max_queue_seconds: number
  max_run_seconds: number
}
type Snapshot = {
  resource?: Resource
  digest: string
  registered: boolean
  registered_at?: string
  message: string
  training_enabled: false
}
type Simulation = {
  state: 'matched' | 'timed_out' | 'rejected'
  reasons: string[]
  training_enabled: false
}
const path = '/compute/gpu'
const verdict = { matched: '模拟匹配', timed_out: '模拟排队超时', rejected: '不满足资源条件' }

export default function Compute({ api }: { api: API }) {
  const { data, error, loading, refresh } = useResource<Snapshot>(api, path)
  return (
    <section aria-label="GPU 设备登记" className="stack">
      <div className="row">
        <h2>GPU 设备快照 · 模拟调度</h2>
        <span className="spacer" />
        <IconButton label="重新读取设备描述" onClick={refresh} busy={loading}>
          <RefreshCw />
        </IconButton>
      </div>
      {error ? (
        <p role="alert">{error}</p>
      ) : (
        <p className="muted">
          {data?.resource
            ? '此快照用于模拟资源匹配。实际训练与推理环境见上方 PyTorch GPU。'
            : data?.message || '正在读取设备描述…'}
        </p>
      )}
      {!error && data?.resource && (
        <Registration
          key={data.digest + String(data.registered)}
          api={api}
          data={data}
          resource={data.resource}
          refresh={refresh}
        />
      )}
    </section>
  )
}

function Registration({
  api,
  data,
  resource,
  refresh,
}: {
  api: API
  data: Snapshot
  resource: Resource
  refresh: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [result, setResult] = useState<Simulation>()
  const [request, change] = useState({
    device: 0,
    count: 1,
    memory_mib: Math.min(8192, resource.devices[0].memory_mib),
    min_driver: '',
    framework: 'hardware',
    exclusive: true,
    queue_seconds: Math.min(resource.max_queue_seconds, 300),
    run_seconds: Math.min(resource.max_run_seconds, 1200),
    simulated_wait_seconds: 0,
  })
  function edit(value: Partial<typeof request>) {
    change((previous) => ({ ...previous, ...value }))
    setResult(undefined)
    setError('')
  }
  async function submit() {
    if (busy) return
    setBusy(true)
    setError('')
    setResult(undefined)
    try {
      const digest = data.digest
      if (!data.registered) {
        await api(path + '/register', { digest })
        refresh()
      } else setResult(await api<Simulation>(path + '/simulate', { ...request, digest }))
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  function numeric(
    label: string,
    key: 'count' | 'memory_mib' | 'queue_seconds' | 'run_seconds' | 'simulated_wait_seconds',
    min = 1,
    max = 604800,
  ) {
    return (
      <Field label={label}>
        <input
          type="number"
          required
          min={min}
          max={max}
          value={Number.isFinite(request[key]) ? request[key] : ''}
          onChange={(e) => edit({ [key]: e.currentTarget.valueAsNumber })}
        />
      </Field>
    )
  }
  return (
    <>
      <div className="row">
        <Cpu size={16} />
        <b>{resource.name}</b>
        <span>{resource.provider.toUpperCase()}</span>
        <span className="spacer" />
        <span className="muted">{data.registered ? '已登记' : '待登记'}</span>
      </div>
      <div style={{ overflowX: 'auto' }}>
        <table>
          <thead>
            <tr>
              <th>设备型号</th>
              <th>卡数</th>
              <th>单卡显存</th>
              <th>驱动</th>
            </tr>
          </thead>
          <tbody>
            {resource.devices.map((device, i) => (
              <tr key={i}>
                <td>{device.model}</td>
                <td>{device.count}</td>
                <td>{device.memory_mib.toLocaleString()} MiB</td>
                <td>{device.driver}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <small className="muted">
        采集于 {new Date(resource.observed_at).toLocaleString()} · 框架{' '}
        {resource.frameworks.join('、') || '未验证'} · {resource.exclusive_only ? '仅独占' : '允许共享'} ·
        设备总量不代表当前空闲量。
      </small>
      {!data.registered ? (
        <div className="row">
          <Button onClick={() => void submit()} busy={busy}>
            为当前项目登记
          </Button>
        </div>
      ) : (
        <details>
          <summary style={{ cursor: 'pointer' }}>模拟调度</summary>
          <p>
            按设备快照核对条件。模拟排队上限 {resource.max_queue_seconds} 秒，运行上限{' '}
            {resource.max_run_seconds} 秒。不会提交任务或占用设备。
          </p>
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault()
              void submit()
            }}
          >
            <fieldset
              disabled={busy}
              style={{
                border: 0,
                padding: 0,
                minWidth: 0,
                margin: 0,
                display: 'grid',
                gap: 12,
                gridTemplateColumns: 'repeat(auto-fit,minmax(min(100%, 176px),1fr))',
              }}
            >
              <Field label="设备型号">
                <Choice value={request.device} onValueChange={(choice) => edit({ device: Number(choice) })}>
                  {resource.devices.map((g, i) => (
                    <option key={i} value={i}>
                      {g.model} · {g.memory_mib} MiB
                    </option>
                  ))}
                </Choice>
              </Field>
              {numeric('需要卡数', 'count', 1, 1024)}
              {numeric('单卡显存下限（MiB）', 'memory_mib', 1, 4194304)}
              <Field label="最低驱动版本">
                <input
                  value={request.min_driver}
                  placeholder="不限"
                  maxLength={27}
                  onChange={(e) => edit({ min_driver: e.target.value })}
                />
              </Field>
              <Field label="训练框架">
                <Choice value={request.framework} onValueChange={(choice) => edit({ framework: choice })}>
                  <option value="hardware">仅检查硬件与策略</option>
                  <option value="pytorch">PyTorch</option>
                  <option value="tensorflow">TensorFlow</option>
                  <option value="jax">JAX</option>
                </Choice>
              </Field>
              <Field label="设备策略">
                <Choice
                  value={request.exclusive ? 'exclusive' : 'shared'}
                  onValueChange={(choice) => edit({ exclusive: choice === 'exclusive' })}
                >
                  <option value="exclusive">独占</option>
                  <option value="shared">共享</option>
                </Choice>
              </Field>
              {numeric('最长排队（秒）', 'queue_seconds')}
              {numeric('最长运行（秒）', 'run_seconds')}
              {numeric('模拟等待（秒）', 'simulated_wait_seconds', 0)}
            </fieldset>
            <div className="row">
              <Button type="submit" busy={busy}>
                模拟调度
              </Button>
            </div>
            {result && (
              <div role="status">
                <b>{verdict[result.state]}</b> · 未提交训练
                {result.reasons.map((reason) => (
                  <div key={reason} className="muted">
                    {reason}
                  </div>
                ))}
              </div>
            )}
          </form>
        </details>
      )}
      {error && <p role="alert">{error}</p>}
    </>
  )
}
