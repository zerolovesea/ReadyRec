import { useState } from 'react'
import type { V2 } from '../../api/client'
import { NumberInput, Select } from '../../shared/ui'

type Feature = V2['Prepare']['features'][number]
const labels = {
  split_set: '拆分去重',
  count: '计数',
  count_distinct: '去重计数',
  sequence: '时序历史',
  jaccard: '标签重合度',
  as_of: '时点取值',
}

/** 展示模板中的粒度和时点定义，只改明确选择的参数，保留其余业务语义。 */
export function Features({ value, change }: { value: Feature[]; change: (features: Feature[]) => void }) {
  const [index, choose] = useState(0)
  const feature = value[index] ?? value[0]
  function edit(replacement: Feature) {
    change(value.map((f) => (f === feature ? replacement : f)))
  }
  if (!feature) return <p>模板未指定特征。可从高级配置加载完整定义。</p>
  return (
    <>
      <h2>核对特征</h2>
      <Select
        label="查看定义"
        value={feature.name}
        items={value.map((f) => f.name)}
        labels={Object.fromEntries(value.map((f) => [f.name, f.name + ' · ' + labels[f.op]]))}
        onChange={(name) => choose(value.findIndex((f) => f.name === name))}
      />
      <div className="fields">
        {'source' in feature && (
          <label>
            来源
            <input readOnly value={feature.source} />
          </label>
        )}
        {'column' in feature && (
          <label>
            字段
            <input readOnly value={feature.column} />
          </label>
        )}
        {'by' in feature && (
          <label>
            按这些字段分组
            <input readOnly value={feature.by.join('、')} />
          </label>
        )}
        {'inputs' in feature && (
          <label>
            依赖
            <input readOnly value={feature.inputs.join('、')} />
          </label>
        )}
        {'time' in feature && (
          <label>
            时间列
            <input value={feature.time} readOnly />
          </label>
        )}
        {'action' in feature && (
          <label>
            统计行为
            <input
              value={feature.action}
              onChange={(event) => edit({ ...feature, action: event.target.value })}
            />
          </label>
        )}
        {'days' in feature && (
          <NumberInput
            label="回看天数"
            value={feature.days}
            max={365}
            onChange={(days) => edit({ ...feature, days })}
          />
        )}
        {'separator' in feature && (
          <label>
            分隔符
            <input
              maxLength={1}
              value={feature.separator}
              onChange={(event) => edit({ ...feature, separator: event.target.value })}
            />
          </label>
        )}
        {feature.op === 'as_of' && (
          <>
            <Select
              label="取值方式"
              value={feature.mode}
              items={['state', 'latest', 'exact'] as const}
              onChange={(mode) => edit({ ...feature, mode })}
            />
            <Select
              label="缺失策略"
              value={feature.missing}
              items={['mask', 'fail'] as const}
              labels={{ mask: '标记缺失', fail: '阻止保存' }}
              onChange={(missing) => edit({ ...feature, missing })}
            />
            <NumberInput
              label="有效秒数"
              value={feature.ttl_s}
              max={31536000}
              onChange={(ttl_s) => edit({ ...feature, ttl_s })}
            />
          </>
        )}
      </div>
      <p>修改特征后，数据、样本、模型和名单都需要重新生成。当前协议只返回数据快照统计，不展示原始特征值。</p>
    </>
  )
}

/** 将测试集与验证集按同一指标并排，缺失分母不补零。 */
export function Metrics({ metrics, eligible }: { metrics: Record<string, number>; eligible: number }) {
  const names = Array.from(new Set(Object.keys(metrics).map((key) => key.replace(/^valid_/, ''))))
  if (!names.length) return <p>没有可报告的指标。</p>
  const toText = (value: number | undefined) => (value === undefined ? '未提供' : Number(value.toFixed(5)))
  const valid = Object.keys(metrics).some((k) => k.startsWith('valid_'))
  const primary = names.filter((name) => /^(recall|mrr|ndcg|all_hit)_at_\d+$/.test(name))
  const rest = names.filter((name) => !primary.includes(name))
  function table(keys: string[]) {
    return (
      <div className="grid-scroll" tabIndex={0}>
        <table>
          <thead>
            <tr>
              <th>指标</th>
              {valid && <th>验证集</th>}
              <th>{valid ? '测试集' : '值'}</th>
            </tr>
          </thead>
          <tbody>
            {keys.map((key) => (
              <tr key={key}>
                <td>{key}</td>
                {valid && <td>{toText(metrics['valid_' + key])}</td>}
                <td>{toText(metrics[key])}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    )
  }
  return (
    <>
      {valid && <p>测试集可评估 {eligible} 个查询。指标只适用于本次时间窗口，不能代替真实展示反馈。</p>}
      {!!primary.length && table(primary)}
      {!!rest.length && (
        <details open={!primary.length}>
          <summary>分路、切片和运行统计</summary>
          {table(rest)}
        </details>
      )}
    </>
  )
}
