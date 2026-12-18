import { ArrowRight, ArrowUpRight } from 'lucide-react'

/** 官网的三个等距投影部件。步骤只说明操作顺序，不表示任务已经执行。 */
export function Sequence({ batch, start }: { batch: boolean; start?: (stage: number) => void }) {
  const labels = batch
    ? ['准备课程数据', '训练与评估', '批推与交付']
    : ['连接与清洗', '选择推荐依据', '核对与发布']
  return (
    <div className="sequence" key={String(batch)}>
      {labels.map((label, i) => {
        const content = (
          <>
            <img src={'/process-' + i + '.svg'} alt="" width="198" height="172" />
            <span>
              {label}
              {start && <ArrowUpRight size={14} />}
            </span>
          </>
        )
        return (
          <div key={label} className="station">
            {i > 0 && (
              <div className="wire">
                <ArrowRight size={14} />
              </div>
            )}
            {start ? (
              <button onClick={() => start(i)} className="quiet">
                {content}
              </button>
            ) : (
              <div>{content}</div>
            )}
          </div>
        )
      })}
    </div>
  )
}
