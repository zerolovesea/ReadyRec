import { Course } from '../../api/check-v2'
import type { V2 } from '../../api/client'
import { configure, defaults, type Strategy } from './strategy'

type Profile = V2['SparkWorkspace']
/** 只有这两个字段能够从外部文件进入当前任务草稿。 */
export type Imported = { name: string; settings: Strategy }

/** 与课程任务契约的稳定标识一致，中文展示名不直接作为调度键。 */
export function validName(name: string) {
  return /^[a-zA-Z0-9_.-]{1,128}$/.test(name)
}

/** 选择可供外部定时器使用的初始模板名。 */
export function suggestedName(profile: Profile) {
  return validName(profile.name) ? profile.name : 'course_home_' + profile.business_date.replaceAll('-', '')
}

/** 逐字段重建允许保存的课程任务，保留登记的占位数据集。不会导出工作区或会话对象。 */
export function createTask(profile: Profile, { name, settings }: Imported): V2['Course'] {
  const { source, features, samples, execution } = profile.prepare
  const task = {
    name,
    scene: 'home',
    goal: 'next_unseen_study',
    top_k: settings.top_k,
    source,
    features,
    samples,
    execution,
    model_plan: configure(profile.plan, settings),
    schedule: {
      zone: 'Asia/Shanghai',
      refresh_at: '02:00',
      features: 'after_refresh',
      fit: 'daily',
      score: 'after_features_and_model',
      publish: 'manual',
      deliver: 'after_publish',
    },
    output: { sink_id: profile.sink_id, business_date: profile.business_date, by: 'subject', mode: 'append' },
  }
  if (!validName(name) || !Course(task))
    throw new Error('当前配置不符合课程任务模板规范，请核对任务名和登记配置。')
  return task
}

// JSON.parse 会覆盖同名成员。语法通过后再检查键名，识别转义后重复的键，忽略字符串里的标点。
function parse(text: string): unknown {
  const invalid = new Error('请使用完整的 UTF-8 JSON 任务模板，不能包含重复字段。')
  let data: unknown
  try {
    data = JSON.parse(text)
  } catch {
    throw invalid
  }
  const stack: Set<string>[] = []
  for (const [part] of text.matchAll(/"(?:[^"\\]|\\.)*"\s*:?|[[\]{}]/gu)) {
    if (part === '{' || part === '[') {
      if (stack.length >= 64) throw invalid
      stack.push(new Set<string>())
    } else if (part === '}' || part === ']') stack.pop()
    else if (part.endsWith(':')) {
      const key: string = JSON.parse(part.slice(0, -1))
      const keys = stack.at(-1)
      if (!keys || keys.has(key)) throw invalid
      keys.add(key)
    }
  }
  return data
}

// JSON 成员顺序不影响兼容性，数组顺序和对象键集合必须完全相同。
function same(left: unknown, right: unknown): boolean {
  if (left === right) return true
  if (
    !left ||
    !right ||
    typeof left !== 'object' ||
    typeof right !== 'object' ||
    Array.isArray(left) !== Array.isArray(right)
  )
    return false
  return (
    Object.keys(left).length === Object.keys(right).length &&
    Object.entries(left).every(
      ([key, value]) => Object.hasOwn(right, key) && same(value, Reflect.get(right, key)),
    )
  )
}

/** 先验证契约，再从登记计划重新编译并逐字段比对。异常只说明原因，不回显文件内容。 */
export function readTask(profile: Profile, text: string): Imported {
  const value = parse(text)
  if (!Course(value)) throw new Error('任务模板缺少必填字段或格式不正确，请检查课程任务和模型计划。')
  const {
    model_plan: {
      scenes: { home },
      history,
    },
    top_k,
    name,
  } = value
  const mismatch = new Error('模板与当前工作区不兼容。请核对批次、业务日、数据源、场景、执行计划和接收目标。')
  if (
    value.scene !== 'home' ||
    !home?.recall_limits ||
    home.max_per_group === undefined ||
    home.fallback_limit === undefined
  )
    throw mismatch
  const { recall, recall_limits: counts, max_per_group, pool_size, fallback_limit } = home
  const algorithm =
    recall.length === 2
      ? 'hybrid'
      : recall[0] === 'content'
        ? 'content'
        : recall[0] === 'popular'
          ? 'popular'
          : 'item_cf'
  const settings: Strategy = {
    ...defaults(profile),
    algorithm,
    top_k,
    max_per_group,
    pool_size,
    fallback_limit,
    max_sessions: history.max_sessions,
    max_items: history.max_items,
  }
  if (algorithm === 'hybrid' || algorithm === 'item_cf') settings.cf_limit = counts[0]
  if (algorithm === 'hybrid' || algorithm === 'content')
    settings.content_limit = counts[algorithm === 'hybrid' ? 1 : 0]
  const preview = { name, settings }
  if (!same(value, createTask(profile, preview))) throw mismatch
  return preview
}

/** 只读有界的本地文件，不把原文或文件名发送给服务端。 */
export async function importTask(profile: Profile, file: File) {
  if (file.size > 1024 * 1024) throw new Error('任务模板不能超过 1 MiB。')
  let text: string
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer())
  } catch {
    throw new Error('无法读取任务模板，请确认文件使用 UTF-8 编码。')
  }
  return readTask(profile, text)
}
