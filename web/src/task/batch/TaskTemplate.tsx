import { useRef, useState } from 'react'
import { Download, FileJson2, FileUp } from 'lucide-react'
import type { V2 } from '../../api/client'
import { useAction } from '../../shared/hooks'
import { useConfirmation } from '../../shared/Confirm'
import { Failure } from '../../shared/ui'
import { algorithms, limits, included, problem, type Field } from './strategy'
import { createTask, importTask, validName, type Imported } from './template'

type Props = Imported & {
  profile: V2['SparkWorkspace']
  rename: (value: string) => void
  apply: (value: Imported) => void
}

/** 模板文件只在浏览器内解析，应用前预览实际生效项，不触发训练或调度。 */
export function TaskTemplate({ profile, name, settings, rename, apply }: Props) {
  const picker = useRef<HTMLInputElement>(null)
  const [notice, report] = useState('')
  const { run, busy, error, cancel } = useAction()
  const ask = useConfirmation()
  function save() {
    report('')
    void run(
      async () => {
        const task = createTask(profile, { name, settings })
        const blob = new Blob([JSON.stringify(task, null, 2) + '\n'], { type: 'application/json' })
        const link = document.createElement('a')
        link.href = URL.createObjectURL(blob)
        link.download = 'task-' + task.name + '.json'
        try {
          link.click()
        } finally {
          setTimeout(() => URL.revokeObjectURL(link.href), 1000)
        }
        return link.download
      },
      (file) => report('已请求下载 ' + file + '。'),
    )
  }
  function load(file: File) {
    report('')
    void run(
      async (signal) => {
        const task = await importTask(profile, file)
        if (signal.aborted) return
        const rows: [string, string][] = [
          ['场景与业务日', 'home · ' + profile.business_date],
          ['接收目标', profile.sink_id],
          ['推荐算法', algorithms[task.settings.algorithm]],
        ]
        for (const key of Object.keys(limits) as Field[]) {
          if (included(task.settings, key)) rows.push([limits[key][0], String(task.settings[key])])
        }
        const confirmed = await ask({
          title: '任务模板预览',
          message: '应用后会替换任务名和算法参数，沿用当前数据。请在核对后单独提交训练。',
          identity: task.name,
          details: rows,
          label: '应用模板',
        })
        return confirmed ? task : undefined
      },
      (task) => {
        if (!task) return
        apply(task)
        report('模板已应用，请核对算法配置后提交训练。')
      },
    )
  }
  const valid = validName(name)
  return (
    <details
      className="task-template"
      onToggle={(e) => {
        if (e.currentTarget.open) e.currentTarget.parentElement?.scrollIntoView?.({ block: 'nearest' })
      }}
    >
      <summary>
        <FileJson2 size={17} />
        任务模板
      </summary>
      <div className="template-body">
        <div>
          <label>
            任务名
            <input
              value={name}
              required
              maxLength={128}
              aria-invalid={!valid}
              disabled={busy}
              spellCheck={false}
              autoComplete="off"
              onChange={(e) => {
                cancel()
                report('')
                rename(e.target.value)
              }}
            />
          </label>
          <small className={valid ? '' : 'invalid'}>
            仅限 1 至 128 位英文字母、数字、点、短横线和下划线。
          </small>
        </div>
        <div className="row">
          <input
            ref={picker}
            type="file"
            hidden
            aria-label="选择任务模板文件"
            accept=".json,application/json"
            onChange={(e) => {
              const file = e.currentTarget.files?.[0]
              e.currentTarget.value = ''
              if (file) load(file)
            }}
          />
          <button type="button" disabled={busy} onClick={() => picker.current?.click()}>
            <FileUp size={16} />
            导入模板
          </button>
          <button type="button" disabled={busy || !valid || !!problem(settings)} onClick={save}>
            <Download size={16} />
            导出模板
          </button>
        </div>
        <p>
          任务名仅用于导出计划。模板绑定 {profile.business_date} 批次和目标 {profile.sink_id}
          ，可供外部定时器读取。导出不会启用定时任务，发布仍需人工确认。
        </p>
        <Failure error={error} />
        {notice && (
          <p className="template-message" role="status">
            {notice}
          </p>
        )}
      </div>
    </details>
  )
}
