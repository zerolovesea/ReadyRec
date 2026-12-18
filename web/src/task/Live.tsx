import { Consent } from './batch/Consent'
import * as two from '../api/check-v2'
import { projectionInvalidated, invalidationNotice, sparkRolledBack, rollbackNotice } from './availability'
import { useConfirmation } from '../shared/Confirm'
import { useState } from 'react'
import { Pause, Play, Undo2, Ban, Send } from 'lucide-react'
import * as check from '../api/check-v1'
import type { Client, V2, Workspace } from '../api/client'
import { useAction } from '../shared/hooks'
import { Failure, Select, display } from '../shared/ui'

/** 工作区控制始终可用，不与数据作业共享加载状态。 */
export type Control = {
  client: Client
  protocol: 'v1' | 'v2'
  workspace: Workspace | V2['Workspace']
  refresh: () => void
}
function useLive({ client, protocol, refresh }: Control) {
  const action = useAction()
  const [message, set] = useState('')
  function change(path: 'live' | 'blocks', body: object) {
    set('')
    void action.run(
      async (signal) => {
        try {
          return await client.request(
            '/' + protocol + '/' + path,
            protocol === 'v2' ? two.Live : check.Live,
            {
              method: 'PUT',
              body: JSON.stringify(body),
              signal,
            },
          )
        } finally {
          refresh()
        }
      },
      (live) =>
        set(
          '第 ' +
            live.generation +
            ' 代 · ' +
            (live.enabled ? '推荐已启用' : live.active_id ? '仍暂停' : '暂未上线'),
        ),
    )
  }
  return { change, message, ...action }
}

/** 只接受服务器给出的可发布编号，发布超时先刷新，不能自动重发。 */
export function Publish({
  buildId,
  digest,
  complete,
  ...control
}: Control & { buildId: string; digest?: string; complete?: boolean }) {
  const {
    workspace: { publishable_id, live },
  } = control
  const [confirmed, set] = useState(false)
  const action = useLive(control)
  const paused = 'spark' in control.workspace && control.workspace.spark && live.active_id && !live.enabled
  if (live.active_id === buildId && sparkRolledBack(control.workspace))
    return <p className="warning">{rollbackNotice}</p>
  if (live.active_id === buildId && paused)
    return <p className="warning">版本已切换，仍暂停。请到运维手动恢复后再交付。</p>
  if (live.active_id === buildId)
    return <p className="success">{live.enabled ? '已上线，可在交付区查看目标。' : '版本已切换，仍暂停。'}</p>
  if (publishable_id !== buildId || !digest || !complete)
    return <p className="warning">当前版本不可发布，请核对目录完整性、有效期和最新待审核编号。</p>
  return (
    <section>
      <h3>确认发布</h3>
      {paused && <p className="warning">发布新名单后仍将保持暂停，需要到运维手动恢复。</p>}
      <code>{digest}</code>
      <label className="check">
        <input type="checkbox" checked={confirmed} onChange={(e) => set(e.target.checked)} />
        这是完整目录。我已核对所有场景、停荐影响与失效时间。
      </label>
      <button
        className="primary"
        disabled={!confirmed || action.busy}
        onClick={() => {
          set(false)
          action.change('live', {
            action: 'publish',
            build_id: buildId,
            expected_generation: live.generation,
            confirmed_catalog_digest: digest,
          } satisfies V2['ChangeLive'])
        }}
      >
        <Send size={16} />
        确认发布
      </button>
      <Failure error={action.error} />
      <p role="status">{action.message}</p>
    </section>
  )
}

/** 暂停、回退和跨版本拒绝不依赖当前任务页签。 */
export function Live(control: Control) {
  const { workspace } = control
  const live = workspace.live
  const rollback = sparkRolledBack(workspace)
  const invalid = projectionInvalidated(workspace)
  const spark = 'spark' in workspace && workspace.spark
  const action = useLive(control)
  const [scope, choose] = useState<'item' | 'subject'>('item')
  const [id, setId] = useState('')
  const allowed: 'item'[] = ['item']
  const scopes: ('subject' | 'item')[] =
    control.protocol === 'v2' ||
    ('capabilities' in workspace && workspace.capabilities?.includes('subject_match'))
      ? ['item', 'subject']
      : allowed
  const ask = useConfirmation()
  async function toggle(next: 'disable' | 'resume' | 'rollback') {
    const name = { disable: '暂停', resume: '恢复', rollback: '回退' }[next]
    if (
      !(await ask({
        title: name + '推荐服务？',
        label: '确认' + name,
        danger: next !== 'resume',
        identity: live.active_id ?? undefined,
        message: {
          disable: '暂停后，线上推荐请求将暂时不可用。',
          resume: '重新启用当前版本，继续接收线上请求。',
          rollback: spark
            ? '回退后将保留最新目录并停用推荐。旧名单不能恢复、预览或交付，必须发布新名单后手动恢复。'
            : '回退至上个版本。当前策略将永久退役，目录保持最新。',
        }[next],
      }))
    )
      return
    action.change('live', { action: next, expected_generation: live.generation })
  }
  async function block(blocked: boolean) {
    const name = scope === 'item' ? (blocked ? '停荐' : '解除停荐') : blocked ? '撤回授权' : '恢复授权'
    if (
      !id ||
      !(await ask({
        title: name + '？',
        label: '确认' + name,
        danger: blocked,
        identity: (scope === 'item' ? '内容' : '人员') + ' · ' + id,
        message:
          scope === 'item'
            ? blocked
              ? '此内容将跨版本停止推荐。'
              : '此内容将允许参与推荐。'
            : blocked
              ? '既往名单也会失效。'
              : '只允许将来重新取数，旧名单不会重新启用。',
      }))
    )
      return
    action.change('blocks', {
      scope,
      [scope === 'item' ? 'item_id' : 'subject_id']: id,
      blocked,
      expected_generation: live.generation,
    })
    setId('')
  }
  return (
    <section className="live" data-projection={invalid ? 'invalidated' : undefined}>
      {invalid ? (
        <>
          <h3>
            主体投影已失效<span className="badge">已停用</span>
          </h3>
          <p className="warning" role="status">
            {invalidationNotice}
          </p>
        </>
      ) : (
        <>
          <h3>
            {rollback ? '回退版本' : spark && live.active_id && !live.enabled ? '当前版本' : '正在使用'}{' '}
            <span className={'badge ' + (!rollback && live.enabled ? 'on' : '')}>
              {rollback ? '已停用' : live.enabled ? '已上线' : live.active_id ? '已暂停' : '未上线'}
            </span>
          </h3>
          {live.active_id ? (
            <>
              <code>{live.active_id}</code>
              {rollback ? (
                <>
                  <small>最新目录 · 第 {live.generation} 代</small>
                  <code>{live.catalog_id}</code>
                  <p className="warning">{rollbackNotice}</p>
                </>
              ) : (
                <>
                  <small>
                    {display(live.valid_until)} 到期 · 第 {live.generation} 代
                  </small>
                  <div className="row">
                    <button
                      disabled={action.busy}
                      onClick={() => toggle(live.enabled ? 'disable' : 'resume')}
                    >
                      {live.enabled ? <Pause size={15} /> : <Play size={15} />}
                      {live.enabled ? '暂停' : '恢复'}
                    </button>
                    {live.previous_id && (
                      <button disabled={action.busy} onClick={() => toggle('rollback')}>
                        <Undo2 size={15} />
                        回退
                      </button>
                    )}
                  </div>
                </>
              )}
            </>
          ) : (
            <p>审核推荐结果后，在任务中首次发布。</p>
          )}
          <h3>待审核</h3>
          <code>{workspace.publishable_id ?? '暂无可发布版本'}</code>
        </>
      )}
      {spark ? (
        <Consent {...control} />
      ) : (
        <details>
          <summary>
            <Ban size={15} />
            停荐与撤回
          </summary>
          <Select
            label="作用范围"
            value={scope}
            items={scopes}
            labels={{ item: '内容', subject: '人员授权' }}
            onChange={(v) => {
              choose(v)
              setId('')
            }}
          />
          <label>
            {scope === 'item' ? '内容编号' : '人员编号'}
            <input autoComplete="off" value={id} onChange={(e) => setId(e.target.value)} />
          </label>
          <div className="row">
            <button className="danger" disabled={action.busy || !id} onClick={() => block(true)}>
              {scope === 'item' ? '停荐' : '撤回'}
            </button>
            <button disabled={action.busy || !id} onClick={() => block(false)}>
              {scope === 'item' ? '解除停荐' : '重新授权'}
            </button>
          </div>
          {'blocked_ids' in workspace && (
            <p>
              已停荐 {workspace.blocked_ids.length} 项 · {workspace.blocked_ids.slice(0, 20).join('、')}
            </p>
          )}
          <small>已下载或发出的名单请通知接收方作废。</small>
        </details>
      )}
      <Failure error={action.error} />
      <span role="status">{action.message}</span>
    </section>
  )
}
