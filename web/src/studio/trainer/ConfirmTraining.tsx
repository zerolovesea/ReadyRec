import { Play } from 'lucide-react'
import { Button, Modal } from '../ui'
import { algorithm } from './catalog'
import type { Plan } from './types'

type Props = {
  plan: Plan
  weight: string
  problem: string
  busy: boolean
  submit: () => void
  close: () => void
}

export function ConfirmTraining({ plan, weight, problem, busy, submit, close }: Props) {
  return (
    <Modal
      title="确认训练计划"
      close={() => {
        if (!busy) close()
      }}
    >
      <div className="pad stack fit-modal">
        <h3>
          {plan.name} · {plan.version_name}
        </h3>
        <p>
          {algorithm(plan.algorithm).name} · {plan.feature_name}
        </p>
        <div className="fit-facts">
          {Object.entries({ train: '训练样本', valid: '验证样本', test: '测试样本' }).map(([key, label]) => (
            <div key={key}>
              <small>{label}</small>
              <strong>{(plan.counts[key] || 0).toLocaleString()}</strong>
            </div>
          ))}
        </div>
        {plan.params.forest && plan.forest_budget && (
          <div className="stack">
            <strong>
              {plan.params.forest.trees} 棵树 · 深度上限 {plan.params.forest.depth} · 随机种子{' '}
              {plan.params.seed}
            </strong>
            <small className="muted">
              每树采样 {plan.forest_budget.samples.toLocaleString()} 行，每次分裂最多抽取{' '}
              {plan.forest_budget.columns} 列。树节点上限 {plan.forest_budget.nodes.toLocaleString()} 个。
            </small>
            {plan.params.forest.permutation && <small>在验证集上逐列置换，测试集不参与重要性计算。</small>}
          </div>
        )}
        {plan.params.search && (
          <p>
            按验证集 {plan.params.search.metric.toUpperCase()} 选择参数 ·{' '}
            {plan.params.search.method === 'grid' ? '网格搜索' : '随机搜索'} · 最多{' '}
            {plan.params.search.budget} 次试验
          </p>
        )}
        <p>本机 CPU · 单训练槽 · 最长 {plan.params.timeout} 秒</p>
        <p className="muted">
          {plan.task === 'recommendation'
            ? '按时间切分，未评分的物品不作为负例。'
            : plan.columns + ' 个候选特征，仅在训练分区拟合变换。'}
          {weight ? '样本权重列为 ' + weight + '。' : ''}
          {plan.task === 'selection'
            ? '提交后冻结参数与数据版本，完成后可查看筛选报告。'
            : '提交后冻结参数与数据版本，训练完成后需单独审核。'}
        </p>
        {problem && (
          <p role="alert" className="danger">
            {problem}
          </p>
        )}
        <div className="row">
          <span className="spacer" />
          <Button disabled={busy} onClick={close}>
            返回修改
          </Button>
          <Button primary busy={busy} onClick={submit}>
            <Play size={15} />
            开始训练
          </Button>
        </div>
      </div>
    </Modal>
  )
}
