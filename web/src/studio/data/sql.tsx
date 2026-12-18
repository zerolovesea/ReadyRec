import { Choice } from '../../shared/Choice'
import { Field } from '../ui'
import type { FeatureNode, FeatureSummary } from './types'

const presets: { name: string; expression: string; parameters: Record<string, number> }[] = [
  { name: '缩放', expression: 'COALESCE(x, 0) * :scale', parameters: { scale: 1 } },
  { name: '阈值判断', expression: 'CASE WHEN x >= :cutoff\n  THEN 1 ELSE 0 END', parameters: { cutoff: 1 } },
  {
    name: '安全相除',
    expression: 'COALESCE(\n  x / NULLIF(y, 0),\n  :fallback\n)',
    parameters: { fallback: 0 },
  },
  { name: '截断', expression: 'LEAST(GREATEST(x, :low), :high)', parameters: { low: 0, high: 1 } },
]

export function initialSQL() {
  return { expression: presets[0].expression, parameters: { scale: 1 } }
}

// Used only for parameter controls. The service owns parsing, authorization,
// separate argument binding and all execution.
function names(text: string) {
  return [...new Set(Array.from(text.matchAll(/:([a-zA-Z][a-zA-Z\d_]*)/g), (m) => m[1]))]
}

export function ScalarEditor({
  node,
  edit,
  plan,
}: {
  node: FeatureNode
  edit: (patch: Partial<FeatureNode>) => void
  plan?: NonNullable<FeatureSummary['sql_plans']>[number]
}) {
  const expression = node.expression ?? ''
  const parameters = node.parameters ?? {}
  const bindings = names(expression)
  const change = (next: string) => {
    const keep = Object.fromEntries(
      names(next)
        .filter((key) => Object.hasOwn(parameters, key))
        .map((key) => [key, parameters[key]]),
    )
    edit({ expression: next, parameters: keep })
  }
  return (
    <>
      <Field label="公式模板">
        <Choice
          value=""
          onValueChange={(choice) => {
            const preset = presets[Number(choice)]
            edit({
              expression: preset.expression,
              parameters: { ...preset.parameters },
              ...(/\by\b/i.test(preset.expression) ? {} : { other: '', other_feature: false }),
            })
          }}
        >
          <option value="" disabled>
            应用模板…
          </option>
          {presets.map(({ name }, index) => (
            <option key={name} value={index}>
              {name}
            </option>
          ))}
        </Choice>
      </Field>
      <Field label="SQL 表达式" hint="仅使用 X、Y 和数值参数。输入冒号与参数名后，在下方设置数值。">
        <textarea
          className="ds-sql"
          spellCheck={false}
          maxLength={1024}
          rows={5}
          value={expression}
          onChange={(e) => change(e.target.value)}
        />
      </Field>
      {bindings.slice(0, 8).map((key) => (
        <Field key={key} label={'参数 :' + key}>
          <input
            type="number"
            step="any"
            value={Object.hasOwn(parameters, key) ? parameters[key] : ''}
            onChange={(e) => {
              const next = { ...parameters }
              if (e.target.value === '' || !Number.isFinite(e.target.valueAsNumber)) delete next[key]
              else next[key] = e.target.valueAsNumber
              edit({ parameters: next })
            }}
          />
        </Field>
      ))}
      <details className="ds-maturity">
        <summary>函数和执行范围</summary>
        <div className="stack">
          <small>每行输出一个数。支持算术、比较、CASE WHEN、AND、OR、NOT、IS NULL。</small>
          <small>
            可用函数包括 COALESCE、NULLIF、LEAST、GREATEST、ABS、ROUND、FLOOR、CEIL、SQRT、POWER、LN 和 EXP。
          </small>
          <small>可写 SELECT x FROM input。只读本机画布输入，不能访问其他关系。最多 8 个参数。</small>
        </div>
      </details>
      {plan && (
        <small>
          本机计划 · {plan.rows.toLocaleString()} 行 · 每行最多 {plan.tree_size} 步 · {plan.dialect}
        </small>
      )}
    </>
  )
}
