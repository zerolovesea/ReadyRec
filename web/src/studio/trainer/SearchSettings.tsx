import { Choice } from '../../shared/Choice'
import { Plus, Minus } from 'lucide-react'
import { Field, Button, IconButton } from '../ui'
import type { Config, Params, SearchSpec } from './types'

export function SearchSettings({
  config,
  update,
}: {
  config: Config
  update: (delta: Partial<Params>) => void
}) {
  const s = config.params.search
  const regression = config.algorithm === 'linear'
  const count = s ? s.rates.length * s.penalties.length : 0
  function edit(delta: Partial<SearchSpec>) {
    if (s) update({ search: { ...s, ...delta } })
  }
  function values(key: 'rates' | 'penalties', label: string) {
    if (!s) return
    const choices = s[key]
    return (
      <div className="stack">
        <strong>{label}</strong>
        {choices.map((value, i) => (
          <div key={i} className="row">
            <input
              type="number"
              aria-label={label + ' ' + (i + 1)}
              value={Number.isNaN(value) ? '' : value}
              required
              min={key === 'rates' ? 0.000001 : 0}
              max={key === 'rates' ? 1 : 10}
              step="any"
              style={{ flex: 1 }}
              onChange={(e) => edit({ [key]: choices.map((n, j) => (j === i ? e.target.valueAsNumber : n)) })}
            />
            <IconButton
              disabled={choices.length <= 1}
              label={'移除' + label + ' ' + (i + 1)}
              onClick={() => edit({ [key]: choices.filter((_, j) => i !== j) })}
            >
              <Minus size={15} />
            </IconButton>
          </div>
        ))}
        <Button
          disabled={choices.length >= 8}
          onClick={() =>
            edit({
              [key]: [
                ...choices,
                [0.01, 0.02, 0.005, 0.03, 0.06, 0.07, 0.02, 0.04, 0.09].find((n) => !choices.includes(n)) ??
                  0.025,
              ],
            })
          }
        >
          <Plus size={14} />
          添加候选
        </Button>
      </div>
    )
  }
  return (
    <div className="stack">
      <Field label="超参数搜索">
        <Choice
          value={s?.method || ''}
          onValueChange={(choice) => {
            if (!choice) {
              update({ search: undefined })
              return
            }
            const method = choice === 'grid' ? 'grid' : 'random'
            update({
              search: s
                ? { ...s, method }
                : { method, metric: 'loss', budget: 4, seed: 42, rates: [0.05, 0.1], penalties: [0, 0.001] },
            })
          }}
        >
          <option value="">单次训练</option>
          <option value="grid">网格搜索</option>
          <option value="random">随机搜索</option>
        </Choice>
      </Field>
      {s && (
        <>
          <Field label="验证指标">
            <Choice
              value={s.metric}
              onValueChange={(choice) => edit({ metric: choice as SearchSpec['metric'] })}
            >
              <option value="loss">损失最小</option>
              {regression ? <option value="rmse">RMSE 最小</option> : <option value="auc">AUC 最大</option>}
            </Choice>
          </Field>
          <div className="fit-pair">
            <Field label="试验上限">
              <input
                value={Number.isNaN(s.budget) ? '' : s.budget}
                type="number"
                required
                min={1}
                max={8}
                onChange={(e) => edit({ budget: e.target.valueAsNumber })}
              />
            </Field>
            {s.method === 'random' && (
              <Field label="抽样种子">
                <input
                  value={Number.isNaN(s.seed) ? '' : s.seed}
                  type="number"
                  required
                  min={0}
                  max={2147483647}
                  onChange={(e) => edit({ seed: e.target.valueAsNumber })}
                />
              </Field>
            )}
          </div>
          {values('rates', '学习率候选')}
          {values('penalties', 'L2 候选')}
          <small className={s.method === 'grid' && count > s.budget ? 'danger' : ''}>
            共 {count} 组参数。
            {s.method === 'grid' && count > s.budget
              ? '超出预算，请减少组合。'
              : '串行验证，所有试验共用训练时限。'}
          </small>
        </>
      )}
    </div>
  )
}
