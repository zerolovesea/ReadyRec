import { hasPreview, verifiedReceipt } from '../spark/Hive'
import type { Job } from '../spark/model'

export const stages = ['模型训练', '审批', '批量推理', '核对与发布', '写入 Hive', 'SQL 回查']

// The server can redact predictions and the receipt without creating a new job revision.
export const hiddenOutput = (job: Job) =>
  !!job.plan.hive &&
  !!job.error &&
  !job.preview?.length &&
  !job.receipt &&
  ['predicted', 'published', 'delivered'].includes(job.state)

// Both the deployment queue and task details refer to the same sealed job.
// A write already includes a SQL check. A manual check verifies its partition again.
export function clusterStep(job: Job) {
  const { state, phase } = job
  const step = (index: number, action: string, detail: string, complete = false) => ({
    index,
    action,
    detail,
    complete,
  })
  if (hiddenOutput(job))
    return step(
      state === 'predicted' ? 3 : state === 'published' ? 4 : 5,
      '检查 Hive 来源',
      '请核对原始表和字段授权，恢复后刷新任务。',
    )
  switch (state) {
    case 'training':
      return step(0, '跟踪训练', '训练完成后，先核对评估指标，再审批模型。')
    case 'trained':
      return step(1, '审核模型', '请核对训练指标和特征版本，填写审批依据。批准后可提交批量推理。')
    case 'rejected':
      return step(1, '查看审批意见', '此版本已驳回。可复制配置，调整后重新训练。')
    case 'approved':
      return step(2, '提交推理', '沿用已批准的模型和特征版本，批量生成离线结果。')
    case 'predicting':
      return step(2, '跟踪推理', '正在生成离线结果，完成后可抽查样本。')
    case 'predicted':
      return hasPreview(job)
        ? step(3, '核对并发布', '请核对推理样本和覆盖情况。发布后还需单独确认 Hive 表和分区。')
        : step(3, '核对样本', '推理样本不完整，请刷新任务后再核对。')
    case 'published':
      return hasPreview(job)
        ? step(4, '配置交付', '离线结果已发布，尚未写表。请核对授权目标、字段映射和分区。')
        : step(4, '核对样本', '请刷新任务。取得完整的推理样本后，才能核对表和分区。')
    case 'writing':
      return step(4, '跟踪写入', '正在写入并核对 Hive 分区。请等待集群确认，期间无法取消或重复交付。')
    case 'checking':
      return step(5, '跟踪回查', '正在用原交付号核对分区、行数和推理样本。')
    case 'delivered':
      return verifiedReceipt(job)
        ? step(5, '查看回执', '分区和推理样本已核验。可复制核验 SQL，或再次回查原分区。', true)
        : step(5, '重新回查', '回执尚未通过核验，请按原交付号执行 SQL 回查。')
    default: {
      const index = phase ? { train: 0, predict: 2, deliver: 4, check: 5, benchmark: -1 }[phase] : -1
      if (state === 'unknown')
        return step(index, '核实状态', '集群执行结果仍待确认。系统会按原任务号持续核实，请勿另建相同任务。')
      return step(
        index,
        '查看日志',
        index >= 0
          ? '请先核对运行日志，重试将从「' + stages[index] + '」继续。'
          : '请先核对运行日志，确认中断的步骤。',
      )
    }
  }
}
