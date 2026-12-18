import { Choice } from '../../shared/Choice'
import { useState } from 'react'
import { Download } from 'lucide-react'
import { Button } from '../ui'
import { fields, samplesCsv } from './samples'
import { MeasureBars } from './Metrics'
import { caption, display, raw } from './measures'
import { quantity, type Job } from './model'
const labels = ['热门', '内容', '学习精排']
export function Capacity({ job }: { job: Pick<Job, 'benchmarks'> }) {
  const [metric, select] = useState('total_ms')
  const [stat, choose] = useState(1)
  const records = job.benchmarks ?? []
  function download() {
    const url = URL.createObjectURL(new Blob([samplesCsv(records)], { type: 'text/csv;charset=utf-8' }))
    const link = document.createElement('a')
    link.href = url
    link.download = 'readyrec-spark-' + records.length + '-of-27.csv'
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  const groups = [100000, 1000000, 1800000].flatMap((size) =>
    labels.map((label, index) => {
      const series = records.filter(
        (r) => r.rows === size && r.algorithm === index && Number.isFinite(r[metric]),
      )
      const values = series.map((r) => r[metric]).sort((x, y) => x - y)
      const complete = series.length === 3 && [1, 2, 3].every((i) => series.some((r) => r.round === i))
      return { size, index, label, rounds: series.length, values: complete ? values : [] }
    }),
  )
  const canPlot = groups.some((g) => g.values.length > 0)
  const title = '容量验收 · 已返回 ' + records.length + ' / 27 轮'
  return (
    <div className="stack">
      <h3>{title}</h3>
      <small>
        同一个 Spark 应用串行测试 10 万、100 万和 180
        万行。每组完成三轮后显示统计值。总耗时包含特征、训练和推理，不含排队、应用启动和 Hive 交付。
      </small>
      {records.length > 0 && (
        <>
          <div className="row sg-controls">
            <Choice aria-label="容量指标" value={metric} onValueChange={select}>
              {fields.map((k) => (
                <option key={k} value={k}>
                  {caption(k)}
                </option>
              ))}
            </Choice>
            <Choice aria-label="容量统计方式" value={stat} onValueChange={(choice) => choose(+choice)}>
              <option value={1}>三轮中位数</option>
              <option value={2}>三轮最大值</option>
              <option value={0}>三轮最小值</option>
            </Choice>
            <span className="spacer" />
            <Button onClick={download} title="导出已收到的逐轮数值，时间用毫秒、内存用字节">
              <Download />
              导出记录
            </Button>
          </div>
          {canPlot ? (
            <MeasureBars
              metric={metric}
              rows={groups.map(({ size, label, index, values }) => ({
                label: size / 10000 + ' 万行 · ' + label,
                value: values[stat],
                color: index,
              }))}
            />
          ) : (
            <small>没有完整的三轮测量值</small>
          )}
          <div className="sg-table" aria-label="容量汇总" role="region" tabIndex={0}>
            <table>
              <thead>
                <tr>
                  <th>输入量</th>
                  <th>算法</th>
                  <th>有效轮次</th>
                  <th>{caption(metric)} · 中位数</th>
                  <th>最大值</th>
                </tr>
              </thead>
              <tbody>
                {groups.map(({ size, label, index, values, rounds }) => (
                  <tr key={size + '-' + index}>
                    <td>{quantity(size)}</td>
                    <td>{label}</td>
                    <td>{rounds}</td>
                    {[1, 2].map((i) => (
                      <td key={i} title={values.length ? raw(metric, values[i]) : undefined}>
                        {display(metric, values[i])}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <h3>各轮原始数据</h3>
          <div className="sg-table" aria-label="原始容量记录" role="region" tabIndex={0}>
            <table>
              <thead>
                <tr>
                  <th>输入量</th>
                  <th>算法</th>
                  <th>轮次</th>
                  {fields.map((k) => (
                    <th key={k}>
                      {caption(k)}
                      {k.endsWith('_bytes') ? ' · B' : k.endsWith('_ms') ? ' · ms' : ''}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {records.map((r, i) => (
                  <tr key={i}>
                    <td>{quantity(r.rows)}</td>
                    <td>{labels[r.algorithm]}</td>
                    <td>{r.round}</td>
                    {fields.map((k) => (
                      <td key={k}>{r[k] ?? '—'}</td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </div>
  )
}
