import { Cpu, RefreshCw } from 'lucide-react'
import { IconButton } from '../ui'
import { quantity, type Graph } from './model'

export function GPUStatus({
  graph,
  error,
  refresh,
  llm,
}: {
  graph?: Graph
  error: string
  refresh: () => void
  llm?: boolean
}) {
  const gpu = graph?.torch
  const ready = !error && graph?.enabled && gpu?.enabled
  const missingWeights = ready && gpu.llm4rec_weights === false
  const missingRuntime = ready && gpu.llm4rec_runtime === false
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
      {llm && (
        <small className="fit-backbone" role={missingRuntime || missingWeights ? 'alert' : undefined}>
          <b>SmolLM2-135M · 冻结骨干</b>
          {missingRuntime && <span>GPU 工作器需安装兼容的 PyTorch 与 safetensors。</span>}
          {missingWeights && <span>GPU 工作器缺少本地权重，请放置到以下路径。</span>}
          {ready && gpu.llm4rec_weights && gpu.llm4rec_runtime ? (
            '运行环境就绪，权重可读。'
          ) : (
            <>
              {!missingRuntime && !missingWeights && <span>GPU 工作器需安装 safetensors 并预置权重。</span>}
              {!gpu?.llm4rec_weights && <code>~/.readyrec-studio-torch/SmolLM2-135M/model.safetensors</code>}
            </>
          )}
        </small>
      )}
      <small>Spark 处理特征，仅将数值投影发送至授权 GPU 训练和推理。</small>
    </section>
  )
}
