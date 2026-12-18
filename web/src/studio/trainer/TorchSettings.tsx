import { Choice } from '../../shared/Choice'
import type { FeatureVersion } from '../data/types'
import { Field } from '../ui'
import { architecture, isTorch, secondaryEligible, type TorchParams } from './torch'
import type { Config, Params } from './types'

type Props = {
  linked?: boolean
  intermediate?: boolean
  config: Config
  feature: FeatureVersion
  versions: FeatureVersion[]
  update: (delta: Partial<Params>) => void
}

export function TorchSettings({
  config,
  feature,
  versions,
  update,
  linked = false,
  intermediate = false,
}: Props) {
  const { params: p, algorithm: key } = config
  const t = p.torch
  if (!t || !isTorch(key)) return null
  const m = architecture(key)
  const secondaries = m.secondary ? versions.filter((candidate) => secondaryEligible(feature, candidate)) : []
  const edit = (delta: Partial<TorchParams>) => update({ torch: { ...t, ...delta } })
  const field = (
    k: keyof (Params & TorchParams),
    label: string,
    min: number,
    max: number,
    step: number | 'any' = 1,
    hint?: string,
  ) => {
    const value = Number(k in t ? t[k as keyof TorchParams] : p[k as keyof Params])
    return (
      <Field label={label} hint={hint}>
        <input
          data-fit-key={k}
          type="number"
          required
          value={Number.isFinite(value) ? value : ''}
          min={min}
          max={max}
          step={step}
          onChange={(e) => (k in t ? edit : update)({ [k]: e.target.valueAsNumber })}
        />
      </Field>
    )
  }
  return (
    <>
      {m.secondary && (
        <>
          <Field
            label="次目标标签版本"
            hint={
              secondaries.length
                ? '使用主版本的特征列。次目标仅提供标签。'
                : '请在特征工程中更改标签字段或阈值，保持快照和样本切分一致后另存版本。'
            }
          >
            <Choice
              data-fit-key="secondary_version"
              value={t.secondary_version}
              required
              onValueChange={(choice) => edit({ secondary_version: choice })}
            >
              <option value="">选择另一个二元标签</option>
              {secondaries.map((v) => (
                <option key={v.id} value={v.id}>
                  {v.name} · {v.recipe.label} ≥ {v.recipe.threshold ?? 0}
                </option>
              ))}
            </Choice>
          </Field>
          <div className="fit-pair">
            {field('secondary_weight', '次目标损失权重', 0.01, 10, 'any')}
            {field('utility', '次目标融合权重', 0, 1, 'any')}
          </div>
          <small>排序时使用两项目标概率的加权平均。次目标融合权重为 1 时，仅使用次目标概率。</small>
        </>
      )}
      {m.scene && (
        <Field label="场景字段" hint="正权重训练样本需含 2 至 64 个离散值，按主体最新场景输出。">
          <Choice
            required
            data-fit-key="scene_index"
            value={t.scene_index < 0 ? '' : t.scene_index}
            onValueChange={(choice) => edit({ scene_index: choice === '' ? -1 : +choice })}
          >
            <option value="">选择离散场景列</option>
            {feature.columns?.map((column, i) => (
              <option value={i} key={column}>
                {column}
              </option>
            ))}
          </Choice>
        </Field>
      )}
      <div className="fit-pair" id="fit-evaluate">
        {field('epochs', '训练轮数 Epoch', 1, 100)}
        {field('batch_size', '批大小 Batch', 16, 1024)}
      </div>
      <div className="fit-pair">
        <Field label="优化器">
          <Choice
            value={t.optimizer}
            onValueChange={(choice) => edit({ optimizer: choice as TorchParams['optimizer'] })}
          >
            <option value="adamw">AdamW</option>
            <option value="adam">Adam</option>
            <option value="sgd">SGD</option>
          </Choice>
        </Field>
        {field('learning_rate', '学习率', 0.000001, 1, 'any')}
      </div>
      <label className="row">
        <input type="checkbox" checked={t.amp} onChange={(e) => edit({ amp: e.target.checked })} />
        自动混合精度 AMP
      </label>
      <details open>
        <summary>网络结构</summary>
        <div className="stack">
          <div className="fit-pair">
            {m.recommendation && field('embedding_dim', '嵌入维度', 4, 128)}
            {field('dropout', 'Dropout', 0, 0.8, 'any')}
            {m.attention && field('heads', '注意力头数', 1, 8)}
            {(m.attention || key === 'torch_dcn' || key === 'torch_wukong') &&
              field(
                'layers',
                key === 'torch_wukong' ? '交互块层数' : m.attention ? '注意力层数' : '交叉层数',
                1,
                4,
              )}
            {m.experts &&
              field('experts', '专家数量', 2, 8, 1, key === 'torch_mmoe' ? undefined : '每组专家的数量。')}
            {m.temperature && field('temperature', '温度系数', 0.01, 10, 'any')}
            {m.sequence && field('sequence_length', '序列长度', 2, 100)}
            {key === 'torch_hgru' && field('session_gap_minutes', '间隔（分钟）', 1, 1440)}
          </div>
          {m.hidden && p.hidden && (
            <>
              <Field label="隐藏层数" hint="每层 2 至 256 个单元。">
                <Choice
                  value={p.hidden.length}
                  onValueChange={(choice) =>
                    update({
                      hidden: Array.from({ length: +choice }, (_, i) => p.hidden?.[i] ?? [64, 32, 16][i]),
                    })
                  }
                >
                  {[1, 2, 3].map((n) => (
                    <option key={n} value={n}>
                      {n} 层
                    </option>
                  ))}
                </Choice>
              </Field>
              <div className="fit-pair">
                {p.hidden.map((v, i) => (
                  <Field key={i} label={'第 ' + (i + 1) + ' 层宽度'}>
                    <input
                      type="number"
                      required
                      min={2}
                      max={256}
                      data-fit-key={`hidden-${i}`}
                      value={Number.isFinite(v) ? v : ''}
                      onChange={(e) =>
                        update({
                          hidden: p.hidden?.map((width, j) => (i === j ? e.target.valueAsNumber : width)),
                        })
                      }
                    />
                  </Field>
                ))}
              </div>
            </>
          )}
        </div>
      </details>
      <details open>
        <summary>损失与采样</summary>
        <div className="stack">
          <Field label="损失函数">
            {m.regression ? (
              <Choice
                data-fit-key="loss"
                value={p.loss}
                onValueChange={(choice) => update({ loss: choice, huber: choice === 'huber' ? 1 : 0 })}
              >
                <option value="mse">均方误差 MSE</option>
                <option value="mae">绝对误差 MAE</option>
                <option value="huber">Huber</option>
              </Choice>
            ) : (
              <input
                readOnly
                value={
                  key === 'torch_generative'
                    ? 'BPR + 辅助交叉熵 CE'
                    : m.retrieval
                      ? '成对排序损失 BPR'
                      : '带权二元交叉熵 BCE'
                }
              />
            )}
          </Field>
          {p.loss === 'huber' && field('huber', 'Huber 转折点', 0.000001, 100000, 'any')}
          {m.retrieval ? (
            <>
              <Field label="负采样策略">
                <Choice
                  value={t.sampling}
                  onValueChange={(choice) => edit({ sampling: choice as TorchParams['sampling'] })}
                >
                  <option value="uniform">均匀采样</option>
                  <option value="popular">按热度采样</option>
                </Choice>
              </Field>
              {field('negative_ratio', '每个正例的负例数', 1, 4)}
            </>
          ) : (
            !m.regression && (
              <>
                <div className="fit-pair">
                  {field('positive_weight', '正类权重', 0.000001, 1000, 'any')}
                  {field('threshold', '分类阈值', 0.000001, 0.999999, 'any')}
                </div>
                {field(
                  'negative_ratio',
                  '每个正例最多保留的负例数',
                  0,
                  100,
                  1,
                  '仅对已观测的训练负例采样，0 表示全部保留。',
                )}
              </>
            )
          )}
          {feature.recipe.weight && <small>样本权重来自 {feature.recipe.weight}</small>}
        </div>
      </details>
      <details>
        <summary>学习率调度与早停</summary>
        <div className="stack">
          <Field label="学习率调度">
            <Choice
              value={t.scheduler}
              onValueChange={(choice) => edit({ scheduler: choice as TorchParams['scheduler'] })}
            >
              <option value="none">固定学习率</option>
              <option value="cosine">余弦退火</option>
              <option value="plateau">验证损失停滞时降低</option>
            </Choice>
          </Field>
          <div className="fit-pair">
            {field('l2', '权重衰减', 0, 10, 'any')}
            {field('clip', '梯度裁剪', 0, 10, 'any')}
            {field('patience', '早停耐心轮数', 0, 100)}
            {field('tolerance', '最小改善量', 0, 1, 'any')}
          </div>
          <small>按验证损失选择最佳检查点。早停轮数或梯度裁剪设为 0 可关闭对应功能。</small>
          {field('seed', '随机种子', 0, 2147483647)}
        </div>
      </details>
      {m.recommendation && (
        <details open>
          <summary>推荐输出</summary>
          <div className="stack">
            <div className="fit-pair">
              {field('top_k', intermediate ? '评估 Top K' : '返回数量 Top K', 1, 20)}
              {field('group_limit', intermediate ? '评估每类上限' : '每类上限', 1, 20)}
            </div>
            {field(
              'pool',
              '候选池大小',
              p.top_k,
              100,
              1,
              linked
                ? '编排推理时只对上游候选打分。'
                : m.retrieval
                  ? '从全目录检索候选。'
                  : '使用热门与内容候选进行精排。',
            )}
            {!feature.recipe.group && <small>当前特征未设置分组，本次不限制每类数量。</small>}
          </div>
        </details>
      )}
      {field('timeout', '最长运行时间（秒）', 60, 3600, 1, '请为 Spark 特征处理和 GPU 训练预留足够时间。')}
    </>
  )
}
