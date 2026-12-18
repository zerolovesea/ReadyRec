import { Choice } from '../../shared/Choice'
import { useState } from 'react'
import type { Config, ForestReport } from './types'

const fmt = (x: number) => x.toLocaleString('zh-CN', { maximumFractionDigits: 6 })
const percent = (x: number) => x.toLocaleString('zh-CN', { style: 'percent', maximumFractionDigits: 2 })

export function ForestSummary({ report, config }: { report: ForestReport; config: Config }) {
  const [order, sort] = useState<'gain' | 'permutation'>('gain')
  const options = config.params.forest
  if (!options) return null
  const points = report.pr ?? []
  const loss = config.params.loss === 'bce' ? '交叉熵' : '均方误差'
  const importance = [...(report.importance ?? [])].sort(
    (a, b) => (b[order] ?? 0) - (a[order] ?? 0) || a.name.localeCompare(b.name),
  )
  return (
    <section className="stack fit-forest">
      <h3>森林结构</h3>
      <p>
        保留 {report.retained} / 已拟合 {report.built} 棵树 · {report.leaves.toLocaleString()} 个叶节点
      </p>
      <small className="muted">
        单树采样 {report.samples.toLocaleString()} 行 · 分裂候选 {report.columns} 列 · 深度上限{' '}
        {options.depth} · 种子 {config.params.seed}
      </small>
      {report.retained < report.built && (
        <small>
          按验证集{loss}保留前 {report.retained} 棵。逐树曲线保留早停前的全部记录，入库版本的验证损失见
          model/valid_loss。
        </small>
      )}
      {!!importance.length && (
        <>
          <div className="row">
            <h3>特征重要性</h3>
            <span className="spacer" />
            {options.permutation && (
              <Choice
                aria-label="重要性排序"
                value={order}
                onValueChange={(choice) => sort(choice === 'gain' ? 'gain' : 'permutation')}
              >
                <option value="gain">按分裂增益</option>
                <option value="permutation">按置换损失</option>
              </Choice>
            )}
          </div>
          <small className="muted">
            分裂增益为各列贡献的训练不纯度降幅占比。
            {options.permutation ? '逐列打乱验证集后记录' + loss + '增量，负值表示打乱后损失下降。' : ''}
          </small>
          <div className="fit-importance">
            <table>
              <thead>
                <tr>
                  <th>特征</th>
                  <th>分裂增益</th>
                  {options.permutation && <th>置换损失 Δ</th>}
                </tr>
              </thead>
              <tbody>
                {importance.map((row) => (
                  <tr key={row.name}>
                    <td title={row.name}>{row.name}</td>
                    <td>
                      <div className="row fit-gain">
                        <span aria-hidden="true">
                          <i style={{ width: percentWidth(row.gain) }} />
                        </span>
                        {percent(row.gain)}
                      </div>
                    </td>
                    {options.permutation && (
                      <td>{row.permutation === undefined ? '—' : fmt(row.permutation)}</td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
      {report.cutoff !== undefined && (
        <>
          <h3>异常阈值</h3>
          <p>
            异常分 &gt; {fmt(report.cutoff)} · 训练集第 {percent(1 - options.contamination)} 分位
          </p>
          <small className="muted">
            {options.review_budget
              ? '使用二元测试标签，按异常分降序复核前 ' + options.review_budget + ' 条。'
              : '没有异常标签，仅报告分数分布与标记率。'}
          </small>
          {!!points.length && (
            <>
              <h3>测试集精确率与召回率</h3>
              <svg
                viewBox="0 0 388 164"
                role="img"
                aria-label="测试集 PR 曲线，横轴召回率，纵轴精确率"
                className="fit-pr"
              >
                {[0, 0.25, 0.5, 0.75, 1].map((q) => (
                  <g key={q}>
                    <line x1={38} x2={370} y1={136 - q * 120} y2={136 - q * 120} stroke="var(--line)" />
                    <text x={28} y={140 - q * 120} textAnchor="end">
                      {q}
                    </text>
                    <text x={38 + 332 * q} y={153} textAnchor="middle">
                      {q}
                    </text>
                  </g>
                ))}
                <polyline
                  fill="none"
                  stroke="var(--blue)"
                  strokeWidth="1.6"
                  points={points.map((p) => 38 + 332 * p.recall + ',' + (136 - 120 * p.precision)).join(' ')}
                />
                {points.map((p) => (
                  <circle
                    r="2"
                    fill="var(--blue)"
                    key={p.threshold}
                    cx={38 + 332 * p.recall}
                    cy={136 - 120 * p.precision}
                  >
                    <title>
                      阈值 {fmt(p.threshold)} · 召回率 {percent(p.recall)} · 精确率 {percent(p.precision)}
                    </title>
                  </circle>
                ))}
              </svg>
              <small className="muted">
                横轴为召回率，纵轴为精确率。曲线按阈值抽点，平均精度使用所有分数边界。
              </small>
              <details>
                <summary>查看曲线数据</summary>
                <div className="fit-importance">
                  <table>
                    <thead>
                      <tr>
                        <th>阈值 ≥</th>
                        <th>召回率</th>
                        <th>精确率</th>
                      </tr>
                    </thead>
                    <tbody>
                      {points.map((p) => (
                        <tr key={p.threshold}>
                          <td>{fmt(p.threshold)}</td>
                          <td>{percent(p.recall)}</td>
                          <td>{percent(p.precision)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </details>
            </>
          )}
        </>
      )}
    </section>
  )
}

function percentWidth(gain: number) {
  return Math.min(100, Math.max(0, 100 * gain)) + '%'
}
