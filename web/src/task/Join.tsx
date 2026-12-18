import { useState } from 'react'
import type { V1 } from '../api/client'
import { Grid, Select } from '../shared/ui'

type Spec = V1['DatasetSpec']
type Operation = V1['JoinStep']['op'] | 'append'
const operations = { lookup: '按唯一键查名称', collect_set: '一对多归集去重', append: '同列追加' }
const roles = { catalog: '目录', subjects: '人员', events: '行为' }
type Role = keyof typeof roles

/** 引用顺序与接口一致。前一步生成的列只可用于后续步骤。 */
export function Join({
  spec,
  columns,
  change,
}: {
  spec: Spec
  columns: (name: string) => string[]
  change: (next: Spec) => void
}) {
  const steps = spec.steps ?? []
  const options = [...spec.inputs.map((i) => i.name), ...steps.map((s) => s.name)]
  const [op, setOp] = useState<Operation>('lookup')
  const [left, setLeft] = useState('')
  const [right, setRight] = useState('')
  const [lk, leftKey] = useState('')
  const [rk, rightKey] = useState('')
  const [value, setValue] = useState('')
  const [title, setTitle] = useState('')
  const [missing, setPolicy] = useState<'keep' | 'fail'>('fail')
  const name = 'step_' + (steps.length + 1)
  const outputs = spec.outputs ?? {}
  const canAdd =
    !!left &&
    !!right &&
    left !== right &&
    (op === 'append' || (!!lk && !!rk && !!value && !!title && !columns(left).includes(title)))
  function add() {
    const step: V1['JoinStep'] | V1['AppendStep'] =
      op === 'append'
        ? { name, left, right, op }
        : { name, left, right, op, value, as: title, missing, left_on: [lk], right_on: [rk] }
    change({ ...spec, steps: [...steps, step] })
    setLeft('')
    setRight('')
    leftKey('')
    rightKey('')
    setTitle('')
    setValue('')
  }
  function output(role: Role) {
    const current = outputs[role]
    if (!current || !('from' in current)) return null
    return (
      <Select
        key={role}
        label={roles[role] + '取自'}
        value={current.from}
        items={options}
        onChange={(from) => change({ ...spec, outputs: { ...outputs, [role]: { ...current, from } } })}
      />
    )
  }
  function remove() {
    const last = steps.at(-1)
    if (!last) return
    const next = structuredClone(outputs)
    for (const role of ['catalog', 'subjects', 'events'] as const) {
      const current = next[role]
      if (current && 'from' in current && current.from === last.name) current.from = last.left
    }
    change({ ...spec, outputs: next, steps: steps.slice(0, -1) })
  }
  return (
    <details>
      <summary>设置表间关系 · {steps.length} 步</summary>
      {!!steps.length && (
        <>
          <Grid
            labels={['输出', '方式', '左表', '右表', '新增列']}
            rows={steps.map((s) => [s.name, operations[s.op], s.left, s.right, 'as' in s ? s.as : '—'])}
          />
          <button onClick={remove}>撤销最后一步</button>
          <div className="fields">
            {output('catalog')}
            {output('subjects')}
            {output('events')}
          </div>
        </>
      )}
      <div className="fields">
        <Select
          label="操作"
          value={op}
          items={['lookup', 'collect_set', 'append'] as const}
          onChange={setOp}
          labels={operations}
        />
        <Select
          label="左表"
          value={left}
          empty="请选择"
          items={options}
          onChange={(v) => {
            setLeft(v)
            leftKey('')
          }}
        />
        <Select
          label="右表"
          value={right}
          empty="请选择"
          items={options}
          onChange={(v) => {
            setRight(v)
            rightKey('')
            setValue('')
          }}
        />
      </div>
      {op !== 'append' ? (
        <>
          <div className="fields">
            <Select label="左键" value={lk} empty="请选择" items={columns(left)} onChange={leftKey} />
            <Select label="右键" value={rk} empty="请选择" items={columns(right)} onChange={rightKey} />
            <Select
              label="右表取值列"
              value={value}
              empty="请选择"
              items={columns(right)}
              onChange={setValue}
            />
          </div>
          <div className="fields">
            <label>
              新列名
              <input value={title} onChange={(e) => setTitle(e.target.value)} />
            </label>
            <Select
              label="未匹配时"
              value={missing}
              items={['keep', 'fail'] as const}
              labels={{ keep: '保留空值', fail: '阻止保存' }}
              onChange={setPolicy}
            />
          </div>
          <p>
            {op === 'lookup' ? '右表键必须唯一且非空。' : '归集后是 JSON 数组，请按数组提取标签。'}
            多列键可在高级配方中配置。
          </p>
        </>
      ) : (
        <p>两表的列名、类型和每行含义应一致，追加时保留重复行。</p>
      )}
      <button disabled={!canAdd || steps.length >= 16 || options.includes(name)} onClick={add}>
        添加步骤 · {name}
      </button>
      <small>添加后，选择目录、人员或行为取自哪一步，再确认字段。</small>
    </details>
  )
}
