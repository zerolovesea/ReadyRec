import { Cpu, RefreshCw } from 'lucide-react'
import { IconButton } from '../ui'
import { quantity, type Graph } from './model'

export function GPUStatus({ graph, error, refresh }: { graph?: Graph; error: string; refresh: () => void }) {
  const gpu = graph?.torch
  return (
    <section className="sg-device" aria-label="GPU 执行环境">
      <div className="row">
        <Cpu size={15} />
        <b>PyTorch{gpu?.version && ' ' + gpu.version}</b>
        <span className="spacer" />
        <IconButton type="button" label="刷新 GPU 环境" onClick={refresh}>
          <RefreshCw size={14} />
        </IconButton>
      </div>
      {error ? (
        <small role="alert">{error}</small>
      ) : !graph ? (
        <small role="status">正在读取 GPU 环境…</small>
      ) : !graph.enabled ? (
        <small role="alert">{graph.reason || '请先连接 Spark 提交端。'}</small>
      ) : !gpu?.enabled ? (
        <small role="alert">{gpu?.reason || '未连接授权 GPU，可保存配置草稿。'}</small>
      ) : (
        <>
          <b>{gpu.device}</b>
          <small>
            空闲显存 {quantity(gpu.free_mb)} / {quantity(gpu.memory_mb)} MiB
          </small>
        </>
      )}
      <small>Spark 处理特征，仅将数值投影发送至授权 GPU 训练和推理。</small>
    </section>
  )
}
