import { useState } from 'react'
import { Eye, EyeOff, ShieldCheck, ShieldOff, UserRoundCog } from 'lucide-react'
import { Live } from '../../api/check-v2'
import type { V2 } from '../../api/client'
import { useAction } from '../../shared/hooks'
import { useConfirmation } from '../../shared/Confirm'
import { Failure } from '../../shared/ui'
import type { Control } from '../Live'

/** 只在提交时使用主体编号。回显、回执、地址和操作提示均不携带输入。 */
export function Consent({ client, workspace, refresh }: Control) {
  const [subject, set] = useState('')
  const [visible, reveal] = useState(false)
  const [message, report] = useState('')
  const confirm = useConfirmation()
  const { run, busy, error } = useAction()
  const invalid = subject !== subject.trim() || /\p{Cc}/u.test(subject)
  async function change(blocked: boolean) {
    const id = subject
    if (!id || invalid || busy) return
    reveal(false)
    if (
      !(await confirm({
        title: blocked ? '撤回人员授权？' : '允许后续采集？',
        message: blocked
          ? '当前投影中的数据、模型、名单和已发出的交付会失效。接收方需要作废旧名单，原回执将保留。'
          : '重新授权只允许今后采集该人员的数据。旧投影继续停用，需使用新数据重新训练与发布。',
        label: blocked ? '确认撤回' : '确认重新授权',
        danger: blocked,
        details: [
          ['范围', '单个人员'],
          ['当前代次', String(workspace.live.generation)],
        ],
      }))
    )
      return
    const body: V2['Block'] = {
      scope: 'subject',
      subject_id: id,
      blocked,
      expected_generation: workspace.live.generation,
    }
    report('')
    void run(
      async (signal) => {
        try {
          return await client.request('/v2/blocks', Live, {
            method: 'PUT',
            signal,
            body: JSON.stringify(body),
          })
        } finally {
          refresh()
        }
      },
      (live) => {
        set('')
        if (live.generation === workspace.live.generation) {
          report('该人员的授权状态已符合本次请求，工作区保持不变。')
          return
        }
        report(
          blocked ? '已撤回该人员授权。请通知接收方作废旧名单。' : '已允许后续采集，旧投影不会重新启用。',
        )
      },
    )
  }
  return (
    <details className="consent">
      <summary>
        <UserRoundCog size={17} />
        人员授权
      </summary>
      <p>按人员编号撤回授权。当前批次的名单会整体停用，已交付的记录将保留以便对账。</p>
      <label htmlFor="subject-consent">授权人员编号</label>
      <div className="password">
        <input
          id="subject-consent"
          value={subject}
          aria-invalid={invalid}
          disabled={busy}
          type={visible ? 'text' : 'password'}
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          maxLength={128}
          placeholder="输入待处理的人员编号"
          onChange={(e) => {
            set(e.target.value)
            report('')
          }}
        />
        <button
          disabled={busy}
          type="button"
          aria-label={visible ? '隐藏人员编号' : '显示人员编号'}
          onClick={() => reveal(!visible)}
        >
          {visible ? <EyeOff size={17} /> : <Eye size={17} />}
        </button>
      </div>
      {invalid && <p role="alert">人员编号不能有首尾空格或控制字符。</p>}
      <div className="row">
        <button className="danger" disabled={!subject || invalid || busy} onClick={() => change(true)}>
          <ShieldOff size={15} />
          撤回授权
        </button>
        <button disabled={!subject || invalid || busy} onClick={() => change(false)}>
          <ShieldCheck size={15} />
          重新授权
        </button>
      </div>
      <Failure error={error} />
      {message && <p role="status">{message}</p>}
    </details>
  )
}
