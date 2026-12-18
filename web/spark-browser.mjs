// 仅通过真实页面操作公开回放。所有标识均由工作区读取，禁止传入外部主机。
import { chromium } from 'playwright'
import { chooseOption } from './choice-browser.mjs'
import { isAbsolute, join } from 'node:path'
import { mkdir } from 'node:fs/promises'

const { RR_BROWSER_TOKEN: token, RR_PREVIEW_KEY: subject, RR_SPARK_SHOTS: shots } = process.env
const variant = process.env.RR_SPARK_VARIANT || 'default'
const custom = variant === 'custom'
const capacity = variant === 'capacity'
const hive = process.env.RR_SPARK_HIVE === '1'
const algorithm = custom ? 'content' : capacity || hive ? 'popular' : 'hybrid'
const people = capacity ? 50000 : 943
const k = custom ? 10 : 20
const deadline = (capacity ? 40 : 15) * 60 * 1000
let lines = custom ? 9430 : hive ? 17526 : 18828
delete process.env.RR_BROWSER_TOKEN
delete process.env.RR_PREVIEW_KEY
let stage = '检查回放参数'
let browser
let page
let runtimeError = false
const mutations = []
let restoredInFlight = false
const stop = () => {
  throw new Error('回放未通过')
}
const check = (value) => {
  if (!value) stop()
}
const record = (value) => {
  stage = value
  console.log(value)
}
const button = (name) => page.getByRole('button', { name, exact: true })
const click = (name) => button(name).click()
const flow = () => page.locator('.spark[data-spark-purpose="public_replay"]:visible')

async function capture(name, phone = false) {
  if (!shots) return
  if (phone) await page.setViewportSize({ width: 390, height: 844 })
  if (name === '03-training-mobile') await button('提交模型训练').scrollIntoViewIfNeeded()
  if (name === '13-invalidated-mobile')
    await page.locator('.receipt.invalidated').first().scrollIntoViewIfNeeded()
  await page.evaluate(() => document.fonts.ready)
  await page.waitForTimeout(560)
  check(
    await page.evaluate(() => {
      const consoleElement = document.querySelector('.console')
      const dock = document.querySelector('.dock')
      return (
        consoleElement &&
        consoleElement.scrollWidth <= innerWidth &&
        dock &&
        dock.getBoundingClientRect().top >= consoleElement.clientHeight
      )
    }),
  )
  await page.screenshot({
    path: join(shots, name + '.png'),
    style: '#subject-consent {visibility:hidden !important}',
    mask: [page.locator('.query input:not(:placeholder-shown),.comparisons h3,#token')],
    maskColor: '#d6d5cd',
  })
  if (phone) await page.setViewportSize({ width: 1440, height: 990 })
}

async function login() {
  await chooseOption(page, '工作区类型', 'v2')
  await page.getByLabel('管理令牌').fill(token)
  await click('进入工作区')
  await page.locator('.console').waitFor()
  if (
    custom &&
    (await page
      .locator('.projection-invalid[data-spark-purpose="public_replay"][data-date="1998-04-23"]')
      .isVisible())
  ) {
    await click('查看运维与回执')
    return false
  }
  await click('Spark 任务')
  await flow().waitFor()
  await flow().getByText('1998-04-23', { exact: true }).waitFor()
  return true
}

async function settled() {
  const start = Date.now()
  const captured = new Set()
  let retries = 0
  while (Date.now() - start < deadline) {
    if (runtimeError) stop()
    const state = await flow().getAttribute('data-spark-stage')
    if ((await button('继续查询').isVisible()) && retries++ < 3) {
      await click('继续查询')
      await page.waitForTimeout(2200)
      continue
    }
    if (
      ['failed', 'cancelled', 'revoked', 'error', 'invalidated'].includes(state) ||
      (await page.getByRole('alert').first().isVisible())
    )
      stop()
    if (state && state !== 'loading') {
      if (!['preparing', 'fitting', 'predicting'].includes(state)) return state
      if (!captured.has(state)) {
        const phase = { preparing: '数据准备中', fitting: '模型训练中', predicting: '批量推理中' }[state]
        record(phase)
        await capture('running-' + state)
        captured.add(state)
      }
      if (state === 'preparing' && !restoredInFlight) {
        const address = page.url()
        check(new URL(address).searchParams.get('job') === 'datasets')
        await page.reload()
        await login()
        await page
          .locator('.spark:is([data-spark-stage="preparing"],[data-spark-stage="prepared"])')
          .waitFor()
        check(page.url() === address)
        restoredInFlight = true
        record('已按原作业号恢复在途任务')
      }
    }
    await page.waitForTimeout(1000)
  }
  stop()
}

async function run(previous, label) {
  await click(label)
  await page.locator('.spark:not([data-spark-stage="' + previous + '"])').waitFor()
  return settled()
}

async function resume() {
  record('刷新并恢复作业')
  const url = page.url()
  await page.reload()
  await login()
  const next = await settled()
  check(page.url() === url)
  return next
}

async function preview() {
  record('核对名单覆盖及推荐预览')
  const row = flow().locator('.spark-result > .grid-scroll tbody tr').first()
  await row.waitFor()
  const cells = await row.locator('td').allTextContents()
  await checkStrategy()
  check(cells[0] === 'home' && Number(cells[1]) === people && Number(cells[2]) + Number(cells[3]) === people)
  if (custom) check(Number(cells[3]) === 0 && Number(cells[4]) === 0 && Number(cells[5]) === 490)
  if (capacity) lines = Number(cells[6])
  check(Number.isInteger(lines) && lines > 0 && lines <= k * people && Number(cells[6]) === lines)
  record('覆盖核对通过 · ' + people + ' 人 · ' + lines + ' 行')
  await capture('06-coverage')
  check((await page.getByLabel('最多返回').getAttribute('max')) === String(k))
  await page.getByLabel('最多返回').fill(String(k))
  await page.getByRole('textbox', { name: '查询内容' }).fill(subject)
  await click('查结果')
  const table = flow().locator('.comparisons section').first().locator('tbody')
  await table.waitFor()
  const rows = await table
    .locator('tr')
    .evaluateAll((items) => items.map((r) => Array.from(r.cells, (c) => c.innerText)))
  check(rows.length >= 1 && rows.length <= k && new Set(rows.map((r) => r[1])).size === rows.length)
  check(rows.every(([rank, id, reason], i) => Number(rank) === i + 1 && id && reason))
  check([...new URL(page.url()).searchParams.keys()].every((key) => ['protocol', 'job', 'id'].includes(key)))
  await table.locator('tr').first().scrollIntoViewIfNeeded()
  await capture('07-preview')
}

async function deliver() {
  record('核对交付目标与回执')
  await click('前往交付与回执')
  const receipts = page.locator('.receipt')
  const target = page.getByText('交付到授权目标', { exact: true })
  await receipts.first().or(target).first().waitFor()
  if (!(await receipts.count())) {
    await target.click()
    await click('确认交付')
    await page.getByRole('dialog').waitFor()
    const summary = await page.getByRole('dialog').innerText()
    check(
      summary.includes('home') &&
        summary.includes('1998-04-23') &&
        summary.includes(k + ' 条') &&
        summary.includes('追加'),
    )
    await capture('10-delivery')
    await click('确认发送')
  }
  const start = Date.now()
  while (Date.now() - start < deadline) {
    if (await page.locator('.receipt.committed').count()) break
    if (
      runtimeError ||
      (await page.locator('.receipt.failed,.receipt.invalidated,[role="alert"]:visible').count())
    )
      stop()
    await page.waitForTimeout(1200)
  }
  const receipt = page.locator('.receipt.committed').first()
  await receipt.waitFor()
  if ((await receipt.getAttribute('open')) === null) await receipt.locator('summary').click()
  await receipt.getByText('home · 1998-04-23 · ' + lines + ' 行', { exact: true }).waitFor()
  const signature = await receipt.locator('code').last().innerText()
  check(/^hdfs-[0-9a-f]{64}$/.test(signature))
  await receipt.scrollIntoViewIfNeeded()
  await capture('11-receipt')
  check(!runtimeError)
  record('回执核对通过 · ' + lines + ' 行')
  record('BROWSER_RECEIPT_OK ' + signature)
  return signature
}

async function hiveDelivery() {
  record('选择授权库表与字段映射')
  await click('Hive 落表')
  const field = (name) => page.getByLabel(name, { exact: true })
  const db = await field('数据库').getAttribute('value')
  const shared = process.env.RR_HIVE_DATABASE
  check(shared ? db === shared : /^rr_[a-f0-9]{24}$/.test(db))
  await chooseOption(page, '数据库', db)
  const detail = await field('目标表').getAttribute('value')
  const suffix = shared ? detail.slice(-24) : ''
  const prefix = process.env.RR_HIVE_PREFIX
  if (shared) check(/^[a-f0-9]{24}$/.test(suffix) && detail === prefix + '_detail_' + suffix)
  else check(detail === 'rec_detail')
  const table = shared ? prefix + '_user_' + suffix : 'rec_user'
  await chooseOption(page, '目标表', table)
  check((await field('字段映射方案').getAttribute('value')) === 'hive_user')
  await chooseOption(page, '字段映射方案', 'hive_detail')
  check((await field('目标表').getAttribute('value')) === detail)
  await chooseOption(page, '字段映射方案', 'hive_user')
  await chooseOption(page, '日期格式', 'yyyy-MM-dd')
  await field('每人交付上限').fill('21')
  check(await button('提交落表').isDisabled())
  await field('每人交付上限').fill(String(k))
  await capture('10-hive')
  await click('提交落表')
  const dialog = page.getByRole('dialog')
  await dialog.waitFor()
  const summary = await dialog.innerText()
  check(
    [table, 'user_id', 'course_id', 'ranking', 'biz_date=1998-04-23', 'scene=home'].every((s) =>
      summary.includes(s),
    ),
  )
  await capture('11-hive-confirm')
  record('提交 Hive 分区并等待写后校验')
  await click('确认写入')
  const finished = page.locator('.receipt.committed').first()
  const failed = page.locator('.receipt.failed,.receipt.invalidated,[role="alert"]:visible').first()
  await finished.or(failed).first().waitFor({ timeout: deadline })
  check(await finished.isVisible())
  const id = await finished.locator('code').first().innerText()
  const signature = await finished.locator('code').last().innerText()
  check(/^delivery_[a-f0-9]{64}$/.test(id) && /^hive-[a-f0-9]{64}$/.test(signature))
  await finished.getByText('home · 1998-04-23 · ' + lines + ' 行', { exact: true }).waitFor()
  record('Spark SQL 回查本次 Hive 分区')
  await click('查询预览')
  const panel = page.locator('.hive-preview')
  await panel.or(failed).first().waitFor({ timeout: 185000 })
  check(await panel.isVisible())
  const query = await panel.locator('code').innerText()
  check([db, table, '1998-04-23', id, 'LIMIT 10'].every((v) => query.includes(v)))
  const results = panel.locator('tbody tr')
  check((await results.count()) === 10)
  const sample = await results.evaluateAll((items) =>
    items.map((tr) => Array.from(tr.cells, (cell) => cell.innerText)),
  )
  check(
    sample.every(
      ([person, item, rank, reason, build]) =>
        person && item && Number(rank) >= 1 && Number(rank) <= k && reason && build,
    ),
  )
  await panel.scrollIntoViewIfNeeded()
  await capture('12-hive-preview')
  record('Hive 回读与 SQL 预览通过 · ' + lines + ' 行 · 预览 10 行')
  record('HIVE_RECEIPT_OK ' + signature)
  record('HIVE_DELIVERY_ID ' + id)
  return signature
}

async function checkStrategy() {
  const info = flow().locator('.tune-summary')
  await info.waitFor()
  check((await info.getAttribute('data-algorithm')) === algorithm)
  check((await info.getAttribute('data-top-k')) === String(k))
  if (custom) check((await info.getAttribute('data-group-limit')) === '4')
}

// 在当前登录会话内验证任务文件能往返。下载文件由浏览器在会话关闭时销毁。
async function templateRoundTrip() {
  record('导出并重新载入任务模板')
  const template = flow().locator('.task-template')
  await template.locator('summary').click()
  await template.getByLabel('任务名', { exact: true }).fill('home_content')
  const downloading = page.waitForEvent('download')
  await click('导出模板')
  const file = await downloading
  check(file.suggestedFilename() === 'task-home_content.json')
  await button('提交模型训练').scrollIntoViewIfNeeded()
  await capture('03-template')
  await click('使用默认值')
  const selecting = page.waitForEvent('filechooser')
  await click('导入模板')
  const chooser = await selecting
  const stream = await file.createReadStream()
  const data = []
  for await (const chunk of stream) data.push(chunk)
  await chooser.setFiles({
    name: file.suggestedFilename(),
    mimeType: 'application/json',
    buffer: Buffer.concat(data),
  })
  await page.getByRole('dialog').waitFor()
  await capture('03-import')
  await capture('03-import-mobile', true)
  await click('应用模板')
  await page.getByText('模板已应用，请核对算法配置后提交训练。').waitFor()
  check((await page.getByLabel('每类最多', { exact: true }).inputValue()) === '4')
  await file.delete()
  await template.locator('summary').click()
  await page.evaluate(() => scrollTo(0, 0))
}

async function verifyWithdrawal(signature) {
  await page.locator('.live[data-projection="invalidated"]').waitFor()
  const receipt = page.locator('.receipt.invalidated').first()
  await receipt.waitFor()
  if ((await receipt.getAttribute('open')) === null) await receipt.locator('summary').click()
  await receipt.getByText('home · 1998-04-23 · ' + lines + ' 行', { exact: true }).waitFor()
  const remaining = await receipt.locator('code').last().innerText()
  check(/^hdfs-[0-9a-f]{64}$/.test(remaining) && (!signature || signature === remaining))
  check((await button('推理').isDisabled()) && (await button('训练').isDisabled()))
  check(!(await button('恢复').count()) && !(await page.getByText('交付到授权目标', { exact: true }).count()))
  await receipt.scrollIntoViewIfNeeded()
  await capture('13-invalidated')
  await capture('13-invalidated-mobile', true)
  if (!signature) record('BROWSER_RECEIPT_OK ' + remaining)
  record('BROWSER_WITHDRAW_OK')
}

async function withdraw(signature) {
  record('单人撤回并核对旧投影')
  await page.locator('.consent summary').click()
  await page.getByLabel('授权人员编号', { exact: true }).fill(subject)
  await click('撤回授权')
  await page.getByRole('dialog').waitFor()
  await capture('12-withdraw')
  await click('确认撤回')
  await verifyWithdrawal(signature)
}

try {
  const url = new URL(process.argv[2])
  check(
    url.protocol === 'http:' &&
      url.hostname === '127.0.0.1' &&
      url.port &&
      !url.username &&
      !url.password &&
      url.pathname === '/' &&
      !url.search &&
      !url.hash,
  )
  check(['custom', 'capacity', 'default'].includes(variant))
  check(token && subject && (!shots || isAbsolute(shots)))
  if (shots) await mkdir(shots, { recursive: true, mode: 0o700 })
  browser = await chromium.launch({ channel: process.env.RR_BROWSER_CHANNEL || 'chrome' })
  page = await browser.newPage({ viewport: { width: 1440, height: 990 }, serviceWorkers: 'block' })
  page.setDefaultTimeout(capacity ? 240000 : 180000)
  page.on('pageerror', () => {
    runtimeError = true
  })
  page.on('request', (request) => {
    if (request.method() === 'GET') return
    const path = new URL(request.url()).pathname
    if (path.startsWith('/v2/') && path !== '/v2/previews')
      mutations.push(path.replace(/^\/v2\/models\/[^/]+\/approval$/, '/v2/approval'))
  })
  await page.route('**/*', (route) =>
    new URL(route.request().url()).origin === url.origin ? route.continue() : route.abort(),
  )
  record('登录 Spark 公开回放')
  await page.goto(url.href)
  if (!(await login())) {
    await verifyWithdrawal()
    check(mutations.length === 0)
  } else {
    let state = await settled()
    const fresh = state === 'initial'
    if (state === 'initial') {
      record('核对已登记的 Spark 数据源')
      await capture('01-source')
      await capture('01-source-mobile', true)
      await click('核对特征')
      await capture('02-features')
      state = await run(state, '提交数据准备')
    }
    if (state === 'prepared') {
      state = await resume()
      check(state === 'prepared')
      check(
        Number(
          (await flow().locator('.spark-counts > div:first-child b').innerText()).replaceAll(',', ''),
        ) === people,
      )
      record('准备核对通过 · ' + people + ' 人')
      if (custom) {
        await click('内容相似')
        await page.getByLabel('每人推荐上限', { exact: true }).fill('10')
        await page.getByLabel('每类最多', { exact: true }).fill('4')
        await templateRoundTrip()
      }
      if (capacity || hive) await click('热门推荐')
      check(
        (await button(custom ? '内容相似' : capacity || hive ? '热门推荐' : '混合推荐').getAttribute(
          'aria-pressed',
        )) === 'true',
      )
      check((await page.getByLabel('每人推荐上限', { exact: true }).inputValue()) === String(k))
      await capture('03-training')
      await capture('03-training-mobile', true)
      state = await run(state, '提交模型训练')
    } else state = await resume()
    if (state === 'pending') {
      record('核对训练产物')
      await checkStrategy()
      const roles = await flow().locator('.artifacts > div').allInnerTexts()
      for (const role of ['相似关系', '热门内容', '内容索引', '评估记录', '转换参数']) {
        check(roles.some((text) => text.includes(role) && /[0-9]/.test(text)))
      }
      record('审批公开回放模型')
      await capture('04-model')
      await click('批准模型')
      await page.getByRole('dialog').getByText('公开回放', { exact: true }).waitFor()
      await capture('04-review')
      state = await run(state, '批准使用')
    }
    if (state === 'approved') {
      record('提交批量推理')
      await checkStrategy()
      await capture('05-predict')
      state = await run(state, '提交批量推理')
    }
    check(state === 'predicted' || state === 'published')
    await preview()
    if (state === 'predicted') {
      record('发布公开回放名单')
      await page.getByLabel(/这是完整目录/).check()
      await click('确认发布')
      await page.locator('.spark[data-spark-stage="published"]').waitFor()
      await capture('08-published')
    }
    await click('总览')
    await page.getByRole('slider').waitFor()
    await capture('09-overview')
    await capture('09-overview-mobile', true)
    await click('推理')
    const signature = hive ? await hiveDelivery() : await deliver()
    if (custom) await withdraw(signature)
    if (fresh) {
      check(
        mutations.join(',') ===
          '/v2/datasets,/v2/models,/v2/approval,/v2/predictions,/v2/live,/v2/deliveries' +
            (custom ? ',/v2/blocks' : ''),
      )
      record(custom ? '七次写操作顺序一致，无重复提交' : '六次写操作顺序一致，无重复提交')
    }
  }
} catch {
  // Playwright 原始异常可能带有输入值。只记录固定阶段名。
  console.error('未完成 · ' + stage)
  process.exitCode = 1
} finally {
  await browser?.close()
}
