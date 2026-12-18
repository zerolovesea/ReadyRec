import type { V2, Workspace } from '../api/client'

export const invalidationNotice =
  '人员授权已撤回，旧投影已停用。重新授权只允许后续采集。请登记新的合规数据批次，重新训练、审批、发布后手动恢复。'
export function projectionInvalidated(workspace: Workspace | V2['Workspace']) {
  return Boolean('spark' in workspace && workspace.spark && workspace.live.projection_invalidated)
}

/** 纯主体名单回退保留最新目录。普通暂停时目录与当前名单仍相同。 */
export function sparkRolledBack(workspace: Workspace | V2['Workspace']) {
  const { active_id, catalog_id } = workspace.live
  return Boolean('spark' in workspace && workspace.spark && active_id && catalog_id !== active_id)
}

/** 回退期间允许单独核对新名单。历史版本只能查看元数据，不参与预览对照。 */
export function historicalList(workspace: Workspace | V2['Workspace'], id: string) {
  if (!('spark' in workspace && workspace.spark) || workspace.publishable_id === id) return false
  return workspace.live.active_id !== id || sparkRolledBack(workspace)
}

export const rollbackNotice =
  '已回退并停用推荐，目录仍保留最新版本。旧名单不能恢复、预览或交付。请发布新名单，再到运维手动恢复。'
