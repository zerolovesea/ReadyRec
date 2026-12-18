import { describe, expect, it } from 'vitest'
import { workflowSteps } from './Workflow'

const data = { id: 'snap-a', name: 'ratings', size: 2 }
const features = { id: 'fv-a', name: '评分特征', size: 12 }
const local = { id: 'run-a', name: '评分预测', engine: 'local', state: 'succeeded' }
const release = { id: 'release-a', name: '推荐服务', state: 'active' }
const hive = { ...features, id: 'fv-hive', hive: true }
const spark = { id: 'job-a', name: '集群预测', engine: 'spark', kind: 'linear' }

describe('项目工作流', () => {
  it('新项目从数据接入开始，配置特征时沿用当前快照', () => {
    const start = workflowSteps({})
    expect(start.every((step) => !step.complete)).toBe(true)
    expect(start[0].target).toEqual(['data', 'connect'])

    const [source, feature] = workflowSteps({ data })
    expect(source).toMatchObject({ complete: true, target: ['data', data.id] })
    expect(feature).toMatchObject({ complete: false, target: ['features', data.id] })
  })

  it('存在未关联的表时回到数据画布，已有特征版本则沿用已确认的输入', () => {
    const partial = { ...data, unlinked: 1 }
    expect(workflowSteps({ data: partial })[0]).toMatchObject({ complete: false, target: ['data', data.id] })
    expect(workflowSteps({ data: partial, features })[0].complete).toBe(true)
  })

  it('特征版本决定训练入口，本机完成训练后按模型编号查看实验、审批和部署', () => {
    const steps = workflowSteps({ data, features })
    expect(steps[1]).toMatchObject({ complete: true, target: ['features', features.id] })
    expect(steps[2]).toMatchObject({ complete: false, target: ['models', features.id] })

    const trained = workflowSteps({ data, features, model: local })
    expect(trained[2]).toMatchObject({ complete: true, target: ['experiments', local.id] })
    expect(trained[3]).toMatchObject({ complete: false, target: ['versions', local.id] })

    const approved = workflowSteps({ data, features, model: { ...local, approved: true } })
    expect(approved[3].complete).toBe(true)
    expect(approved[4]).toMatchObject({ complete: false, target: ['deploy', local.id] })
  })

  it.each(['running', 'cancelled', 'failed'])('本机任务 %s 时不能跳过训练或审批', (state) => {
    const steps = workflowSteps({ data, features, model: { ...local, state, approved: true } })
    expect(steps.map((step) => step.complete)).toEqual([true, true, false, false, false])
    expect(steps[2].target).toEqual(['experiments', local.id])
  })

  it('离线发布需实际交付才完成，交付后引导下载并查看回执', () => {
    const input = { data, features, model: { ...local, approved: true } }
    const offline = workflowSteps({ ...input, release })[4]
    expect(offline).toMatchObject({ complete: false, target: ['deploy', release.id] })
    expect(offline.description).toContain('离线交付')
    expect(offline.detail).toContain('文件待交付')
    const done = workflowSteps({ ...input, release: { ...release, delivered: true } })[4]
    expect(done).toMatchObject({ complete: true, target: ['deploy', release.id] })
    expect(done.description).toContain('下载文件')
    expect(done.description).toContain('交付回执')
    expect(done.description).not.toMatch(/HTTP|点击「交付文件」/)
  })

  it('在线查询生效后即可使用，生成文件后同时显示两种交付方式', () => {
    const input = { data, features, model: { ...local, approved: true } }
    const online = workflowSteps({ ...input, release: { ...release, online: true } })[4]
    expect(online.complete).toBe(true)
    expect(online.description).toContain('HTTP')
    expect(online.description).not.toContain('已生成')
    const both = workflowSteps({ ...input, release: { ...release, online: true, delivered: true } })[4]
    expect(both.complete).toBe(true)
    expect(both.description).toContain('HTTP')
    expect(both.description).toContain('下载文件')
  })

  it.each([
    ['draft', '草稿'],
    ['validated', '预检通过'],
    ['pending', '待审核'],
    ['approved', '等待发布'],
    ['paused', '已暂停'],
    ['rejected', '已驳回'],
    ['retired', '历史版本'],
    ['invalidated', '已失效'],
  ])('发布状态为 %s 时忽略旧回执，仍打开对应的发布详情', (state, label) => {
    const step = workflowSteps({
      data,
      features,
      model: { ...local, approved: true },
      release: { ...release, state, delivered: true, online: true },
    })[4]
    expect(step).toMatchObject({ complete: false, target: ['deploy', release.id] })
    expect(step.detail).toContain(label)
    expect(step.description).not.toMatch(/接口已启用|点击「交付文件」|文件已生成/)
    if (state === 'paused') expect(step.description).toContain('恢复后需重新交付文件')
  })

  it('Hive 特征进入集群训练，审批与交付始终返回原任务', () => {
    const training = workflowSteps({ data, features: hive })[2]
    expect(training.target).toEqual(['spark', 'graph-feature-fv-hive'])
    const steps = workflowSteps({ data, features: hive, model: { ...spark, state: 'trained' } })
    for (const step of steps.slice(2)) expect(step.target).toEqual(['spark', 'graph-job-a'])
    expect(steps[4].title).toContain('Hive')
  })

  it.each([
    ['training', false, false, false],
    ['failed', false, false, false],
    ['trained', true, false, false],
    ['approved', true, true, false],
    ['predicting', true, true, false],
    ['predicted', true, true, false],
    ['published', true, true, false],
    ['writing', true, true, false],
    ['checking', true, true, false],
    ['delivered', true, true, true],
  ] as const)('集群任务 %s 对应训练、审批和交付进度', (state, trained, approved, delivered) => {
    const steps = workflowSteps({ data, features: hive, model: { ...spark, state } })
    expect(steps.slice(2).map((step) => step.complete)).toEqual([trained, approved, delivered])
  })

  it.each([
    ['selection', { ...local, approved: true }, features, ['features', features.id]],
    ['variance', { ...spark, state: 'trained' }, hive, ['features', hive.id]],
    ['correlation', { ...spark, state: 'trained' }, hive, ['features', hive.id]],
  ] as const)('%s 只做特征筛选，引导用户根据报告调整特征', (kind, model, features, target) => {
    const steps = workflowSteps({ data, features, model: { ...model, kind } })
    expect(steps[2].complete).toBe(true)
    expect(steps[3]).toMatchObject({ complete: false, action: '调整特征', target })
    expect(steps[4].complete).toBe(false)
  })
})
