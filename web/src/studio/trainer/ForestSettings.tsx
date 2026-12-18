import { Field } from '../ui'
import type { ForestOptions } from './types'

type Props = {
  spark?: boolean
  options: ForestOptions
  anomaly: boolean
  binary: boolean
  update: (next: ForestOptions) => void
}
export function ForestSettings({ spark = false, options: f, anomaly, binary, update }: Props) {
  function number(
    key: keyof ForestOptions,
    label: string,
    min: number,
    max: number,
    step: number | 'any' = 1,
    hint?: string,
  ) {
    return (
      <Field label={label} hint={hint}>
        <input
          data-fit-key={key}
          type="number"
          min={min}
          max={max}
          step={step}
          required
          value={Number.isNaN(f[key]) ? '' : Number(f[key])}
          onChange={(event) => update({ ...f, [key]: event.target.valueAsNumber })}
        />
      </Field>
    )
  }
  return (
    <>
      <div className="fit-pair">
        {number('trees', '树数', 1, spark ? 100 : 500)}
        {number('depth', '最大深度', 1, spark ? 10 : 16)}
      </div>
      <div className="fit-pair">
        {number('row_fraction', '行采样比例', 0.000001, 1, 'any')}
        {number('column_fraction', '列采样比例', 0.000001, 1, 'any')}
      </div>
      {number(
        'max_samples',
        spark && !anomaly ? '单树期望采样上限' : '单树采样上限',
        2,
        spark && anomaly ? 1024 : 65536,
        1,
        spark && anomaly
          ? '每棵树最多采样 1,024 条训练样本。'
          : spark
            ? '取行采样比例与上限除以有效训练数的较小值作为采样率。'
            : '按比例向上取整后限量，每个分裂节点独立抽列。',
      )}
      {anomaly ? (
        <>
          {number(
            'contamination',
            '预期异常比例',
            0.000001,
            0.5,
            'any',
            '按训练异常分的分位数冻结阈值。相同分数一起判定，实际标记率可能不同。',
          )}
          {binary &&
            number(
              'review_budget',
              '复核预算（条）',
              1,
              100000,
              1,
              '标签 1 表示异常，按异常分降序核对前 N 条。',
            )}
          <small>无放回采样。仅支持等权输入和零权重排除。</small>
        </>
      ) : (
        <>
          <div className="fit-pair">
            {number('min_leaf', '最少叶样本数', 1, 32768)}
            {(!spark || f.patience > 0) &&
              number('patience', '早停等待树数', 0, spark ? 0 : Math.max(0, f.trees - 1))}
          </div>
          {spark ? (
            <small>Spark 森林关闭早停与置换重要性。</small>
          ) : (
            <small>
              0 表示关闭早停。开启后按验证集{binary ? '交叉熵' : '均方误差'}保留损失最低的树集合。
            </small>
          )}
          <label className="row">
            <input
              type="checkbox"
              checked={f.bootstrap}
              onChange={(e) => update({ ...f, bootstrap: e.target.checked })}
            />
            有放回抽样
          </label>
          {(!spark || f.permutation) && (
            <>
              <label className="row">
                <input
                  type="checkbox"
                  checked={f.permutation}
                  onChange={(e) => update({ ...f, permutation: e.target.checked })}
                />
                验证集置换重要性
              </label>
              <small>默认显示特征分裂增益。置换评估会对每列额外执行一次验证集预测。</small>
            </>
          )}
        </>
      )}
    </>
  )
}
