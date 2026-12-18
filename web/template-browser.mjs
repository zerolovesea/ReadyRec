// 独立浏览器验收。静态资源和接口都在本机拦截，浏览器实际下载再选取 JSON 文件。
import { strict as assert } from 'node:assert'
import { randomUUID } from 'node:crypto'
import { readFile, mkdtemp, rm, mkdir } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { dirname, resolve, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import { chooseOption } from './choice-browser.mjs'
import { Course } from './src/api/check-v2.js'
import Ajv from 'ajv/dist/2020.js'
import formats from 'ajv-formats'

const root = dirname(fileURLToPath(import.meta.url))
const dist = resolve(root, process.argv[2] ?? 'dist')
const shots = resolve(root, 'output/playwright/template')
const fixture = JSON.parse(
  await readFile(resolve(root, '../docs/reference/examples/course_home/warehouse-task.json'), 'utf8'),
)
const { source, features, samples, execution, model_plan: plan } = fixture
const spark = {
  name: '课程推荐',
  queue: 'offline',
  purpose: 'public_replay',
  plan,
  prepare: { source, features, samples, execution },
  sink_id: 'replay',
  business_date: '2026-12-01',
}
const workspace = {
  spark,
  live: {
    active_id: null,
    catalog_id: null,
    previous_id: null,
    enabled: false,
    generation: 0,
    valid_until: null,
  },
  publishable_id: null,
  pending_delivery_ids: [],
  recent_deliveries: [],
  recent_jobs: [{ kind: 'datasets', id: 'fixture', status: 'ready' }],
}
const values = {
  '/v1/sources': { items: [], next_cursor: null },
  '/v1/models': [],
  '/v1/sinks': [],
  '/v2/workspace': workspace,
  '/v2/datasets/fixture': {
    dataset_id: 'fixture',
    status: 'ready',
    stage: 'ready',
    progress: 100,
    digest: 'a'.repeat(64),
    feature_digest: 'a'.repeat(64),
    source,
    counts: { targets: 1 },
  },
}
const browser = await chromium.launch({ channel: process.env.RR_BROWSER_CHANNEL || 'chrome' })
const downloads = await mkdtemp(join(tmpdir(), 'readyrec-template-'))
try {
  await mkdir(shots, { recursive: true })
  const page = await browser.newPage({ viewport: { width: 1440, height: 990 }, serviceWorkers: 'block' })
  page.setDefaultTimeout(8500)
  let writes = 0
  await page.route('**/*', async (route) => {
    const req = route.request(),
      { origin, pathname } = new URL(req.url())
    if (origin !== 'http://127.0.0.1') return route.abort()
    if (req.method() !== 'GET') {
      writes++
      return route.abort()
    }
    if (Object.hasOwn(values, pathname)) return route.fulfill({ json: values[pathname] })
    if (pathname === '/' || /^\/(assets\/)?[\w.-]+\.(js|css|svg|woff2|png)$/.test(pathname))
      return route.fulfill({ path: join(dist, pathname === '/' ? 'index.html' : pathname) })
    return route.abort()
  })
  const button = (name) => page.getByRole('button', { name, exact: true })
  const field = (name) => page.getByLabel(name, { exact: true })
  const shot = async (name) => {
    await page.evaluate(() => document.fonts.ready)
    await page.waitForTimeout(380)
    assert(await page.evaluate(() => document.querySelector('.console').scrollWidth <= innerWidth))
    await page.screenshot({ path: join(shots, name + '.png') })
  }
  await page.goto('http://127.0.0.1/?protocol=v2&job=datasets&id=fixture')
  await chooseOption(page, '工作区类型', 'v2')
  await field('管理令牌').fill(randomUUID())
  await button('进入工作区').click()
  await button('内容相似').click()
  await field('每人推荐上限').fill('10')
  await field('每类最多').fill('4')
  await page.getByText('任务模板', { exact: true }).click()
  const name = field('任务名')
  await name.fill('home_content')
  const event = page.waitForEvent('download')
  await button('导出模板').click()
  const download = await event
  assert.equal(download.suggestedFilename(), 'task-home_content.json')
  const path = join(downloads, 'task.json')
  await download.saveAs(path)
  const task = JSON.parse(await readFile(path, 'utf8'))
  assert(Course(task))
  const validator = new Ajv({ strict: false })
  formats(validator)
  const schema = async (name) =>
    JSON.parse(await readFile(resolve(root, '../docs/reference/api/' + name + '.schema.json'), 'utf8'))
  validator.addSchema(await schema('model-plan'), 'model-plan.schema.json')
  assert(validator.compile(await schema('course-task'))(task))
  assert.equal(task.name, 'home_content')
  assert.equal(task.top_k, 10)
  assert.deepEqual(task.source, spark.prepare.source)
  assert.deepEqual(task.output, {
    sink_id: spark.sink_id,
    by: 'subject',
    mode: 'append',
    business_date: spark.business_date,
  })
  assert.deepEqual(task.model_plan.scenes.home.recall, ['content'])
  assert.equal(task.model_plan.scenes.home.max_per_group, 4)
  assert.equal(task.model_plan.dataset_id, plan.dataset_id)
  await button('提交模型训练').scrollIntoViewIfNeeded()
  await shot('01-export')
  await button('使用默认值').click()
  await name.fill('other_draft')
  async function pick(input) {
    const actor = page.waitForEvent('filechooser')
    await button('导入模板').click()
    await (await actor).setFiles(input)
  }
  await pick({
    name: 'invalid.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify({ ...task, source: { ...source, batch_id: 'other_snapshot' } })),
  })
  await page.getByRole('alert').waitFor()
  assert.equal(await name.inputValue(), 'other_draft')
  assert.equal(await field('每人推荐上限').inputValue(), '20')
  await pick(path)
  await page.getByRole('dialog').waitFor()
  await shot('02-preview')
  await button('取消').click()
  assert.equal(await name.inputValue(), 'other_draft')
  assert.equal(await button('混合推荐').getAttribute('aria-pressed'), 'true')
  await page.setViewportSize({ width: 390, height: 844 })
  await pick(path)
  await page.getByRole('dialog').waitFor()
  await shot('02-preview-mobile')
  await button('应用模板').click()
  await page.getByText('模板已应用，请核对算法配置后提交训练。').waitFor()
  assert.equal(await name.inputValue(), 'home_content')
  assert.equal(await button('内容相似').getAttribute('aria-pressed'), 'true')
  assert.equal(await field('每人推荐上限').inputValue(), '10')
  assert.equal(await field('每类最多').inputValue(), '4')
  await button('提交模型训练').scrollIntoViewIfNeeded()
  await shot('03-applied-mobile')
  assert(!page.url().includes('home_content'))
  assert.equal(writes, 0)
  console.log('任务模板浏览器验收通过，下载、校验、取消和应用均未提交作业。')
} finally {
  await browser.close()
  await rm(downloads, { recursive: true, force: true })
}
