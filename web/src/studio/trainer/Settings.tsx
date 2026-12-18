import { Choice } from '../../shared/Choice'
import type { FeatureVersion } from '../data/types'
import { Field } from '../ui'
import { ForestSettings } from './ForestSettings'
import { SearchSettings } from './SearchSettings'
import type { Config, Params, ForestOptions } from './types'
import { algorithm, routeKeys, branchChange } from './catalog'

type Props = {
  spark?: boolean
  linked?: boolean
  intermediate?: boolean
  config: Config
  feature: FeatureVersion
  update: (delta: Partial<Params>) => void
}
export function Settings({
  config,
  feature,
  update,
  spark = false,
  linked = false,
  intermediate = false,
}: Props) {
  const p = config.params
  const alg = algorithm(config.algorithm)
  const binary = alg.task === 'classification' || ['rank_lr', 'rank_fm', 'rank_mlp'].includes(alg.key)
  const rec = alg.task === 'recommendation'
  const regression = alg.task === 'regression'
  const selection = alg.task === 'selection'
  const numeric = (
    key: keyof Params,
    label: string,
    min: number,
    max: number,
    step: number | 'any' = 1,
    hint?: string,
  ) => (
    <Field label={label} hint={hint}>
      <input
        data-fit-key={key}
        type="number"
        min={min}
        max={max}
        step={step}
        required
        disabled={!!p.search && (key === 'learning_rate' || key === 'l2')}
        value={Number.isNaN(p[key]) ? '' : Number(p[key])}
        onChange={(e) => update({ [key]: e.target.valueAsNumber })}
      />
    </Field>
  )
  const poolMax = alg.key === 'popular' ? 30 : alg.key === 'content' ? 50 : 100
  return (
    <>
      {rec && (
        <>
          {p.routes.length > 0 && (
            <div className="fit-checks" id="fit-routes" tabIndex={-1}>
              <strong>{linked ? '独立评估的召回路径' : '召回路径'}</strong>
              {routeKeys.map((key) => {
                const enabled = p.routes.includes(key)
                const change = branchChange(feature, p.routes, key, !enabled)
                return (
                  <label key={key} title={change.reason}>
                    <input
                      type="checkbox"
                      checked={enabled}
                      disabled={!!change.reason}
                      onChange={() => {
                        if (change.routes) update({ routes: change.routes })
                      }}
                    />
                    {algorithm(key).name}
                  </label>
                )
              })}
              <small>
                {linked
                  ? '至少保留两路。编排推理时使用画布传入的候选。'
                  : '至少保留两路。可在左侧切换为单路训练。'}
              </small>
            </div>
          )}
          <div id="fit-evaluate" className="fit-pair">
            {numeric('top_k', intermediate ? '评估 Top K' : '返回数量 Top K', 1, 20)}
            {numeric('group_limit', intermediate ? '评估每类上限' : '每类上限', 1, 20)}
          </div>
          {!feature.recipe.group && <small>当前特征没有分组字段，每类上限不会限制本次推荐。</small>}
          {numeric('pool', '候选池大小', p.top_k, poolMax, 1, '最多 ' + poolMax + ' 个候选，排除已见物品。')}
        </>
      )}
      {alg.key === 'kmeans' && (
        <>
          <div className="fit-pair">
            {numeric('clusters', '簇数', 2, 32)}
            {numeric('epochs', '最多迭代', 1, 200)}
          </div>
          {numeric('tolerance', '收敛容差', 0, 1, 'any')}
          {numeric('seed', '初始化种子', 0, 2147483647)}
        </>
      )}
      {p.forest && (
        <ForestSettings
          spark={spark}
          options={p.forest}
          anomaly={alg.task === 'anomaly'}
          binary={feature.label_kind === 'binary'}
          update={(value: ForestOptions) => update({ forest: value })}
        />
      )}
      {p.forest && numeric('seed', '采样种子', 0, 2147483647)}
      {!p.forest && (binary || regression) && (
        <>
          {p.hidden && (
            <>
              <Field label="隐藏层数" hint="ReLU 激活，每层 2 至 128 个单元。">
                <Choice
                  value={p.hidden.length}
                  onValueChange={(choice) =>
                    update({
                      hidden: Array.from({ length: +choice }, (_, i) => p.hidden?.[i] ?? [32, 16, 8][i]),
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
                {p.hidden.map((n, i) => (
                  <Field key={i} label={'第 ' + (i + 1) + ' 层宽度'}>
                    <input
                      type="number"
                      min={2}
                      max={128}
                      step={1}
                      required
                      data-fit-key={`hidden-${i}`}
                      value={Number.isFinite(n) ? n : ''}
                      onChange={(e) =>
                        update({ hidden: p.hidden?.map((v, k) => (i === k ? e.target.valueAsNumber : v)) })
                      }
                    />
                  </Field>
                ))}
              </div>
            </>
          )}
          {['fm', 'rank_fm'].includes(alg.key) && numeric('factors', '隐因子维数', 1, 16)}
          <Field label="损失函数">
            {binary ? (
              <input readOnly value="带权二元交叉熵" />
            ) : (
              <Choice
                data-fit-key="loss"
                value={p.loss}
                onValueChange={(choice) => update({ loss: choice, huber: choice === 'huber' ? 1 : 0 })}
              >
                <option value="mse">均方误差 MSE</option>
                <option value="mae">绝对误差 MAE</option>
                <option value="huber">Huber</option>
              </Choice>
            )}
          </Field>
          {p.loss === 'huber' && numeric('huber', 'Huber 转折点', 0.000001, 100000, 'any')}
          <div className="fit-pair">
            {numeric('epochs', '最多迭代', 1, spark ? 200 : 500)}
            {numeric('learning_rate', '学习率', 0.000001, 1, 'any')}
          </div>
          <details>
            <summary>优化参数</summary>
            <div className="stack">
              <div className="fit-pair">
                {numeric('l2', 'L2 正则化', 0, 10, 'any')}
                {numeric('tolerance', '收敛容差', 0, 1, 'any')}
              </div>
              {binary && numeric('seed', '采样种子', 0, 2147483647)}
              <label className="row">
                <input
                  type="checkbox"
                  data-fit-key="intercept"
                  checked={p.intercept}
                  onChange={(e) => update({ intercept: e.target.checked })}
                />
                拟合截距
              </label>
            </div>
          </details>
          {(!spark || p.search) && <SearchSettings config={config} update={update} />}
        </>
      )}
      {binary && (
        <>
          <div className="fit-pair">
            {numeric('positive_weight', '正类权重', 0.000001, 1000, 'any')}
            {rec ? (
              <small>按预测概率排序，不使用分类阈值过滤。</small>
            ) : (
              numeric('threshold', '分类阈值', 0.000001, 0.999999, 'any')
            )}
          </div>
          {numeric(
            'negative_ratio',
            '每个正例最多保留的负例数',
            0,
            100,
            1,
            '0 表示保留全部已观测负例，仅对训练分区采样。',
          )}
        </>
      )}
      {(!spark || p.selector) && !rec && !selection && alg.task !== 'clustering' && (
        <Field label="输入特征筛选">
          <Choice
            id="fit-routes"
            value={p.selector}
            onValueChange={(choice) =>
              update({
                selector: choice,
                correlation: choice === 'correlation' ? 0.95 : 0,
                variance: 0,
              })
            }
          >
            <option value="">使用全部特征</option>
            <option value="variance">方差筛选</option>
            <option value="correlation">方差和相关性筛选</option>
          </Choice>
        </Field>
      )}
      {(selection || p.selector) && numeric('variance', '方差下限', 0, Number.MAX_VALUE, 'any')}
      {(alg.key === 'correlation' || p.selector === 'correlation') &&
        numeric('correlation', '绝对相关系数上限', 0.000001, 1, 'any')}
      {spark ? (
        numeric('timeout', '最长运行时间（秒）', 60, 3600, 1, '含集群排队时间，至少 60 秒，建议预留 900 秒。')
      ) : (
        <details>
          <summary>运行时限</summary>
          <div className="stack">{numeric('timeout', '最长运行时间（秒）', 1, 3600)}</div>
        </details>
      )}
    </>
  )
}
